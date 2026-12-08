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

// handleTruenasStatus answers "is the middleware integration on, and is
// its connection up?". It exists even when the integration is off — the
// page needs "off" and "down" to look different, and capabilities alone
// cannot say which one is currently true.
func (s *Server) handleTruenasStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	if s.truenas == nil {
		s.writeJSON(w, map[string]any{"enabled": false})
		return
	}
	st := s.truenas.Status()
	s.writeJSON(w, map[string]any{
		"enabled":   true,
		"connected": st.Connected,
		"version":   st.Version,
		"error":     st.Error,
		"since":     st.Since,
		"host":      st.Host,
		"fullAdmin": st.FullAdmin,
	})
}

// handleVMSnapshots serves one VM's zvol snapshot list. This is the one
// read route that can trigger work: the middleware list is too expensive
// to gather on a timer (a dataset with years of auto-* snapshots), so a
// force request starts an on-demand fetch in internal/snapshots and the
// reply says "fetching" until it lands. A non-force request answers from
// what is held. An unknown name gets a 404, same guard as the XML route:
// only what the poller reported is served.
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
// time. Like POST /api/refresh it is fire-and-forget: the reply counts
// what was queued, and open panels pick the results up on their ticks.
func (s *Server) handleRefreshSnapshots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if s.snaps == nil {
		http.Error(w, "middleware integration is off", http.StatusServiceUnavailable)
		return
	}
	fmt.Fprintf(w, "requested %d\n", s.snaps.RefreshAll())
}

// handleWizard gathers the create dialog's three pick lists in one
// round trip: the clone sources, the bridge choices, and the ISO
// files in the settings' image location (the ?image= parameter —
// empty or absent means no location chosen yet, and the ISO list is
// simply empty rather than an error). Three middleware reads, each
// bounded by the middleware timeout; a middleware failure answers
// 502 with its reason rather than a half-empty dialog.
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
	if image := r.URL.Query().Get("image"); image != "" {
		if isos, err = s.wizard.ISOs(ctx, image); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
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
	s.writeJSON(w, map[string]any{"vms": vms, "bridges": bridges, "isos": isos})
}

// handleVMConfig gathers the edit dialog's whole opening view: the
// VM's editable config, its device rows, and the wizard's bridge
// and ISO lists (a device edit needs them). The middleware VM id
// comes from the poller's cache — the domain name's TrueNAS
// prefix — never from the request. A VM whose name carries no
// middleware id is answered honestly: it was not created by
// TrueNAS and has nothing to edit here.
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
	if image := r.URL.Query().Get("image"); image != "" {
		if isos, err = s.wizard.ISOs(ctx, image); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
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
	// speak the middleware's snake_case, and the page should not have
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
			"autostart":   inst.Autostart,
			"status":      inst.Status,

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
		"devices": devices,
		"bridges": bridges,
		"isos":    isos,
	})
}

// handleDatasets serves the settings dialog's two location pickers. It
// is the one read route that waits on the middleware for its answer —
// pool.dataset.query is a single cheap call, nothing like the
// per-dataset snapshot sweeps, so no fetch queue stands between it and
// the reply. A failure answers with the middleware's own refusal text:
// the client surfaces it verbatim, and rewording it would only hide the
// privilege or version problem it names.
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
