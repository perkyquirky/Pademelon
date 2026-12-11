// Package imagefetch downloads an image (an ISO or a disk image) from a
// URL and streams it into the image location on the NAS. The bytes go
// from the HTTP response straight into the upload to the middleware.
// The container keeps no copy, so the image size has no limit in the
// container.
//
// A download makes Pademelon fetch a URL that a user gives. Thus the
// package guards the addresses that it connects to. It refuses loopback,
// link-local and other special addresses always. It refuses private LAN
// addresses unless the configuration allows them. The guard runs on
// each connection, after the DNS lookup, so a redirect or a DNS answer
// cannot get past it.
package imagefetch

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ulikunitz/xz"

	"pademelon/internal/clocks"
	"pademelon/internal/truenas"
)

// Uploader streams one image into a dataset. *truenas.Client is one.
type Uploader interface {
	UploadImage(ctx context.Context, dataset, name string, size int64, body io.Reader) error
}

// Errors that the web routes map to status codes.
var (
	// ErrBadRequest is a request that the package refuses before it
	// connects: a bad URL, name, dataset or hash.
	ErrBadRequest = errors.New("bad download request")
	// ErrBusy is a second download of the same file into the same
	// dataset, or too many downloads at the same time.
	ErrBusy = errors.New("download busy")
	// ErrUnknownJob is a cancel of a job that does not exist.
	ErrUnknownJob = errors.New("unknown download job")
	// errBlockedAddress is a connection to an address that the guard
	// refuses.
	errBlockedAddress = errors.New("the address is not allowed")
)

// Job states.
const (
	StateRunning  = "running"
	StateOK       = "ok"
	StateFailed   = "failed"
	StateCanceled = "canceled"
)

const (
	// maxRunning is the number of downloads at the same time. Each one
	// holds an upload to the middleware open.
	maxRunning = 2
	// keepJobs is the number of ended jobs that the list keeps.
	keepJobs = 20
	// maxRedirects is the number of redirects that one download follows.
	maxRedirects = 5
)

// Job is one download, as the list shows it. Bytes and Total count the
// downloaded bytes. Total is -1 if the server did not send a length.
type Job struct {
	ID      string `json:"id"`
	Source  string `json:"source"` // the URL without its user info and query
	Name    string `json:"name"`
	Dataset string `json:"dataset"`
	State   string `json:"state"`
	Detail  string `json:"detail,omitempty"`
	Bytes   int64  `json:"bytes"`
	Total   int64  `json:"total"`
	// Compression is "xz" or "gzip" for a compressed download, else "".
	// Bytes and Total then count the compressed bytes, and Name is the
	// name without the suffix.
	Compression string    `json:"compression,omitempty"`
	Started     time.Time `json:"started"`
	Ended       time.Time `json:"ended,omitzero"`
}

// Config wires a Fetcher.
type Config struct {
	Uploader Uploader
	// AllowLAN lets a download connect to a private LAN address.
	// Loopback, link-local and the other special addresses stay blocked.
	AllowLAN bool
	Log      *slog.Logger
	// Timeout bounds one download end to end. Zero is
	// clocks.ImageDownloadTimeout.
	Timeout time.Duration
	// Client replaces the guarded HTTP client. Only tests set it.
	Client *http.Client
}

// Fetcher runs the downloads. Make one with New.
type Fetcher struct {
	cfg    Config
	client *http.Client

	mu     sync.Mutex
	seq    int
	jobs   map[string]*entry
	order  []string
	active int
}

// entry is one job with its live counter and its cancel function.
type entry struct {
	job    Job
	bytes  atomic.Int64
	cancel context.CancelFunc
	// canceled is true after a cancel by the user, so the end state is
	// "canceled" and not "failed".
	canceled atomic.Bool
}

// New returns a Fetcher.
func New(cfg Config) *Fetcher {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = clocks.ImageDownloadTimeout
	}
	client := cfg.Client
	if client == nil {
		client = guardedClient(cfg.AllowLAN)
	}
	return &Fetcher{cfg: cfg, client: client, jobs: map[string]*entry{}}
}

// AllowLAN tells if downloads can connect to private LAN addresses.
func (f *Fetcher) AllowLAN() bool { return f.cfg.AllowLAN }

// guardedClient returns an HTTP client that connects only to allowed
// addresses. It uses no proxy: with a proxy, the guard would check the
// proxy address and not the address of the server.
func guardedClient(allowLAN bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		// Control runs after the DNS lookup, on the address that the
		// socket connects to. Thus each address of each redirect gets
		// the check.
		Control: func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: %s", errBlockedAddress, address)
			}
			if why := blocked(ap.Addr(), allowLAN); why != "" {
				return fmt.Errorf("%w: %s is %s", errBlockedAddress, ap.Addr(), why)
			}
			return nil
		},
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   30 * time.Second,
		ResponseHeaderTimeout: time.Minute,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("the server sent more than %d redirects", maxRedirects)
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("a redirect goes to %s, and only http and https are allowed", req.URL.Scheme)
			}
			return nil
		},
	}
}

// cgnat is the shared address space of carrier-grade NAT, 100.64.0.0/10.
// VPN overlays, for example Tailscale, also use it. The guard treats it
// as a LAN.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// special are the other ranges that no download needs.
var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// blocked tells why the guard refuses an address. It returns "" for an
// allowed address.
func blocked(addr netip.Addr, allowLAN bool) string {
	addr = addr.Unmap()
	switch {
	case !addr.IsValid():
		return "not a valid address"
	case addr.IsLoopback():
		return "a loopback address"
	case addr.IsUnspecified():
		return "an unspecified address"
	case addr.IsLinkLocalUnicast(), addr.IsLinkLocalMulticast():
		return "a link-local address (this range has cloud metadata services)"
	case addr.IsMulticast(), addr.IsInterfaceLocalMulticast():
		return "a multicast address"
	case addr == netip.AddrFrom4([4]byte{255, 255, 255, 255}):
		return "the broadcast address"
	}
	for _, p := range special {
		if p.Contains(addr) {
			return "a reserved address"
		}
	}
	if (addr.IsPrivate() || cgnat.Contains(addr)) && !allowLAN {
		return "a private LAN address (set PADAMELON_IMAGE_URL_ALLOW_LAN=true to allow it)"
	}
	return ""
}

// Request is one download request.
type Request struct {
	Dataset string
	URL     string
	// Name is the file name in the dataset. Empty takes the last part
	// of the URL path.
	Name string
	// SHA256 is the expected hash in hex. Empty skips the check.
	SHA256 string
}

// NameFromURL gives the file name of a URL: the last part of its path,
// without escapes. It returns "" if the path has no name.
func NameFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" {
		return ""
	}
	return name
}

// compressions maps a file suffix to the compression that a download
// removes on the way to the NAS.
var compressions = []struct{ suffix, kind string }{
	{".xz", "xz"},
	{".gz", "gzip"},
}

// SplitCompression gives the name without a compression suffix, and the
// compression: "xz" for "disk.img.xz", "gzip" for "disk.qcow2.gz", "" for
// a name with no such suffix.
func SplitCompression(name string) (string, string) {
	lower := strings.ToLower(name)
	for _, c := range compressions {
		if strings.HasSuffix(lower, c.suffix) {
			return name[:len(name)-len(c.suffix)], c.kind
		}
	}
	return name, ""
}

// check validates a request. It returns the parsed URL, the name in the
// dataset (without a compression suffix), the hash in lower case and the
// compression of the download.
func check(req Request) (*url.URL, string, string, string, error) {
	if err := truenas.ValidDatasetName(req.Dataset); err != nil {
		return nil, "", "", "", fmt.Errorf("%w: pick an image location first", ErrBadRequest)
	}
	u, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", "", "", fmt.Errorf("%w: the URL must start with http:// or https:// and have a host", ErrBadRequest)
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = NameFromURL(u.String())
	}
	name, kind := SplitCompression(name)
	if err := truenas.ValidImageName(name); err != nil {
		return nil, "", "", "", fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	// An .img file is saved as .raw, so it can become a VM disk.
	name = truenas.StoredImageName(name)
	sum, err := truenas.NormalizeSHA256(req.SHA256)
	if err != nil {
		return nil, "", "", "", fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	return u, name, sum, kind, nil
}

// source gives the URL for the job list and the log: without the user
// info and the query, because these can hold a secret.
func source(u *url.URL) string {
	c := *u
	c.User = nil
	c.RawQuery = ""
	c.Fragment = ""
	return c.String()
}

// Start checks the request and starts the download in the background.
func (f *Fetcher) Start(req Request) (Job, error) {
	u, name, sum, kind, err := check(req)
	if err != nil {
		return Job{}, err
	}
	f.mu.Lock()
	if f.active >= maxRunning {
		f.mu.Unlock()
		return Job{}, fmt.Errorf("%w: %d downloads run now; wait for one to end", ErrBusy, maxRunning)
	}
	for _, e := range f.jobs {
		if e.job.State == StateRunning && e.job.Name == name && e.job.Dataset == req.Dataset {
			f.mu.Unlock()
			return Job{}, fmt.Errorf("%w: a download of %s into %s runs now", ErrBusy, name, req.Dataset)
		}
	}
	f.seq++
	ctx, cancel := context.WithTimeout(context.Background(), f.cfg.Timeout)
	e := &entry{cancel: cancel, job: Job{
		ID:      "dl" + strconv.Itoa(f.seq),
		Source:  source(u),
		Name:    name,
		Dataset: req.Dataset,
		State:   StateRunning,
		Total:   -1,
		Started: time.Now().UTC(),

		Compression: kind,
	}}
	f.jobs[e.job.ID] = e
	f.order = append(f.order, e.job.ID)
	f.active++
	job := e.job
	f.mu.Unlock()

	f.cfg.Log.Info("image download started", "job", job.ID, "source", job.Source, "dataset", job.Dataset, "name", name)
	go f.run(ctx, e, u, sum)
	return job, nil
}

// run does one download and records the end state.
func (f *Fetcher) run(ctx context.Context, e *entry, u *url.URL, sum string) {
	defer e.cancel()
	detail, err := f.download(ctx, e, u, sum)

	f.mu.Lock()
	defer f.mu.Unlock()
	e.job.Ended = time.Now().UTC()
	e.job.Bytes = e.bytes.Load()
	switch {
	case e.canceled.Load():
		e.job.State = StateCanceled
		e.job.Detail = "canceled. The part that arrived can stay in the dataset as " + e.job.Name + ". Delete it in TrueNAS if it is there"
	case err != nil:
		e.job.State = StateFailed
		e.job.Detail = err.Error()
	default:
		e.job.State = StateOK
		e.job.Detail = detail
	}
	f.active--
	f.prune()
	f.cfg.Log.Info("image download ended", "job", e.job.ID, "state", e.job.State, "bytes", e.job.Bytes, "detail", e.job.Detail)
}

// download fetches the URL and streams the body into the upload. With a
// hash, truenas.SHA256Reader fails at the end of the body when the hash
// does not match. The upload then fails, and the middleware does not finish the
// write.
func (f *Fetcher) download(ctx context.Context, e *entry, u *url.URL, sum string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "pademelon-image-download")
	res, err := f.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: the server answered HTTP %d", res.StatusCode)
	}
	f.mu.Lock()
	e.job.Total = res.ContentLength
	f.mu.Unlock()

	// The length check comes first, so a short body fails as short
	// and not as a hash mismatch.
	body := truenas.NewSHA256Reader(&countingReader{r: res.Body, n: &e.bytes, total: res.ContentLength}, sum)
	// A compressed download is decompressed on its way to the NAS. The
	// hash and the length check stay on the compressed bytes, because
	// the publisher gives the hash of the compressed file. The size of
	// the decompressed file is not known, so the upload gets -1.
	var upload io.Reader = body
	size := res.ContentLength
	if e.job.Compression != "" {
		dec, err := decompressor(e.job.Compression, body)
		if err != nil {
			return "", fmt.Errorf("the file is not valid %s: %w", e.job.Compression, err)
		}
		upload = &drainAtEOF{r: dec, rest: body}
		size = -1
	}
	if err := f.cfg.Uploader.UploadImage(ctx, e.job.Dataset, e.job.Name, size, upload); err != nil {
		if herr := body.Mismatch(); herr != nil {
			return "", fmt.Errorf("%v. The file can stay in the dataset as %s. Delete it in TrueNAS", herr, e.job.Name)
		}
		if e.job.Compression != "" && ctx.Err() == nil {
			return "", fmt.Errorf("%v. The part that arrived can stay in the dataset as %s. Delete it in TrueNAS", err, e.job.Name)
		}
		return "", err
	}
	note := ""
	if e.job.Compression != "" {
		note = " (decompressed from " + e.job.Compression + ")"
	}
	if sum != "" {
		return "downloaded " + e.job.Name + note + "; the SHA-256 matches", nil
	}
	return "downloaded " + e.job.Name + note + "; no SHA-256 given, so the file is not checked", nil
}

// decompressor gives a reader that decompresses r.
func decompressor(kind string, r io.Reader) (io.Reader, error) {
	switch kind {
	case "xz":
		return xz.NewReader(r)
	case "gzip":
		return gzip.NewReader(r)
	}
	return nil, fmt.Errorf("unknown compression %q", kind)
}

// drainAtEOF reads the rest of the compressed body when the decompressor
// ends. A decompressor can stop before the last bytes of its input, for
// example the padding of an xz stream. Without the drain, the hash and
// the length check would not see the end of the body.
type drainAtEOF struct {
	r    io.Reader
	rest io.Reader
}

func (d *drainAtEOF) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	if err == io.EOF {
		if _, derr := io.Copy(io.Discard, d.rest); derr != nil {
			return n, derr
		}
	}
	return n, err
}

// countingReader counts the bytes for the progress. It checks the length
// at the end of the body. A short body is an error in place of io.EOF,
// so the upload stops before the middleware finishes the write.
type countingReader struct {
	r     io.Reader
	n     *atomic.Int64
	total int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	got := c.n.Add(int64(n))
	if err == io.EOF && c.total >= 0 && got != c.total {
		return n, fmt.Errorf("the server sent %d bytes of %d", got, c.total)
	}
	return n, err
}

// prune drops the oldest ended jobs over keepJobs. The caller holds mu.
func (f *Fetcher) prune() {
	ended := 0
	for _, id := range f.order {
		if f.jobs[id].job.State != StateRunning {
			ended++
		}
	}
	for i := 0; ended > keepJobs && i < len(f.order); {
		id := f.order[i]
		if f.jobs[id].job.State != StateRunning {
			delete(f.jobs, id)
			f.order = append(f.order[:i], f.order[i+1:]...)
			ended--
			continue
		}
		i++
	}
}

// List gives the jobs, the newest first, with the live byte counts.
func (f *Fetcher) List() []Job {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Job, 0, len(f.order))
	for _, id := range f.order {
		e := f.jobs[id]
		j := e.job
		if j.State == StateRunning {
			j.Bytes = e.bytes.Load()
		}
		out = append(out, j)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Started.After(out[b].Started) })
	return out
}

// Cancel stops a running download.
func (f *Fetcher) Cancel(id string) error {
	f.mu.Lock()
	e, ok := f.jobs[id]
	f.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownJob, id)
	}
	e.canceled.Store(true)
	e.cancel()
	return nil
}
