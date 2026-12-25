package web

// actions_routes.go is the HTTP side of internal/actions. It submits a
// verb, lists the jobs, and shuts down all VMs. Every route here is behind
// requireToken AND csrfGuard. The tier exists only when -allow-actions is
// on. A read-only deployment does not hide these routes; it never
// registers them.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"pademelon/internal/actions"
	"pademelon/internal/clocks"
	"pademelon/internal/truenas"
)

// The origin header that an action POST must carry, and the value that
// the page sends. This is the only definition. The guard, the tests and
// the JS check test all use it, so no copies can become different.
const (
	CSRFHeaderName  = "X-Requested-With"
	CSRFHeaderValue = "pademelon"
)

// csrfGuard is the second lock on the action routes. The session cookie
// is SameSite=Lax, so the browser does not send it with a cross-site POST.
// The custom header also makes a cross-site request need a CORS preflight,
// and Pademelon never answers a preflight. The page's fetches set the
// header, and nothing else sends it.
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

// handleSubmitAction checks the verb and gives the request to the job
// store. It never calls libvirt. When it returns, the store queued or
// refused the job, and the runner does the rest.
func (s *Server) handleSubmitAction(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	action, err := actions.ParseAction(r.PathValue("action"))
	if err != nil {
		// An unknown verb is a wrong address, not a bad request body.
		http.NotFound(w, r)
		return
	}

	var job *actions.Job
	if action == actions.ActionSnapshot {
		// The body is optional. It carries the name that the user chose.
		var body struct {
			Name string `json:"name"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request body"})
			return
		}
		job, err = s.actions.SubmitSnapshot(name, body.Name)
	} else {
		job, err = s.actions.Submit(name, action)
	}
	switch {
	case err == nil:
	case errors.Is(err, actions.ErrUnknownDomain):
		http.NotFound(w, r)
		return
	case errors.Is(err, actions.ErrBadSnapshotName):
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, actions.ErrInvalidState):
		s.actionJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, actions.ErrAgentUnsupported):
		s.actionJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, actions.ErrInFlight):
		// 409 with the job that runs now. The caller can watch it,
		// and does not start a second one.
		s.actionJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "job": job})
		return
	case errors.Is(err, actions.ErrMiddlewareOff):
		// The integration is off, so the page must not show the button.
		// Thus this is "service unavailable", not a client error.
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

	// The id guard can need a new middleware fetch. A limit keeps the
	// submit from a hang: it waits for one running fetch at most, then
	// runs its own.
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
		// The store could not check the id against the middleware.
		// This means "try again", not "no such snapshot".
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
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "create needs a JSON body with name, memoryMiB, vcpus and the other create fields"})
		return
	}

	var job *actions.Job
	var err error
	if opts.CloneOf > 0 {
		job, err = s.vms.SubmitCloneVM(opts.CloneOf, opts.Name, opts.CloneDisks)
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

// vmIDFor finds the middleware VM id of a domain that the poller
// reported. The second value is the reason for a refusal: a name
// that the poller did not see, or a domain name without a TrueNAS
// id. You can edit only VMs that the middleware made, and a request
// can never give an id itself.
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
	// The body uses the camelCase tags of UpdateVMOpts. Domain and ID come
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
	// The submit checks the device id live. The context limits the
	// wait for that check, never the job.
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

// handleISOUpload streams one image (an ISO or a disk image) from the
// browser into the image location. An optional sha256 field before the
// file sets the expected hash. The server checks it while the file
// streams. The write is a middleware call. But it does
// not change a VM, as the other writes here do. It is one stream that
// lives as long as the request, so a job in the registry gives no
// advantage. The upload progress of the browser is the progress. The
// token and CSRF guards still apply, as for every write. The body is a
// file, not a field, so the route sets no size limit.
// clocks.ImageUploadTimeout is the time limit.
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
	dataset, sum := "", ""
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
		if part.FormName() == "sha256" {
			b, _ := io.ReadAll(io.LimitReader(part, 256))
			if sum, err = truenas.NormalizeSHA256(string(b)); err != nil {
				s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			continue
		}
		if part.FormName() == "file" {
			// The dataset must be known before the file streams. The
			// uploader checks it again, and a bad target must fail
			// before gigabytes move.
			if err := truenas.ValidDatasetName(dataset); err != nil {
				s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "the request carries no image location — pick one in settings"})
				return
			}
			name := part.FileName()
			if err := truenas.ValidImageName(name); err != nil {
				s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			// An .img file is saved as .raw, so it can become a VM disk.
			name = truenas.StoredImageName(name)
			ctx, cancel := context.WithTimeout(r.Context(), clocks.ImageUploadTimeout)
			defer cancel()
			s.log.Info("image upload started", "dataset", dataset, "name", name, "sha256", sum != "")
			body := truenas.NewSHA256Reader(part, sum)
			if err := s.isos.UploadImage(ctx, dataset, name, 0, body); err != nil {
				if herr := body.Mismatch(); herr != nil {
					err = fmt.Errorf("%v. The file can stay in the dataset as %s. Delete it in TrueNAS", herr, name)
					s.log.Warn("image upload hash mismatch", "dataset", dataset, "name", name, "err", err)
					s.actionJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
					return
				}
				s.log.Error("image upload failed", "dataset", dataset, "name", name, "err", err)
				s.actionJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
				return
			}
			s.log.Info("image upload finished", "dataset", dataset, "name", name)
			reply := map[string]string{"uploaded": name}
			if sum != "" {
				reply["sha256"] = "matches"
			}
			s.actionJSON(w, http.StatusOK, reply)
			return
		}
		_, _ = io.Copy(io.Discard, part)
	}
	s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "the multipart body carried no file"})
}

// handleShutdownAll plans the graceful shutdowns, one after the other, and
// returns the plan at once. The submissions run in the background.
func (s *Server) handleShutdownAll(w http.ResponseWriter, r *http.Request) {
	planned, skipped := s.actions.ShutdownAll()
	s.log.Info("bulk shutdown planned", "planned", planned, "skipped", skipped)
	s.actionJSON(w, http.StatusOK, map[string]any{"planned": planned, "skipped": skipped})
}

// handleJobs is the audit view. It lists every job in the registry, the
// oldest first. The poller, not this list, is the source of truth about
// the guests. The list tells you what you asked for and what occurred.
func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	s.actionJSON(w, http.StatusOK, map[string]any{"jobs": s.actions.List()})
}

// actionJSON writes the small JSON envelope of every action route.
func (s *Server) actionJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(body)
}
