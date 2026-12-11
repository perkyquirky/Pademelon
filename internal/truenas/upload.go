package truenas

// upload.go has the one middleware call that is not JSON-RPC: it sends
// a file (an ISO or a disk image) to the NAS. The file goes to the /_upload HTTP endpoint, which
// feeds filesystem.put. The request uses the API key of the websocket
// login. The official MCP reference showed this flow on 25.10. The code
// is in the client, because the key and the TLS settings belong to the
// client. A caller gives a checked stream and never sees the NAS.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// ImageExtensions are the file types that the image location keeps: ISO
// installers, and disk images in the formats that qemu-img reads.
var ImageExtensions = []string{".iso", ".img", ".raw", ".qcow2", ".qed", ".vmdk", ".vhdx", ".vdi"}

// ValidImageName accepts a plain file name with one of the
// ImageExtensions. The name must have no slash, must not start with a
// dot, must have no control characters, and must have at most 255
// bytes.
func ValidImageName(name string) error {
	bad := name == "" || len(name) > 255 || strings.HasPrefix(name, ".")
	for _, r := range name {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			bad = true
		}
	}
	if bad {
		return fmt.Errorf("image name %q is not a plain file name", name)
	}
	lower := strings.ToLower(name)
	for _, ext := range ImageExtensions {
		if strings.HasSuffix(lower, ext) && len(lower) > len(ext) {
			return nil
		}
	}
	return fmt.Errorf("image name %q does not end in %s", name, strings.Join(ImageExtensions, ", "))
}

// UploadImage streams one image file into a dataset. The multipart body
// goes through without a buffer. An image has gigabytes, and a buffer
// would limit the file size to the RAM of the container. The call then
// waits for the filesystem job of the middleware. Thus the caller gets
// the real result, not only "bytes sent". name is the plain file name.
// ctx sets the time limit: the caller knows if the bytes come from a
// browser on the LAN or from a download.
func (c *Client) UploadImage(ctx context.Context, dataset, name string, size int64, body io.Reader) error {
	if err := ValidDatasetName(dataset); err != nil {
		return fmt.Errorf("upload target: %w", err)
	}
	if err := ValidImageName(name); err != nil {
		return err
	}
	_ = size // advisory; the multipart stream sets its own length

	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	// The field order is load-bearing: the middleware reads the data
	// field before it starts consuming the file.
	data, _ := json.Marshal(map[string]any{
		"method": "filesystem.put",
		"params": []any{"/mnt/" + dataset + "/" + name, map[string]any{"append": false}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.uploadURL(), pr)
	if err != nil {
		return fmt.Errorf("build upload request: %w", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	// The same key the websocket logs in with; the upload endpoint
	// accepts it as a bearer token.
	req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)

	writeErr := make(chan error, 1)
	go func() {
		defer pw.Close()
		err := mw.WriteField("data", string(data))
		if err == nil {
			var fw io.Writer
			fw, err = mw.CreateFormFile("file", name)
			if err == nil {
				_, err = io.Copy(fw, body)
			}
		}
		if err == nil {
			err = mw.Close()
		}
		writeErr <- err
	}()

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: c.tls}}
	res, err := client.Do(req)
	if werr := <-writeErr; werr != nil && err == nil {
		err = werr
	}
	if err != nil {
		return fmt.Errorf("upload to %s: %w", dataset, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return fmt.Errorf("upload to %s: HTTP %d: %.200s", dataset, res.StatusCode, msg)
	}
	var reply struct {
		JobID int64 `json:"job_id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil {
		return fmt.Errorf("decode upload reply: %w", err)
	}
	if reply.JobID == 0 {
		return fmt.Errorf("upload finished but the middleware sent no job id")
	}
	// The end of the multipart body is not the result. filesystem.put
	// runs as a middleware job, and only its state tells if the file is
	// there. WaitJob polls the job, so the timeout of one call does not
	// stop a slow write.
	if err := c.WaitJob(ctx, reply.JobID, time.Second); err != nil {
		return fmt.Errorf("uploaded, but the write did not finish: %w", err)
	}
	return nil
}

// uploadURL is the address of the /_upload endpoint. A host with a
// scheme comes from a test. It has the ws:// or wss:// form of the
// websocket dial, because the fake serves both from one server.
// Change it to the HTTP scheme of the upload. In production, the host
// has no scheme, and the upload always uses https.
func (c *Client) uploadURL() string {
	host := c.cfg.Host
	if i := strings.Index(host, "://"); i >= 0 {
		scheme, rest := host[:i], host[i+3:]
		switch scheme {
		case "ws":
			scheme = "http"
		case "wss":
			scheme = "https"
		}
		// The test host carries the websocket path; the upload endpoint
		// sits at the server root.
		if i := strings.Index(rest, "/"); i >= 0 {
			rest = rest[:i]
		}
		return scheme + "://" + rest + "/_upload"
	}
	return "https://" + host + "/_upload"
}
