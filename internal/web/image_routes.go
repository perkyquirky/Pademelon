package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"pademelon/internal/imagefetch"
)

// ImageFetcher downloads images from a URL into the image location.
// *imagefetch.Fetcher is one. Nil turns the download routes off.
type ImageFetcher interface {
	Start(req imagefetch.Request) (imagefetch.Job, error)
	List() []imagefetch.Job
	Cancel(id string) error
	AllowLAN() bool
}

// maxDownloadBody is the size limit of a download request.
const maxDownloadBody = 8 << 10

// registerImageRoutes adds the download routes. A download makes
// Pademelon fetch a URL that the user gives, so the routes need the
// login token in all cases, also on a deployment that is open without
// a token. They also need tier 3, as the upload does.
func (s *Server) registerImageRoutes(mux *http.ServeMux) {
	if s.images == nil || s.auth.token == "" {
		return
	}
	mux.Handle("POST /api/image/download", s.requireToken(csrfGuard(s.tier3(http.HandlerFunc(s.handleImageDownload)))))
	mux.Handle("GET /api/image/downloads", s.requireToken(s.tier3(http.HandlerFunc(s.handleImageDownloads))))
	mux.Handle("POST /api/image/downloads/{id}/cancel", s.requireToken(csrfGuard(s.tier3(http.HandlerFunc(s.handleImageCancel)))))
}

// handleImageDownload starts one download. The reply is the job. The
// page polls the job list for the progress.
func (s *Server) handleImageDownload(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Dataset string `json:"dataset"`
		URL     string `json:"url"`
		Name    string `json:"name"`
		SHA256  string `json:"sha256"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxDownloadBody)).Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "a download needs a JSON body: {dataset, url, name, sha256}"})
		return
	}
	job, err := s.images.Start(imagefetch.Request{Dataset: body.Dataset, URL: body.URL, Name: body.Name, SHA256: body.SHA256})
	switch {
	case errors.Is(err, imagefetch.ErrBadRequest):
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, imagefetch.ErrBusy):
		s.actionJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case err != nil:
		s.actionJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	default:
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleImageDownloads lists the downloads, the newest first.
func (s *Server) handleImageDownloads(w http.ResponseWriter, _ *http.Request) {
	s.actionJSON(w, http.StatusOK, map[string]any{"jobs": s.images.List(), "allowLan": s.images.AllowLAN()})
}

// handleImageCancel stops one running download.
func (s *Server) handleImageCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.images.Cancel(id); err != nil {
		if errors.Is(err, imagefetch.ErrUnknownJob) {
			http.NotFound(w, r)
			return
		}
		s.actionJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.log.Info("image download canceled", "job", id)
	s.actionJSON(w, http.StatusOK, map[string]string{"canceled": id})
}
