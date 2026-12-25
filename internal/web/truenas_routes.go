package web

// truenas_routes.go is the read side of the middleware integration: the
// connection status, the per-VM snapshot list and the settings dialog's
// dataset list. The client's Run loop
// owns the connection; the snapshot service owns the lists. This file
// only glues them to HTTP.

import (
	"encoding/json"
	"fmt"
	"net/http"

	"pademelon/internal/model"
	"pademelon/internal/truenas"
)

// handleTruenasStatus tells if the middleware connection is up, and if
// Pademelon is locked. It answers also while Pademelon is locked, so the
// page can show why.
func (s *Server) handleTruenasStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	st := s.truenasStatus()
	_, reason := s.lockReason()
	s.writeJSON(w, map[string]any{
		// ready is true when the API routes answer. reason tells why
		// they do not.
		"ready":  reason == "",
		"reason": reason,
		// missing names the necessary settings that have no value.
		"missing":   s.missing,
		"connected": st.Connected,
		"version":   st.Version,
		"error":     st.Error,
		"since":     st.Since,
		"host":      st.Host,
	})
}

// handleVMSnapshots serves the zvol snapshot list of one VM. This is the
// one read route that can start work. The middleware list is too slow to
// collect on a timer, for example for a dataset with years of auto-
// snapshots. Thus a force request starts a fetch in internal/snapshots,
// and the reply says "fetching" until the fetch is done. A request
// without force answers from the list in memory. An unknown name gets a
// 404, as on the XML route: the route serves only what the poller
// reported.
func (s *Server) handleVMSnapshots(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	known := false
	for _, vm := range s.cache.Get().VMs {
		if vm.Domain == name {
			known = true
			break
		}
	}
	if !known {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if s.snaps == nil {
		// Integration off: the page needs "off" to look different from
		// "down", so truenas is null rather than a status object.
		s.writeJSON(w, map[string]any{
			"domain":    name,
			"truenas":   nil,
			"snapshots": []model.ZfsSnapshot{},
		})
		return
	}

	force := r.URL.Query().Get("force") == "1"
	st := s.snaps.Request(name, force)
	snaps := st.Snapshots
	if snaps == nil {
		snaps = []model.ZfsSnapshot{}
	}
	s.writeJSON(w, map[string]any{
		"domain":    name,
		"fetched":   st.FetchedAt,
		"fetching":  st.Fetching,
		"stale":     st.Stale,
		"error":     st.Error,
		"truenas":   truenasView(st.Status),
		"snapshots": snaps,
	})
}

// truenasView is the status block the panel renders: the connection state
// at the last fetch attempt, with the reason it failed when it did.
func truenasView(st truenas.Status) map[string]any {
	return map[string]any{
		"connected": st.Connected,
		"version":   st.Version,
	}
}

// handleRefreshSnapshots queues a middleware fetch for every VM, one at a
// time. Like POST /api/refresh, it does not wait. The reply gives the
// number of queued fetches, and open panels get the results at their
// ticks.
func (s *Server) handleRefreshSnapshots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if s.snaps == nil {
		http.Error(w, "middleware integration is off", http.StatusServiceUnavailable)
		return
	}
	fmt.Fprintf(w, "requested %d\n", s.snaps.RefreshAll())
}

// handleWizard collects the three lists of the create dialog in one
// request. They are the clone sources, the bridge choices, and the ISO
// files in the image location of the settings. The ?image= parameter
// gives the location. If it is empty or missing, the ISO list is empty,
// and that is not an error. The route makes three middleware reads, and
// the middleware timeout limits each one. A middleware failure gives 502
// with its reason, not a dialog with missing lists.
func (s *Server) handleWizard(w http.ResponseWriter, r *http.Request) {
	if s.wizard == nil {
		http.Error(w, "middleware integration is off", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	vms, err := s.wizard.VMs(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	bridges, err := s.wizard.NicAttachChoices(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	var isos []string
	var disks []truenas.DiskImage
	if image := r.URL.Query().Get("image"); image != "" {
		if isos, err = s.wizard.ISOs(ctx, image); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if disks, err = s.wizard.DiskImages(ctx, image); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	if disks == nil {
		disks = []truenas.DiskImage{}
	}
	if vms == nil {
		vms = []truenas.VMRow{}
	}
	if bridges == nil {
		bridges = []string{}
	}
	if isos == nil {
		isos = []string{}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// The list is empty when this TrueNAS release has no video choice.
	videoModels := truenas.VideoModels(s.truenasStatus().Version)
	s.writeJSON(w, map[string]any{"vms": vms, "bridges": bridges, "isos": isos, "diskImages": disks,
		"videoModels": videoModels})
}

// handleVMConfig collects all that the edit dialog shows when it opens.
// That is the configuration of the VM and its device rows. It is also
// the bridge and ISO lists of the wizard, which a device edit needs. The
// middleware VM id comes from the poller's cache: from the domain name,
// or on TrueNAS 27 from the VM list. It never comes from the request. A VM
// without a middleware id gets a clear answer: TrueNAS did not make that
// VM, and there is nothing to edit here.
func (s *Server) handleVMConfig(w http.ResponseWriter, r *http.Request) {
	if s.vmcfg == nil || s.wizard == nil {
		http.Error(w, "middleware integration is off", http.StatusServiceUnavailable)
		return
	}
	name := r.PathValue("name")
	id := 0
	for _, vm := range s.cache.Get().VMs {
		if vm.Domain == name {
			id = vm.ID
			break
		}
	}
	if id == 0 {
		http.NotFound(w, r)
		return
	}

	ctx := r.Context()
	inst, err := s.vmcfg.VMGet(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	devices, err := s.vmcfg.VMDevices(ctx, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	bridges, err := s.wizard.NicAttachChoices(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	var isos []string
	var disks []truenas.DiskImage
	if image := r.URL.Query().Get("image"); image != "" {
		if isos, err = s.wizard.ISOs(ctx, image); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if disks, err = s.wizard.DiskImages(ctx, image); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	if disks == nil {
		disks = []truenas.DiskImage{}
	}
	if devices == nil {
		devices = []truenas.VMDevice{}
	}
	if bridges == nil {
		bridges = []string{}
	}
	if isos == nil {
		isos = []string{}
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// Spelled out rather than marshalled from VMInstance: its tags
	// use the snake_case of the middleware, and the page should not have
	// to.
	s.writeJSON(w, map[string]any{
		"vm": map[string]any{
			"id":          inst.ID,
			"name":        inst.Name,
			"description": inst.Description,
			"memoryMiB":   inst.MemoryMiB,
			"vcpus":       inst.VCPUs,
			"bootloader":  inst.Bootloader,
			"cpuMode":     inst.CPUMode,
			"cpuModel":    inst.CPUModel,
			"time":        inst.Time,
			// Empty before TrueNAS 27. Then the dialog shows no choice.
			"videoModel": inst.VideoModel,
			"autostart":  inst.Autostart,
			"status":     inst.Status,

			"cores":             inst.Cores,
			"threads":           inst.Threads,
			"cpuset":            inst.CPUSet,
			"nodeset":           inst.NodeSet,
			"pinVcpus":          inst.PinVCPUs,
			"cpuTopology":       inst.CPUTopology,
			"hideFromMsr":       inst.HideFromMSR,
			"minMemoryMiB":      inst.MinMemoryMiB,
			"tpm":               inst.TPM,
			"machineType":       inst.MachineType,
			"archType":          inst.ArchType,
			"hyperv":            inst.HyperV,
			"shutdownTimeout":   inst.ShutdownTimeout,
			"suspendOnSnapshot": inst.SuspendOnSnapshot,
			"commandLineArgs":   inst.CommandLineArgs,
			"bootloaderOvmf":    inst.BootloaderOVMF,
			"secureBoot":        inst.SecureBoot,
		},
		"devices":    devices,
		"bridges":    bridges,
		"isos":       isos,
		"diskImages": disks,
	})
}

// handleVirtualSize gives the disk size of one disk image, so the page
// can make the new zvol large enough before the import. The middleware
// runs qemu-img info on the NAS.
func (s *Server) handleVirtualSize(w http.ResponseWriter, r *http.Request) {
	if s.wizard == nil {
		http.Error(w, "middleware integration is off", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	size, err := s.wizard.VirtualSize(r.Context(), q.Get("dataset"), q.Get("name"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, map[string]any{"size": size})
}

// handleDatasets serves the two location lists of the settings dialog.
// It is the one read route that waits for the middleware. The route
// makes one quick pool.dataset.query call, not a slow query for each
// dataset. Thus there is no fetch queue. A failure gives the
// middleware's own refusal text, unchanged. Other words would hide the
// privilege or version problem that the text names.
func (s *Server) handleDatasets(w http.ResponseWriter, r *http.Request) {
	if s.datasets == nil {
		http.Error(w, "middleware integration is off", http.StatusServiceUnavailable)
		return
	}
	datasets, err := s.datasets.Datasets(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if datasets == nil {
		datasets = []string{}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, map[string]any{"datasets": datasets})
}

// writeJSON is the small encoder the read routes share.
func (s *Server) writeJSON(w http.ResponseWriter, body any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(body)
}
