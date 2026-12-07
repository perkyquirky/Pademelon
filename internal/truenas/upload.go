package truenas

// upload.go is the one middleware call that is not JSON-RPC:
// pushing a file into the NAS. The intake is the /_upload HTTP
// endpoint feeding filesystem.put, authenticated with the same API
// key the websocket logs in with — the flow the official MCP
// reference proved against 25.10. It lives with the client because
// the key and the TLS settings are the client's; callers hand over
// a validated stream and never see the NAS.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"

	"pademelon/internal/clocks"
)

// UploadISO streams one ISO file into a dataset. The multipart body
// is piped straight through — an ISO is gigabytes, and buffering one
// would cap the dashboard at the container's RAM. The call then waits
// for the middleware's filesystem job, so the caller hears the real
// verdict, not just "bytes sent". name is the file's plain name.
func (c *Client) UploadISO(ctx context.Context, dataset, name string, size int64, body io.Reader) error {
	if err := ValidDatasetName(dataset); err != nil {
		return fmt.Errorf("upload target: %w", err)
	}
	if name == "" || strings.ContainsAny(name, "/") || strings.HasPrefix(name, ".") ||
		!strings.HasSuffix(strings.ToLower(name), ".iso") {
		return fmt.Errorf("upload name %q is not a plain .iso file name", name)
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

	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: c.tls},
		Timeout:   clocks.ISOUploadTimeout,
	}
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
	// The multipart landing is not the verdict: filesystem.put runs as
	// a middleware job, and only its state says the file is there.
	if _, err := c.Call(ctx, "core.job_wait", reply.JobID); err != nil {
		return fmt.Errorf("uploaded, but the middleware job did not answer: %w", err)
	}
	// job_wait swallows the job's own failure state — ask for it.
	raw, err := c.Call(ctx, "core.get_jobs", [][]any{{"id", "=", reply.JobID}})
	if err != nil {
		return fmt.Errorf("uploaded, but the job status could not be read: %w", err)
	}
	var jobs []struct {
		State string `json:"state"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &jobs); err != nil || len(jobs) == 0 {
		return fmt.Errorf("uploaded, but the job status could not be read: %.120s", raw)
	}
	if jobs[0].State != "SUCCESS" {
		return fmt.Errorf("upload job %s: %s", jobs[0].State, jobs[0].Error)
	}
	return nil
}

// uploadURL is the /_upload endpoint's address. A scheme-ful host is
// the test seam — and it arrives as ws:// or wss://, the websocket
// dial's form, because the fake serves both faces from one
// server. Translate to the HTTP scheme the upload face speaks;
// production (a bare host) always dials https.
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
		// The seam host carries the websocket path; the upload face
		// sits at the server root.
		if i := strings.Index(rest, "/"); i >= 0 {
			rest = rest[:i]
		}
		return scheme + "://" + rest + "/_upload"
	}
	return "https://" + host + "/_upload"
}
