package web

// actions_routes.go is the HTTP face of internal/actions: submit a verb,
// list the jobs, bulk shutdown. Every route here sits behind requireToken
// AND csrfGuard, and the whole tier only exists when -allow-actions is on —
// a read-only deployment does not just hide these routes, it never
// registers them.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"pademelon/internal/actions"
	"pademelon/internal/clocks"
	"pademelon/internal/truenas"
)

// The proof-of-origin header action POSTs must carry, and the value the
// page sends with it. Named once here so the guard, the tests and the JS
// pin test all reference the same definition instead of copy-pasted
// literals that can drift apart quietly.
const (
	CSRFHeaderName  = "X-Requested-With"
	CSRFHeaderValue = "pademelon"
)

// csrfGuard is the second lock on the action routes. The session cookie is
// SameSite=Lax, which already keeps it off cross-site POSTs; requiring a
// custom header as well means a drive-by needs a CORS preflight, and
// Pademelon never answers preflights. The page's fetches set the header;
// nothing else sends it.
func csrfGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(CSRFHeaderName) == "" {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "missing "+CSRFHeaderName+" header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleSubmitAction validates the verb and hands the request to the job
// store. It never talks to libvirt itself: by the time this returns, the
// job is queued (or refused) and the runner owns the rest.
func (s *Server) handleSubmitAction(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	action, err := actions.ParseAction(r.PathValue("action"))
	if err != nil {
		// An unknown verb is a wrong address, not a bad request body.
		http.NotFound(w, r)
		return
	}

	job, err := s.actions.Submit(name, action)
	switch {
	case err == nil:
	case errors.Is(err, actions.ErrUnknownDomain):
		http.NotFound(w, r)
		return
	case errors.Is(err, actions.ErrInvalidState):
		s.actionJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, actions.ErrInFlight):
		// 409 with the job that is already running — the caller can
		// watch that one instead of starting a twin.
		s.actionJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "job": job})
		return
	case errors.Is(err, actions.ErrMiddlewareOff):
		// The integration is off; the page should not have offered the
		// button, so this is "service unavailable", not a client error.
		s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	default:
		s.log.Error("action submit failed", "domain", name, "action", action, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	s.log.Info("action submitted", "domain", name, "action", action, "job", job.ID)
	s.actionJSON(w, http.StatusAccepted, job)
}

// handleRestore is the §8.6 two-path entry point. The body carries the
// mode and the acknowledgement the dialog computed; the store's submit
// validation is the second lock on the dangerous combinations.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	name, snapshot := r.PathValue("name"), r.PathValue("snapshot")
	var body struct {
		Mode       string `json:"mode"`
		StartAfter bool   `json:"startAfter"`
		Ack        bool   `json:"ack"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "restore needs a JSON body: {mode, startAfter, ack}"})
		return
	}

	// The id guard may need a fresh middleware fetch, bounded so the
	// submit cannot hang: it waits behind at most one in-flight fetch,
	// then runs its own.
	vctx, cancel := context.WithTimeout(r.Context(), clocks.SnapshotFetchBudget)
	defer cancel()
	job, err := s.actions.SubmitRestore(vctx, name, actions.RestoreOpts{
		SnapshotID: snapshot,
		Mode:       body.Mode,
		StartAfter: body.StartAfter,
		Ack:        body.Ack,
	})
	switch {
	case err == nil:
	case errors.Is(err, actions.ErrGuardUnavailable):
		// The id could not be checked against the middleware — "try
		// again", not "no such snapshot".
		s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, actions.ErrUnknownDomain), errors.Is(err, actions.ErrUnknownSnapshot):
		http.NotFound(w, r)
		return
	case errors.Is(err, actions.ErrBadRestore):
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, actions.ErrInvalidState):
		s.actionJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, actions.ErrInFlight):
		s.actionJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "job": job})
		return
	case errors.Is(err, actions.ErrMiddlewareOff):
		s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	default:
		s.log.Error("restore submit failed", "domain", name, "snapshot", snapshot, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	s.log.Info("restore submitted", "domain", name, "snapshot", snapshot, "mode", body.Mode, "job", job.ID)
	s.actionJSON(w, http.StatusAccepted, job)
}

// handleDelete queues a snapshot deletion. One danger confirm on the
// page, one id guard here, and the audit view keeps the record.
func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	name, snapshot := r.PathValue("name"), r.PathValue("snapshot")

	// Same bounded guard as the restore route.
	vctx, cancel := context.WithTimeout(r.Context(), clocks.SnapshotFetchBudget)
	defer cancel()
	job, err := s.actions.SubmitDelete(vctx, name, snapshot)
	switch {
	case err == nil:
	case errors.Is(err, actions.ErrGuardUnavailable):
		s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, actions.ErrUnknownDomain), errors.Is(err, actions.ErrUnknownSnapshot):
		http.NotFound(w, r)
		return
	case errors.Is(err, actions.ErrInFlight):
		s.actionJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "job": job})
		return
	case errors.Is(err, actions.ErrMiddlewareOff):
		s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	default:
		s.log.Error("delete submit failed", "domain", name, "snapshot", snapshot, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	s.log.Info("delete submitted", "domain", name, "snapshot", snapshot, "job", job.ID)
	s.actionJSON(w, http.StatusAccepted, job)
}

// handleCreateVM is the wizard's submit: one bounded decode, one
// shape check behind the store's submit, then the job registry
// owns the sequence. A clone request (cloneOf > 0) routes to the
// clone submit; everything else builds fresh.
func (s *Server) handleCreateVM(w http.ResponseWriter, r *http.Request) {
	var opts actions.CreateVMOpts
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&opts); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "create needs a JSON body: {name, memoryMiB, vcpus, ...}"})
		return
	}

	var job *actions.Job
	var err error
	if opts.CloneOf > 0 {
		job, err = s.vms.SubmitCloneVM(opts.CloneOf, opts.Name)
	} else {
		job, err = s.vms.SubmitCreateVM(opts)
	}
	switch {
	case err == nil:
	case errors.Is(err, actions.ErrBadCreate):
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, actions.ErrInFlight):
		s.actionJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "job": job})
		return
	case errors.Is(err, actions.ErrMiddlewareOff):
		s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	default:
		s.log.Error("create submit failed", "name", opts.Name, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	s.log.Info("create submitted", "name", opts.Name, "clone_of", opts.CloneOf, "job", job.ID)
	s.actionJSON(w, http.StatusAccepted, job)
}

// vmIDFor resolves the middleware VM id for a domain the poller
// reported. The second return is a refusal reason: a name the
// poller never saw, or a domain whose name carries no TrueNAS id —
// only VMs the middleware created can be edited, and the request
// can never name an id itself.
func (s *Server) vmIDFor(name string) (int, string) {
	for _, vm := range s.cache.Get().VMs {
		if vm.Domain == name {
			if vm.ID == 0 {
				return 0, "the domain name carries no TrueNAS VM id — only VMs the middleware created can be edited"
			}
			return vm.ID, ""
		}
	}
	return 0, "unknown domain"
}

// editSentinel maps the edit submits' sentinel errors onto status
// codes. Shared by all three routes; the create route keeps its
// own switch because its body differs.
func (s *Server) editSentinel(w http.ResponseWriter, domain string, job *actions.Job, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, actions.ErrBadCreate), errors.Is(err, actions.ErrBadUpdate), errors.Is(err, actions.ErrBadTask), errors.Is(err, actions.ErrBadMove):
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, actions.ErrUnknownDevice), errors.Is(err, actions.ErrUnknownDomain):
		s.actionJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, actions.ErrGuardUnavailable):
		s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
	case errors.Is(err, actions.ErrInvalidState):
		s.actionJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, actions.ErrInFlight):
		s.actionJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "job": job})
	case errors.Is(err, actions.ErrMiddlewareOff):
		s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
	default:
		s.log.Error("edit submit failed", "domain", domain, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
	return false
}

// handleVMUpdate saves the edit dialog's settings half.
func (s *Server) handleVMUpdate(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	id, why := s.vmIDFor(domain)
	if id == 0 {
		s.actionJSON(w, http.StatusNotFound, map[string]string{"error": why})
		return
	}
	// The body speaks UpdateVMOpts' camelCase tags. Domain and ID come
	// from the cache, never from the request.
	var body actions.UpdateVMOpts
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "update needs a JSON body"})
		return
	}
	body.Domain, body.ID = domain, id
	job, err := s.vms.SubmitVMUpdate(body)
	if s.editSentinel(w, domain, job, err) {
		s.log.Info("update submitted", "domain", domain, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleDeviceUpdate changes one device's attributes.
func (s *Server) handleDeviceUpdate(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	id, why := s.vmIDFor(domain)
	if id == 0 {
		s.actionJSON(w, http.StatusNotFound, map[string]string{"error": why})
		return
	}
	var body struct {
		Device     int            `json:"device"`
		Attributes map[string]any `json:"attributes"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "device update needs a JSON body: {device, attributes}"})
		return
	}
	// The device id is guarded live at submit; the context bounds
	// that guard wait, never the job.
	vctx, cancel := context.WithTimeout(r.Context(), clocks.SnapshotFetchBudget)
	defer cancel()
	job, err := s.vms.SubmitDeviceUpdate(vctx, actions.DeviceUpdateOpts{
		Domain: domain, VMID: id, Device: body.Device, Attributes: body.Attributes,
	})
	if s.editSentinel(w, domain, job, err) {
		s.log.Info("device update submitted", "domain", domain, "device", body.Device, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleDeviceAdd attaches one new device. The body carries exactly
// one of iso, disk, nic or display, in the create wizard's shapes. The
// VM id comes from the cache, never from the request.
func (s *Server) handleDeviceAdd(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	id, why := s.vmIDFor(domain)
	if id == 0 {
		s.actionJSON(w, http.StatusNotFound, map[string]string{"error": why})
		return
	}
	var body actions.DeviceAddOpts
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "device add needs a JSON body: {iso|disk|nic|display}"})
		return
	}
	body.Domain, body.VMID = domain, id
	job, err := s.vms.SubmitDeviceAdd(r.Context(), body)
	if s.editSentinel(w, domain, job, err) {
		s.log.Info("device add submitted", "domain", domain, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleZvolMove moves a disk's zvol to another dataset. The VM id
// comes from the cache; the device id is checked live at submit.
func (s *Server) handleZvolMove(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	id, why := s.vmIDFor(domain)
	if id == 0 {
		s.actionJSON(w, http.StatusNotFound, map[string]string{"error": why})
		return
	}
	var body actions.MoveOpts
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "a move needs a JSON body: {device, target, name}"})
		return
	}
	body.Domain, body.VMID = domain, id
	vctx, cancel := context.WithTimeout(r.Context(), clocks.SnapshotFetchBudget)
	defer cancel()
	job, err := s.zvols.SubmitZvolMove(vctx, body)
	if s.editSentinel(w, domain, job, err) {
		s.log.Info("zvol move submitted", "domain", domain, "device", body.Device, "target", body.Target+"/"+body.Name, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleZvolDestroy destroys a zvol that no VM uses: the old zvol left
// after a move to another pool.
func (s *Server) handleZvolDestroy(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	var body struct {
		Dataset string `json:"dataset"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "a destroy needs a JSON body: {dataset}"})
		return
	}
	vctx, cancel := context.WithTimeout(r.Context(), clocks.SnapshotFetchBudget)
	defer cancel()
	job, err := s.zvols.SubmitZvolDestroy(vctx, domain, body.Dataset)
	if s.editSentinel(w, domain, job, err) {
		s.log.Info("zvol destroy submitted", "domain", domain, "dataset", body.Dataset, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleDeviceDelete removes one device. Zvol and RawFile are the
// operator's data-destroying choices from the dialog's checkboxes.
func (s *Server) handleDeviceDelete(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	id, why := s.vmIDFor(domain)
	if id == 0 {
		s.actionJSON(w, http.StatusNotFound, map[string]string{"error": why})
		return
	}
	var body struct {
		Device  int  `json:"device"`
		Zvol    bool `json:"zvol"`
		RawFile bool `json:"rawFile"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "device delete needs a JSON body: {device, zvol, rawFile}"})
		return
	}
	vctx, cancel := context.WithTimeout(r.Context(), clocks.SnapshotFetchBudget)
	defer cancel()
	job, err := s.vms.SubmitDeviceDelete(vctx, actions.DeviceDeleteOpts{
		Domain: domain, VMID: id, Device: body.Device, Zvol: body.Zvol, RawFile: body.RawFile,
	})
	if s.editSentinel(w, domain, job, err) {
		s.log.Info("device delete submitted", "domain", domain, "device", body.Device, "zvol", body.Zvol, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleVMDelete deletes one VM. The body carries the name that the user
// typed, and the choice to destroy the disks. The store checks the name
// again and refuses a VM that is not stopped.
func (s *Server) handleVMDelete(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	id, why := s.vmIDFor(domain)
	if id == 0 {
		s.actionJSON(w, http.StatusNotFound, map[string]string{"error": why})
		return
	}
	var body struct {
		Confirm string `json:"confirm"`
		Zvols   bool   `json:"zvols"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "a VM delete needs a JSON body: {confirm, zvols}"})
		return
	}
	vctx, cancel := context.WithTimeout(r.Context(), clocks.SnapshotFetchBudget)
	defer cancel()
	job, err := s.vms.SubmitVMDelete(vctx, actions.VMDeleteOpts{
		Domain: domain, VMID: id, Confirm: body.Confirm, Zvols: body.Zvols,
	})
	if s.editSentinel(w, domain, job, err) {
		s.log.Info("vm delete submitted", "domain", domain, "zvols", body.Zvols, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleISOUpload streams one ISO from the browser into the
// settings' image location. The write is a middleware call, but
// unlike every other write here it is not a VM state change: it is
// one streaming pass-through whose lifecycle is the request itself,
// so a job registry entry would buy nothing — the browser's upload
// progress is the progress. Token and CSRF still gate it like every
// write. The body is a file, not a field, so a byte cap would only
// turn a big ISO into a smaller-disk error with extra steps; the
// middleware client's own upload bound is the timeout that applies.
func (s *Server) handleISOUpload(w http.ResponseWriter, r *http.Request) {
	if s.isos == nil {
		http.Error(w, "middleware integration is off", http.StatusServiceUnavailable)
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "upload needs a multipart body: {dataset, file}"})
		return
	}
	dataset := ""
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "the multipart body broke: " + err.Error()})
			return
		}
		if part.FormName() == "dataset" {
			b, _ := io.ReadAll(io.LimitReader(part, 256))
			dataset = strings.TrimSpace(string(b))
			continue
		}
		if part.FormName() == "file" {
			// The dataset must be settled before the file streams:
			// the uploader re-validates it, and a bad target must
			// fail before gigabytes move.
			if err := truenas.ValidDatasetName(dataset); err != nil {
				s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "the request carries no image location — pick one in settings"})
				return
			}
			name := part.FileName()
			s.log.Info("iso upload started", "dataset", dataset, "name", name)
			if err := s.isos.UploadISO(r.Context(), dataset, name, 0, part); err != nil {
				s.log.Error("iso upload failed", "dataset", dataset, "name", name, "err", err)
				s.actionJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
				return
			}
			s.log.Info("iso upload finished", "dataset", dataset, "name", name)
			s.actionJSON(w, http.StatusOK, map[string]string{"uploaded": name})
			return
		}
		_, _ = io.Copy(io.Discard, part)
	}
	s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "the multipart body carried no file"})
}

// handleShutdownAll plans the staggered graceful shutdown and returns the
// plan immediately — the staggered submissions happen in the background.
func (s *Server) handleShutdownAll(w http.ResponseWriter, r *http.Request) {
	planned, skipped := s.actions.ShutdownAll()
	s.log.Info("bulk shutdown planned", "planned", planned, "skipped", skipped)
	s.actionJSON(w, http.StatusOK, map[string]any{"planned": planned, "skipped": skipped})
}

// handleJobs is the audit view: every job still in the registry, oldest
// first. Nothing here is authoritative about the guests — the poller is —
// but it answers "what did I just ask for, and did it land?".
func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	s.actionJSON(w, http.StatusOK, map[string]any{"jobs": s.actions.List()})
}

// actionJSON writes the small JSON envelope every action route speaks.
func (s *Server) actionJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(body)
}
