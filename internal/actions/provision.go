package actions

// provision.go — the middleware-side VM writes: create with device
// attach, and clone. The same zone rule as the snapshot calls: the
// vm.* verbs are only reachable from this package, and every one of
// them rides a job with steps, so the pills tell the story.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"pademelon/internal/clocks"
	"pademelon/internal/truenas"
)

// ErrBadCreate marks a create or clone request whose options fail
// their shape checks. The web layer maps it to a 400.
var ErrBadCreate = errors.New("bad create request")

// CreateVMOpts is what the wizard submits. The middleware re-checks
// every value against live host state; these fields are checked for
// shape only. Zero-value optionals mean "skip this device".
type CreateVMOpts struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	MemoryMiB   int    `json:"memoryMiB"`
	VCPUs       int    `json:"vcpus"`
	Bootloader  string `json:"bootloader"`
	CPUMode     string `json:"cpuMode"`
	CPUModel    string `json:"cpuModel"`
	Time        string `json:"time"`
	Autostart   bool   `json:"autostart"`

	// The fields below are optional. Zero means "leave it to the
	// middleware default".
	Cores             int    `json:"cores"`
	Threads           int    `json:"threads"`
	CPUSet            string `json:"cpuset"`
	NodeSet           string `json:"nodeset"`
	PinVCPUs          bool   `json:"pinVcpus"`
	CPUTopology       bool   `json:"cpuTopology"`
	HideFromMSR       bool   `json:"hideFromMsr"`
	MinMemoryMiB      int    `json:"minMemoryMiB"`
	BootloaderOVMF    string `json:"bootloaderOvmf"`
	SecureBoot        bool   `json:"secureBoot"`
	TPM               bool   `json:"tpm"`
	MachineType       string `json:"machineType"`
	ArchType          string `json:"archType"`
	HyperV            bool   `json:"hyperv"`
	ShutdownTimeout   int    `json:"shutdownTimeout"`
	SuspendOnSnapshot bool   `json:"suspendOnSnapshot"`
	CommandLineArgs   string `json:"commandLineArgs"`
	UUID              string `json:"uuid"`

	Disk    *CreateDisk    `json:"disk"`
	ISO     *CreateISO     `json:"iso"`
	NIC     *CreateNIC     `json:"nic"`
	Display *CreateDisplay `json:"display"`

	// CloneOf > 0 turns the request into a clone of that VM id: the
	// middleware copies its config, devices and zvol contents, and
	// every other field here is ignored.
	CloneOf int `json:"cloneOf"`
}

// CreateDisk provisions a zvol under the settings' zvol location.
type CreateDisk struct {
	Location       string `json:"location"`
	Zvol           string `json:"zvol"`
	SizeGiB        int    `json:"sizeGiB"`
	Bus            string `json:"bus"`
	IOType         string `json:"ioType"`
	LogicalSector  int    `json:"logicalSector"`
	PhysicalSector int    `json:"physicalSector"`
}

// CreateISO is an installer ISO from the settings' image location.
type CreateISO struct {
	Dataset string `json:"dataset"`
	Name    string `json:"name"`
}

// CreateNIC attaches to a host bridge.
type CreateNIC struct {
	Attach              string `json:"attach"`
	Type                string `json:"type"`
	MAC                 string `json:"mac"`
	TrustGuestRxFilters bool   `json:"trustGuestRxFilters"`
}

// CreateDisplay is the console. The password is required on 25.10.
// Web is a pointer so that a request without it keeps the web
// listener on, which the in-browser console needs.
type CreateDisplay struct {
	Type       string `json:"type"`
	Password   string `json:"password"`
	Port       int    `json:"port"`
	Resolution string `json:"resolution"`
	Bind       string `json:"bind"`
	Web        *bool  `json:"web"`
	WebPort    int    `json:"webPort"`
	Wait       bool   `json:"wait"`
}

// VMProvisioner is the vm.* middleware surface the provision jobs
// use. The snapshot verbs keep their own MiddlewareClient; widening
// that one to reach these would couple two features that fail
// independently. nil keeps create and clone refused at submit time.
type VMProvisioner interface {
	VMCreate(ctx context.Context, p truenas.VMCreateParams) (int, error)
	VMClone(ctx context.Context, id int, name string) error
	VMDelete(ctx context.Context, id int, zvols bool) error
	VMSetAutostart(ctx context.Context, id int, on bool) error
	VMAttachDisk(ctx context.Context, vmID, order int, d truenas.DiskDevice) error
	VMAttachCdrom(ctx context.Context, vmID, order int, path string) error
	VMAttachNic(ctx context.Context, vmID, order int, d truenas.NicDevice) error
	VMAttachDisplay(ctx context.Context, vmID, order int, d truenas.DisplayDevice) error
	VMUpdateFields(ctx context.Context, id int, fields map[string]any) error
	VMUpdateDevice(ctx context.Context, id int, fields map[string]any) error
	VMDeleteDevice(ctx context.Context, id int, zvol, rawFile, force bool) error
	VMDevices(ctx context.Context, id int) ([]truenas.VMDevice, error)
}

// SubmitCreateVM queues a fresh-VM build: create the row, attach
// each device in turn, enable autostart last. The middleware owns
// the deep checks (name collisions, memory limits, port clashes);
// this layer owns the shape checks and the sequencing, including
// the rollback below.
func (s *Store) SubmitCreateVM(opts CreateVMOpts) (*Job, error) {
	if s.cfg.Provisioner == nil {
		return nil, ErrMiddlewareOff
	}
	if opts.CloneOf > 0 {
		return nil, fmt.Errorf("%w: a clone request goes to SubmitCloneVM", ErrBadCreate)
	}
	if err := normalizeCreate(&opts); err != nil {
		return nil, err
	}
	job := &Job{
		ID:        s.cfg.NewID(),
		Domain:    opts.Name,
		Action:    ActionCreate,
		State:     StatePending,
		Requested: s.cfg.Now(),
		Steps:     createSteps(opts),
	}
	return s.registerProvision(job, func(ctx context.Context) (string, error) {
		return s.provisionCreate(ctx, job, opts)
	})
}

// SubmitCloneVM queues a clone: one middleware call that copies the
// source VM's config, devices and zvol contents under a new name.
func (s *Store) SubmitCloneVM(sourceID int, name string) (*Job, error) {
	if s.cfg.Provisioner == nil {
		return nil, ErrMiddlewareOff
	}
	if err := validVMName(name); err != nil {
		return nil, err
	}
	job := &Job{
		ID:        s.cfg.NewID(),
		Domain:    name,
		Action:    ActionClone,
		State:     StatePending,
		Requested: s.cfg.Now(),
		Steps:     []JobStep{{Name: StepClone, State: StepPending}},
	}
	return s.registerProvision(job, func(ctx context.Context) (string, error) {
		s.setStep(job, StepClone, StepActive, "")
		if err := s.cfg.Provisioner.VMClone(ctx, sourceID, name); err != nil {
			s.setStep(job, StepClone, StepFailed, err.Error())
			return "", err
		}
		s.setStep(job, StepClone, StepDone, fmt.Sprintf("from vm id %d", sourceID))
		return fmt.Sprintf("%s cloned from vm id %d", name, sourceID), nil
	})
}

// registerProvision is the create/clone counterpart of register:
// the same single-flight and the same clone-under-lock rules, but
// the runner never borrows the libvirt connection — a VM can be
// built while libvirt itself is restarting, and a failed dial must
// not fail a middleware job.
func (s *Store) registerProvision(job *Job, run func(ctx context.Context) (string, error)) (*Job, error) {
	s.mu.Lock()
	s.sweepLocked(s.cfg.Now())
	for _, j := range s.jobs {
		if j.Domain == job.Domain && j.Action == job.Action &&
			(j.State == StatePending || j.State == StateRunning) {
			inflight := clone(j)
			s.mu.Unlock()
			return inflight, ErrInFlight
		}
	}
	s.jobs[job.ID] = job
	out := clone(job)
	s.mu.Unlock()
	go s.runProvision(job, run)
	return out, nil
}

// runProvision mirrors run(): a bounded wall clock, steps marked
// failed on timeout, poller nudged at the end. No libvirt involved.
func (s *Store) runProvision(job *Job, run func(ctx context.Context) (string, error)) {
	s.mu.Lock()
	job.State = StateRunning
	s.mu.Unlock()

	type provisionResult struct {
		detail string
		err    error
	}
	done := make(chan provisionResult, 1)
	go func() {
		detail, err := run(context.Background())
		done <- provisionResult{detail, err}
	}()

	bound := s.provisionBound()
	if job.bound > 0 {
		bound = job.bound
	}
	select {
	case res := <-done:
		s.mu.Lock()
		if res.err != nil {
			job.State = StateFailed
			job.Detail = res.err.Error()
		} else {
			job.State = StateOK
			job.Detail = res.detail
		}
		s.mu.Unlock()
	case <-time.After(bound):
		s.mu.Lock()
		job.State = StateTimeout
		job.Detail = fmt.Sprintf("exceeded the %s bound; the middleware sequence was abandoned and the next poll tells the truth", bound)
		for i := range job.Steps {
			if job.Steps[i].State == StepActive {
				job.Steps[i].State = StepFailed
			}
		}
		s.mu.Unlock()
	}
	s.finish(job)
}

func (s *Store) provisionBound() time.Duration {
	if s.cfg.ProvisionTimeout > 0 {
		return s.cfg.ProvisionTimeout
	}
	return clocks.ProvisionTimeout
}

// createSteps pre-builds the pill list from what the wizard asked
// for — a device that was not requested simply never gets a pill.
func createSteps(opts CreateVMOpts) []JobStep {
	steps := []JobStep{{Name: StepCreate, State: StepPending}}
	if opts.ISO != nil {
		steps = append(steps, JobStep{Name: StepCdrom, State: StepPending})
	}
	if opts.Disk != nil {
		steps = append(steps, JobStep{Name: StepDisk, State: StepPending})
	}
	if opts.NIC != nil {
		steps = append(steps, JobStep{Name: StepNic, State: StepPending})
	}
	if opts.Display != nil {
		steps = append(steps, JobStep{Name: StepDisplay, State: StepPending})
	}
	if opts.Autostart {
		steps = append(steps, JobStep{Name: StepAutostart, State: StepPending})
	}
	return steps
}

// provisionCreate runs the build sequence. Devices attach with the
// ISO first in boot order so an installer VM boots its media before
// the disk. A device that fails to attach rolls the whole VM back:
// the middleware deletes the half-built row — zvols kept, never
// silently destroyed — and the error names what was kept, the same
// flow the TrueNAS UI's own wizard uses.
func (s *Store) provisionCreate(ctx context.Context, job *Job, opts CreateVMOpts) (string, error) {
	p := s.cfg.Provisioner

	s.setStep(job, StepCreate, StepActive, "")
	id, err := p.VMCreate(ctx, truenas.VMCreateParams{
		Name:        opts.Name,
		Description: opts.Description,
		MemoryMiB:   opts.MemoryMiB,
		VCPUs:       opts.VCPUs,
		Bootloader:  opts.Bootloader,
		CPUMode:     opts.CPUMode,
		CPUModel:    opts.CPUModel,
		Time:        opts.Time,

		Cores:             opts.Cores,
		Threads:           opts.Threads,
		CPUSet:            opts.CPUSet,
		NodeSet:           opts.NodeSet,
		PinVCPUs:          opts.PinVCPUs,
		CPUTopology:       opts.CPUTopology,
		HideFromMSR:       opts.HideFromMSR,
		MinMemoryMiB:      opts.MinMemoryMiB,
		BootloaderOVMF:    opts.BootloaderOVMF,
		SecureBoot:        opts.SecureBoot,
		TPM:               opts.TPM,
		ArchType:          opts.ArchType,
		MachineType:       opts.MachineType,
		HyperV:            opts.HyperV,
		ShutdownTimeout:   opts.ShutdownTimeout,
		SuspendOnSnapshot: opts.SuspendOnSnapshot,
		CommandLineArgs:   opts.CommandLineArgs,
		UUID:              opts.UUID,
	})
	if err != nil {
		s.setStep(job, StepCreate, StepFailed, err.Error())
		return "", err
	}
	s.setStep(job, StepCreate, StepDone, fmt.Sprintf("vm id %d", id))

	kept := []string{} // zvols provisioned before a failure; kept, named
	rollback := func(failedStep string, err error) error {
		s.skipPendingAfter(job, failedStep)
		s.setStep(job, failedStep, StepFailed, err.Error())
		if derr := p.VMDelete(ctx, id, false); derr != nil {
			s.setStep(job, StepCreate, StepFailed, "rollback failed")
			return fmt.Errorf("%v — rollback failed too (%v); vm id %d needs manual removal", err, derr, id)
		}
		s.setStep(job, StepCreate, StepFailed, "rolled back")
		if len(kept) > 0 {
			return fmt.Errorf("%v — the half-built VM was deleted; its zvol(s) %s were kept", err, strings.Join(kept, ", "))
		}
		return fmt.Errorf("%v — the half-built VM was deleted", err)
	}

	if opts.ISO != nil {
		s.setStep(job, StepCdrom, StepActive, "")
		path := "/mnt/" + opts.ISO.Dataset + "/" + opts.ISO.Name
		if err := p.VMAttachCdrom(ctx, id, 100, path); err != nil {
			return "", rollback(StepCdrom, err)
		}
		s.setStep(job, StepCdrom, StepDone, opts.ISO.Name)
	}
	if opts.Disk != nil {
		s.setStep(job, StepDisk, StepActive, "")
		zvol := opts.Disk.Location + "/" + opts.Disk.Zvol
		err := p.VMAttachDisk(ctx, id, 200, truenas.DiskDevice{
			Zvol:    zvol,
			SizeMiB: uint64(opts.Disk.SizeGiB) * 1024,
			Bus:     opts.Disk.Bus,

			IOType:         opts.Disk.IOType,
			LogicalSector:  opts.Disk.LogicalSector,
			PhysicalSector: opts.Disk.PhysicalSector,
		})
		if err != nil {
			return "", rollback(StepDisk, err)
		}
		kept = append(kept, zvol)
		s.setStep(job, StepDisk, StepDone, zvol)
	}
	if opts.NIC != nil {
		s.setStep(job, StepNic, StepActive, "")
		err := p.VMAttachNic(ctx, id, 300, truenas.NicDevice{
			Attach:              opts.NIC.Attach,
			Type:                opts.NIC.Type,
			MAC:                 opts.NIC.MAC,
			TrustGuestRxFilters: opts.NIC.TrustGuestRxFilters,
		})
		if err != nil {
			return "", rollback(StepNic, err)
		}
		s.setStep(job, StepNic, StepDone, opts.NIC.Attach)
	}
	if opts.Display != nil {
		s.setStep(job, StepDisplay, StepActive, "")
		err := p.VMAttachDisplay(ctx, id, 400, truenas.DisplayDevice{
			Type:     opts.Display.Type,
			Password: opts.Display.Password,
			Port:     opts.Display.Port,
			Bind:     opts.Display.Bind,

			Resolution: opts.Display.Resolution,
			WebPort:    opts.Display.WebPort,
			Wait:       opts.Display.Wait,
			NoWeb:      opts.Display.Web != nil && !*opts.Display.Web,
		})
		if err != nil {
			return "", rollback(StepDisplay, err)
		}
		s.setStep(job, StepDisplay, StepDone, "")
	}
	if opts.Autostart {
		s.setStep(job, StepAutostart, StepActive, "")
		if err := p.VMSetAutostart(ctx, id, true); err != nil {
			// A VM that built fine but will not auto-start is not a
			// broken VM — report it, keep the VM, no rollback.
			s.setStep(job, StepAutostart, StepFailed, err.Error())
			return fmt.Sprintf("%s created (autostart could not be enabled: %v)", opts.Name, err), nil
		}
		s.setStep(job, StepAutostart, StepDone, "")
	}
	return fmt.Sprintf("%s created (vm id %d)", opts.Name, id), nil
}

// skipPendingAfter marks every step after name as skipped, for the
// pills' benefit when a mid-sequence failure ends the job.
func (s *Store) skipPendingAfter(job *Job, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := false
	for i := range job.Steps {
		if job.Steps[i].Name == name {
			seen = true
			continue
		}
		if seen && job.Steps[i].State == StepPending {
			job.Steps[i].State = StepSkipped
		}
	}
}

// normalizeCreate applies the wizard's defaults and checks the
// shapes the middleware would reject anyway — failing here keeps
// the error next to the field that caused it, in the dialog, rather
// than as a middleware refusal mid-job with a half-built VM.
func normalizeCreate(opts *CreateVMOpts) error {
	if err := validVMName(opts.Name); err != nil {
		return err
	}
	if opts.MemoryMiB < 20 {
		return fmt.Errorf("%w: memory %d MiB is under the middleware's floor of 20", ErrBadCreate, opts.MemoryMiB)
	}
	if opts.VCPUs < 1 || opts.VCPUs > 64 {
		return fmt.Errorf("%w: %d vCPUs is not between 1 and 64", ErrBadCreate, opts.VCPUs)
	}
	if err := normalizeVMChoices(ErrBadCreate, &opts.Bootloader, &opts.CPUMode, &opts.Time); err != nil {
		return err
	}
	if err := normalizeVMExtras(ErrBadCreate, opts); err != nil {
		return err
	}
	if err := normalizeDisk(opts.Disk); err != nil {
		return err
	}
	if err := normalizeISO(opts.ISO); err != nil {
		return err
	}
	if err := normalizeNIC(opts.NIC); err != nil {
		return err
	}
	return normalizeDisplay(opts.Display)
}

func normalizeDisk(d *CreateDisk) error {
	if d == nil {
		return nil
	}
	if err := truenas.ValidDatasetName(d.Location); err != nil {
		return fmt.Errorf("%w: zvol location: %v", ErrBadCreate, err)
	}
	if d.Zvol == "" || strings.ContainsAny(d.Zvol, "/@") || strings.HasPrefix(d.Zvol, ".") {
		return fmt.Errorf("%w: zvol name %q is not a plain name", ErrBadCreate, d.Zvol)
	}
	if d.SizeGiB < 1 || d.SizeGiB > 65536 {
		return fmt.Errorf("%w: disk size %d GiB is not between 1 and 65536", ErrBadCreate, d.SizeGiB)
	}
	switch d.Bus {
	case "":
		d.Bus = "VIRTIO" // the wizard's default everywhere a bus exists
	case "VIRTIO", "AHCI":
	default:
		return fmt.Errorf("%w: disk bus %q is not VIRTIO or AHCI", ErrBadCreate, d.Bus)
	}
	return normalizeDiskTuning(d)
}

func normalizeISO(iso *CreateISO) error {
	if iso == nil {
		return nil
	}
	if err := truenas.ValidDatasetName(iso.Dataset); err != nil {
		return fmt.Errorf("%w: iso dataset: %v", ErrBadCreate, err)
	}
	if iso.Name == "" || strings.ContainsAny(iso.Name, "/") || strings.HasPrefix(iso.Name, ".") {
		return fmt.Errorf("%w: iso name %q is not a plain file name", ErrBadCreate, iso.Name)
	}
	if !strings.HasSuffix(strings.ToLower(iso.Name), ".iso") {
		return fmt.Errorf("%w: %q is not an .iso file", ErrBadCreate, iso.Name)
	}
	return nil
}

func normalizeDisplay(d *CreateDisplay) error {
	if d == nil {
		return nil
	}
	switch d.Type {
	case "":
		d.Type = "VNC"
	case "VNC", "SPICE":
	default:
		return fmt.Errorf("%w: display type %q is not VNC or SPICE", ErrBadCreate, d.Type)
	}
	if d.Password == "" {
		return fmt.Errorf("%w: a display password is required on TrueNAS 25.10", ErrBadCreate)
	}
	if d.Port != 0 && (d.Port < 5900 || d.Port > 65535) {
		return fmt.Errorf("%w: display port %d is not between 5900 and 65535", ErrBadCreate, d.Port)
	}
	if d.Resolution != "" && !slices.Contains(DisplayResolutions, d.Resolution) {
		return fmt.Errorf("%w: display resolution %q is not one the middleware offers", ErrBadCreate, d.Resolution)
	}
	switch {
	case d.Bind == "":
		// The middleware default of 127.0.0.1 would hide the console from the LAN.
		d.Bind = "0.0.0.0"
	case net.ParseIP(d.Bind) == nil:
		return fmt.Errorf("%w: display bind address %q is not an IP address", ErrBadCreate, d.Bind)
	}
	if d.WebPort < 0 || d.WebPort > 65535 {
		return fmt.Errorf("%w: web console port %d is not between 1 and 65535", ErrBadCreate, d.WebPort)
	}
	if d.WebPort != 0 && d.Web != nil && !*d.Web {
		return fmt.Errorf("%w: a web console port needs the web console turned on", ErrBadCreate)
	}
	return nil
}

// normalizeVMChoices validates the three enum fields the wizard and
// the edit dialog share, applying the wizard's defaults to empty
// values — the author's spec: host passthrough unless asked
// otherwise. bad carries the caller's sentinel: create wraps
// ErrBadCreate, update wraps ErrBadUpdate; both map to a 400 at
// the route either way.
func normalizeVMChoices(bad error, bootloader, cpuMode, clock *string) error {
	switch *bootloader {
	case "":
		*bootloader = "UEFI"
	case "UEFI", "UEFI_CSM":
	default:
		return fmt.Errorf("%w: bootloader %q is not UEFI or UEFI_CSM", bad, *bootloader)
	}
	switch *cpuMode {
	case "":
		*cpuMode = "HOST-PASSTHROUGH"
	case "CUSTOM", "HOST-MODEL", "HOST-PASSTHROUGH":
	default:
		return fmt.Errorf("%w: cpu mode %q is not CUSTOM, HOST-MODEL or HOST-PASSTHROUGH", bad, *cpuMode)
	}
	switch *clock {
	case "":
		*clock = "LOCAL"
	case "LOCAL", "UTC":
	default:
		return fmt.Errorf("%w: time %q is not LOCAL or UTC", bad, *clock)
	}
	return nil
}

// updateFields builds the vm.update body. An empty string on a nullable
// field becomes null, which is the middleware's "use the default" or
// "no constraint". The cpu model applies only in CUSTOM mode.
func updateFields(opts UpdateVMOpts) map[string]any {
	orNull := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	cpuModel := ""
	if opts.CPUMode == "CUSTOM" {
		cpuModel = opts.CPUModel
	}
	var minMemory any
	if opts.MinMemoryMiB > 0 {
		minMemory = opts.MinMemoryMiB
	}
	fields := map[string]any{
		"description":                   opts.Description,
		"memory":                        opts.MemoryMiB,
		"vcpus":                         opts.VCPUs,
		"bootloader":                    opts.Bootloader,
		"cpu_mode":                      opts.CPUMode,
		"cpu_model":                     orNull(cpuModel),
		"time":                          opts.Time,
		"autostart":                     opts.Autostart,
		"cpuset":                        orNull(opts.CPUSet),
		"nodeset":                       orNull(opts.NodeSet),
		"pin_vcpus":                     opts.PinVCPUs,
		"enable_cpu_topology_extension": opts.CPUTopology,
		"hide_from_msr":                 opts.HideFromMSR,
		"min_memory":                    minMemory,
		"trusted_platform_module":       opts.TPM,
		"machine_type":                  orNull(opts.MachineType),
		"arch_type":                     orNull(opts.ArchType),
		"hyperv_enlightenments":         opts.HyperV,
		"suspend_on_snapshot":           opts.SuspendOnSnapshot,
		"command_line_args":             opts.CommandLineArgs,
	}
	if opts.Cores > 0 {
		fields["cores"] = opts.Cores
	}
	if opts.Threads > 0 {
		fields["threads"] = opts.Threads
	}
	if opts.ShutdownTimeout > 0 {
		fields["shutdown_timeout"] = opts.ShutdownTimeout
	}
	return fields
}

// DisplayResolutions lists the display resolutions vm.device.create
// accepts on 25.10. The page's picker must offer the same set; a sync
// test in internal/web pins that.
var DisplayResolutions = []string{
	"1920x1200", "1920x1080", "1600x1200", "1600x900", "1400x1050",
	"1280x1024", "1280x720", "1024x768", "800x600", "640x480",
}

// The shapes below mirror the patterns in the middleware's schema, so
// a bad value fails next to its field and not in the middle of a job.
var (
	cpuSetPattern = regexp.MustCompile(`^[0-9,^-]+$`)
	tokenPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	uuidPattern   = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	macPattern    = regexp.MustCompile(`^([0-9A-Fa-f]{2}[:-]?){5}([0-9A-Fa-f]{2})$`)
)

// normalizeVMExtras checks the optional VM fields. A zero value means
// "use the middleware default" and always passes. It runs after
// normalizeVMChoices, so the bootloader is already defaulted. bad is
// the caller's sentinel, as for normalizeVMChoices.
func normalizeVMExtras(bad error, opts *CreateVMOpts) error {
	if opts.Cores < 0 || opts.Threads < 0 {
		return fmt.Errorf("%w: cores and threads cannot be negative", bad)
	}
	if opts.MinMemoryMiB != 0 && (opts.MinMemoryMiB < 20 || opts.MinMemoryMiB > opts.MemoryMiB) {
		return fmt.Errorf("%w: minimum memory %d MiB is not between 20 and the memory size of %d MiB", bad, opts.MinMemoryMiB, opts.MemoryMiB)
	}
	if opts.ShutdownTimeout != 0 && (opts.ShutdownTimeout < 5 || opts.ShutdownTimeout > 300) {
		return fmt.Errorf("%w: shutdown timeout %d s is not between 5 and 300", bad, opts.ShutdownTimeout)
	}
	shapes := []struct {
		label   string
		value   string
		pattern *regexp.Regexp
	}{
		{"cpuset", opts.CPUSet, cpuSetPattern},
		{"nodeset", opts.NodeSet, cpuSetPattern},
		{"uuid", opts.UUID, uuidPattern},
		{"machine type", opts.MachineType, tokenPattern},
		{"arch type", opts.ArchType, tokenPattern},
		{"OVMF file", opts.BootloaderOVMF, tokenPattern},
	}
	for _, shape := range shapes {
		if shape.value != "" && !shape.pattern.MatchString(shape.value) {
			return fmt.Errorf("%w: %s %q has a shape the middleware would refuse", bad, shape.label, shape.value)
		}
	}
	if opts.SecureBoot && opts.Bootloader != "UEFI" {
		return fmt.Errorf("%w: secure boot needs the UEFI bootloader", bad)
	}
	return nil
}

// normalizeDiskTuning checks the optional disk fields. 25.10 refuses
// a physical sector size without a logical one.
func normalizeDiskTuning(d *CreateDisk) error {
	switch d.IOType {
	case "", "THREADS", "NATIVE", "IO_URING":
	default:
		return fmt.Errorf("%w: disk I/O type %q is not THREADS, NATIVE or IO_URING", ErrBadCreate, d.IOType)
	}
	for _, size := range []int{d.LogicalSector, d.PhysicalSector} {
		if size != 0 && size != 512 && size != 4096 {
			return fmt.Errorf("%w: disk sector size %d is not 512 or 4096", ErrBadCreate, size)
		}
	}
	if d.PhysicalSector != 0 && d.LogicalSector == 0 {
		return fmt.Errorf("%w: a physical sector size needs a logical sector size", ErrBadCreate)
	}
	return nil
}

func normalizeNIC(n *CreateNIC) error {
	if n == nil {
		return nil
	}
	if n.Attach == "" {
		return fmt.Errorf("%w: a nic device needs a bridge to attach to", ErrBadCreate)
	}
	switch n.Type {
	case "":
		n.Type = "VIRTIO"
	case "VIRTIO", "E1000":
	default:
		return fmt.Errorf("%w: nic type %q is not VIRTIO or E1000", ErrBadCreate, n.Type)
	}
	if n.MAC != "" && !macPattern.MatchString(n.MAC) {
		return fmt.Errorf("%w: mac address %q is not six hex pairs", ErrBadCreate, n.MAC)
	}
	return nil
}

// validVMName checks the shape before the middleware adds its own
// rules (uniqueness among live VMs). Letters, digits, dash,
// underscore and dot — the set the TrueNAS UI's own field accepts.
func validVMName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: name is empty", ErrBadCreate)
	}
	if len(name) > 64 {
		return fmt.Errorf("%w: name is longer than 64 characters", ErrBadCreate)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.':
		default:
			return fmt.Errorf("%w: name %q may only use letters, digits, dash, underscore and dot", ErrBadCreate, name)
		}
	}
	return nil
}

// UpdateVMOpts is the edit dialog's settings save. Domain is the
// libvirt name for the job registry; ID is the middleware's VM id,
// resolved by the web layer from the poller's cache so a request
// can never name an id the dashboard has not shown.
type UpdateVMOpts struct {
	Domain      string `json:"domain"`
	ID          int    `json:"id"`
	Description string `json:"description"`
	MemoryMiB   int    `json:"memoryMiB"`
	VCPUs       int    `json:"vcpus"`
	Bootloader  string `json:"bootloader"`
	CPUMode     string `json:"cpuMode"`
	CPUModel    string `json:"cpuModel"`
	Time        string `json:"time"`
	Autostart   bool   `json:"autostart"`

	// The fields below match vm.update on 25.10. The edit dialog sends
	// the full form, so a zero value or an empty string is a real
	// choice: it clears the field (null) or turns the flag off. A zero
	// cores, threads or shutdown timeout is left out.
	Cores             int    `json:"cores"`
	Threads           int    `json:"threads"`
	CPUSet            string `json:"cpuset"`
	NodeSet           string `json:"nodeset"`
	PinVCPUs          bool   `json:"pinVcpus"`
	CPUTopology       bool   `json:"cpuTopology"`
	HideFromMSR       bool   `json:"hideFromMsr"`
	MinMemoryMiB      int    `json:"minMemoryMiB"`
	TPM               bool   `json:"tpm"`
	MachineType       string `json:"machineType"`
	ArchType          string `json:"archType"`
	HyperV            bool   `json:"hyperv"`
	ShutdownTimeout   int    `json:"shutdownTimeout"`
	SuspendOnSnapshot bool   `json:"suspendOnSnapshot"`
	CommandLineArgs   string `json:"commandLineArgs"`
}

// DeviceUpdateOpts changes one device's attributes. Device ids are
// guarded at submit: the id must be one the middleware currently
// lists under that VM.
type DeviceUpdateOpts struct {
	Domain     string         `json:"domain"`
	VMID       int            `json:"vmId"`
	Device     int            `json:"device"`
	Attributes map[string]any `json:"attributes"`
}

// DeviceDeleteOpts removes one device. Zvol and RawFile are the
// operator's explicit data-destroying choices; both default false.
type DeviceDeleteOpts struct {
	Domain  string `json:"domain"`
	VMID    int    `json:"vmId"`
	Device  int    `json:"device"`
	Zvol    bool   `json:"zvol"`
	RawFile bool   `json:"rawFile"`
	Force   bool   `json:"force"`
}

// SubmitVMUpdate saves the edit dialog's settings: one middleware
// call, one job, no steps — the state and detail line tell the
// story.
func (s *Store) SubmitVMUpdate(opts UpdateVMOpts) (*Job, error) {
	if s.cfg.Provisioner == nil {
		return nil, ErrMiddlewareOff
	}
	if opts.Domain == "" || opts.ID <= 0 {
		return nil, fmt.Errorf("%w: the request carries no VM to update", ErrBadUpdate)
	}
	if opts.MemoryMiB < 20 {
		return nil, fmt.Errorf("%w: memory %d MiB is under the middleware's floor of 20", ErrBadUpdate, opts.MemoryMiB)
	}
	if opts.VCPUs < 1 || opts.VCPUs > 64 {
		return nil, fmt.Errorf("%w: %d vCPUs is not between 1 and 64", ErrBadUpdate, opts.VCPUs)
	}
	if err := normalizeVMChoices(ErrBadUpdate, &opts.Bootloader, &opts.CPUMode, &opts.Time); err != nil {
		return nil, err
	}
	// The optional fields follow the same rules as at create.
	if err := normalizeVMExtras(ErrBadUpdate, &CreateVMOpts{
		MemoryMiB: opts.MemoryMiB, Bootloader: opts.Bootloader,
		Cores: opts.Cores, Threads: opts.Threads, CPUSet: opts.CPUSet, NodeSet: opts.NodeSet,
		MinMemoryMiB: opts.MinMemoryMiB, ShutdownTimeout: opts.ShutdownTimeout,
		MachineType: opts.MachineType, ArchType: opts.ArchType,
	}); err != nil {
		return nil, err
	}
	if opts.PinVCPUs && opts.CPUSet == "" {
		return nil, fmt.Errorf("%w: pin vCPUs needs a cpu set", ErrBadUpdate)
	}
	fields := updateFields(opts)
	job := &Job{
		ID:        s.cfg.NewID(),
		Domain:    opts.Domain,
		Action:    ActionUpdate,
		State:     StatePending,
		Requested: s.cfg.Now(),
	}
	return s.registerProvision(job, func(ctx context.Context) (string, error) {
		if err := s.cfg.Provisioner.VMUpdateFields(ctx, opts.ID, fields); err != nil {
			return "", err
		}
		return "settings saved", nil
	})
}

// SubmitDeviceUpdate changes one device's attributes. The device id
// is checked against a live middleware answer at submit — the same
// blast-radius rule the snapshot ids follow — so a fabricated id
// cannot reach another VM's device.
func (s *Store) SubmitDeviceUpdate(ctx context.Context, opts DeviceUpdateOpts) (*Job, error) {
	if s.cfg.Provisioner == nil {
		return nil, ErrMiddlewareOff
	}
	if opts.Device <= 0 {
		return nil, fmt.Errorf("%w: no device id in the request", ErrBadUpdate)
	}
	if len(opts.Attributes) == 0 {
		return nil, fmt.Errorf("%w: nothing to change", ErrBadUpdate)
	}
	dev, err := s.findDevice(ctx, opts.VMID, opts.Device)
	if err != nil {
		return nil, err
	}
	if err := checkDeviceAttributes(dev.Dtype, opts.Attributes); err != nil {
		return nil, err
	}
	job := &Job{
		ID:        s.cfg.NewID(),
		Domain:    opts.Domain,
		Action:    ActionDeviceUpdate,
		State:     StatePending,
		Requested: s.cfg.Now(),
	}
	return s.registerProvision(job, func(ctx context.Context) (string, error) {
		fields := map[string]any{"attributes": opts.Attributes}
		if err := s.cfg.Provisioner.VMUpdateDevice(ctx, opts.Device, fields); err != nil {
			return "", err
		}
		return "device updated", nil
	})
}

// SubmitDeviceDelete removes one device. The same live id guard as
// the update; zvol and raw_file ride the request untouched, as the
// operator's explicit choices.
func (s *Store) SubmitDeviceDelete(ctx context.Context, opts DeviceDeleteOpts) (*Job, error) {
	if s.cfg.Provisioner == nil {
		return nil, ErrMiddlewareOff
	}
	if opts.Device <= 0 {
		return nil, fmt.Errorf("%w: no device id in the request", ErrBadUpdate)
	}
	if err := s.validateDevice(ctx, opts.VMID, opts.Device); err != nil {
		return nil, err
	}
	job := &Job{
		ID:        s.cfg.NewID(),
		Domain:    opts.Domain,
		Action:    ActionDeviceDelete,
		State:     StatePending,
		Requested: s.cfg.Now(),
	}
	return s.registerProvision(job, func(ctx context.Context) (string, error) {
		if err := s.cfg.Provisioner.VMDeleteDevice(ctx, opts.Device, opts.Zvol, opts.RawFile, opts.Force); err != nil {
			return "", err
		}
		if opts.Zvol {
			return "device removed and its zvol destroyed", nil
		}
		return "device removed", nil
	})
}

// VMDeleteOpts deletes one VM. Confirm is the domain name that the user
// typed. Zvols true also destroys the VM's disk zvols and their
// snapshots.
type VMDeleteOpts struct {
	Domain  string `json:"domain"`
	VMID    int    `json:"vmId"`
	Confirm string `json:"confirm"`
	Zvols   bool   `json:"zvols"`
}

// SubmitVMDelete deletes one VM through vm.delete. The VM must be
// stopped, and the typed name must match the domain name. The page
// checks the name too, but the server does not trust the page. With
// Zvols true, the job also names the snapshot tasks that still point
// at the destroyed zvols, so the user can delete them.
func (s *Store) SubmitVMDelete(ctx context.Context, opts VMDeleteOpts) (*Job, error) {
	if s.cfg.Provisioner == nil {
		return nil, ErrMiddlewareOff
	}
	vm := s.lookupVM(s.cfg.Snapshot(), opts.Domain)
	if vm == nil || opts.VMID <= 0 {
		return nil, ErrUnknownDomain
	}
	if opts.Confirm != opts.Domain {
		return nil, fmt.Errorf("%w: type the VM name %q to confirm the delete", ErrBadUpdate, opts.Domain)
	}
	if vm.State != "stopped" {
		return nil, fmt.Errorf("%w: %s is %s; stop it before you delete it", ErrInvalidState, opts.Domain, vm.State)
	}
	// The middleware rows, not the domain XML: TrueNAS writes the XML
	// at start, so a VM that never started can have an old XML.
	devices, err := s.cfg.Provisioner.VMDevices(ctx, opts.VMID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGuardUnavailable, err)
	}
	var zvols []string
	for _, d := range devices {
		path, _ := d.Attributes["path"].(string)
		if z, ok := strings.CutPrefix(path, "/dev/zvol/"); ok && d.Dtype == "DISK" {
			zvols = append(zvols, z)
		}
	}
	job := &Job{
		ID:        s.cfg.NewID(),
		Domain:    opts.Domain,
		Action:    ActionVMDelete,
		State:     StatePending,
		Requested: s.cfg.Now(),
	}
	return s.registerProvision(job, func(ctx context.Context) (string, error) {
		if err := s.cfg.Provisioner.VMDelete(ctx, opts.VMID, opts.Zvols); err != nil {
			return "", err
		}
		if !opts.Zvols {
			if len(zvols) == 0 {
				return "VM deleted", nil
			}
			return "VM deleted; its disks are kept: " + strings.Join(zvols, ", "), nil
		}
		detail := "VM deleted with its disks"
		if len(zvols) > 0 {
			detail += ": " + strings.Join(zvols, ", ")
		}
		if left := s.tasksOn(ctx, zvols); left != "" {
			detail += ". These snapshot tasks still point at a deleted zvol; delete them under tasks: " + left
		}
		return detail, nil
	})
}

// tasksOn names the snapshot tasks whose dataset is one of the given
// zvols. A failed task list gives an empty answer: the delete itself
// is done, and the note is a courtesy.
func (s *Store) tasksOn(ctx context.Context, zvols []string) string {
	if s.cfg.Tasks == nil || len(zvols) == 0 {
		return ""
	}
	tasks, err := s.cfg.Tasks.SnapshotTasks(ctx)
	if err != nil {
		return ""
	}
	var names []string
	for _, t := range tasks {
		for _, z := range zvols {
			if t.Dataset == z {
				names = append(names, fmt.Sprintf("%d (%s)", t.ID, z))
				break
			}
		}
	}
	return strings.Join(names, ", ")
}

// DeviceAddOpts adds one device to an existing VM. Exactly one of the
// four device fields is set. The shapes and the checks are the create
// wizard's, so a device added later matches one made at create.
type DeviceAddOpts struct {
	Domain  string         `json:"domain"`
	VMID    int            `json:"vmId"`
	ISO     *CreateISO     `json:"iso"`
	Disk    *CreateDisk    `json:"disk"`
	NIC     *CreateNIC     `json:"nic"`
	Display *CreateDisplay `json:"display"`
}

// SubmitDeviceAdd attaches one new device. The boot order is the
// highest order the VM has plus one, so the new device boots after the
// existing ones. A VM without devices gets the create wizard's order
// for that type.
func (s *Store) SubmitDeviceAdd(ctx context.Context, opts DeviceAddOpts) (*Job, error) {
	if s.cfg.Provisioner == nil {
		return nil, ErrMiddlewareOff
	}
	if opts.Domain == "" || opts.VMID <= 0 {
		return nil, fmt.Errorf("%w: the request carries no VM", ErrBadUpdate)
	}
	set := 0
	for _, on := range []bool{opts.ISO != nil, opts.Disk != nil, opts.NIC != nil, opts.Display != nil} {
		if on {
			set++
		}
	}
	if set != 1 {
		return nil, fmt.Errorf("%w: give exactly one device to add, got %d", ErrBadUpdate, set)
	}
	if err := normalizeISO(opts.ISO); err != nil {
		return nil, err
	}
	if err := normalizeDisk(opts.Disk); err != nil {
		return nil, err
	}
	if err := normalizeNIC(opts.NIC); err != nil {
		return nil, err
	}
	if err := normalizeDisplay(opts.Display); err != nil {
		return nil, err
	}
	job := &Job{
		ID:        s.cfg.NewID(),
		Domain:    opts.Domain,
		Action:    ActionDeviceAdd,
		State:     StatePending,
		Requested: s.cfg.Now(),
	}
	return s.registerProvision(job, func(ctx context.Context) (string, error) {
		p := s.cfg.Provisioner
		devices, err := p.VMDevices(ctx, opts.VMID)
		if err != nil {
			return "", fmt.Errorf("read the device list: %w", err)
		}
		order := func(fallback int) int {
			highest := 0
			for _, d := range devices {
				highest = max(highest, d.Order)
			}
			if highest == 0 {
				return fallback
			}
			return highest + 1
		}
		switch {
		case opts.ISO != nil:
			path := "/mnt/" + opts.ISO.Dataset + "/" + opts.ISO.Name
			if err := p.VMAttachCdrom(ctx, opts.VMID, order(100), path); err != nil {
				return "", err
			}
			return "added cd-rom " + opts.ISO.Name, nil
		case opts.Disk != nil:
			zvol := opts.Disk.Location + "/" + opts.Disk.Zvol
			err := p.VMAttachDisk(ctx, opts.VMID, order(200), truenas.DiskDevice{
				Zvol:           zvol,
				SizeMiB:        uint64(opts.Disk.SizeGiB) * 1024,
				Bus:            opts.Disk.Bus,
				IOType:         opts.Disk.IOType,
				LogicalSector:  opts.Disk.LogicalSector,
				PhysicalSector: opts.Disk.PhysicalSector,
			})
			if err != nil {
				// The middleware can make the zvol and then fail the
				// attach, so name it for a manual check.
				return "", fmt.Errorf("%w — check whether zvol %s exists without a VM", err, zvol)
			}
			return "added disk " + zvol, nil
		case opts.NIC != nil:
			err := p.VMAttachNic(ctx, opts.VMID, order(300), truenas.NicDevice{
				Attach:              opts.NIC.Attach,
				Type:                opts.NIC.Type,
				MAC:                 opts.NIC.MAC,
				TrustGuestRxFilters: opts.NIC.TrustGuestRxFilters,
			})
			if err != nil {
				return "", err
			}
			return "added nic on " + opts.NIC.Attach, nil
		default:
			err := p.VMAttachDisplay(ctx, opts.VMID, order(400), truenas.DisplayDevice{
				Type:       opts.Display.Type,
				Password:   opts.Display.Password,
				Port:       opts.Display.Port,
				Bind:       opts.Display.Bind,
				Resolution: opts.Display.Resolution,
				WebPort:    opts.Display.WebPort,
				Wait:       opts.Display.Wait,
				NoWeb:      opts.Display.Web != nil && !*opts.Display.Web,
			})
			if err != nil {
				return "", err
			}
			return "added " + strings.ToLower(opts.Display.Type) + " console", nil
		}
	})
}

// validateDevice is the live id guard: the device must be one the
// middleware currently lists under that VM. An unreachable
// middleware is "try again" (ErrGuardUnavailable), a missing
// device is a hard no.
func (s *Store) validateDevice(ctx context.Context, vmID, deviceID int) error {
	_, err := s.findDevice(ctx, vmID, deviceID)
	return err
}

// findDevice is validateDevice that also returns the device row.
func (s *Store) findDevice(ctx context.Context, vmID, deviceID int) (truenas.VMDevice, error) {
	devices, err := s.cfg.Provisioner.VMDevices(ctx, vmID)
	if err != nil {
		return truenas.VMDevice{}, fmt.Errorf("%w: %v", ErrGuardUnavailable, err)
	}
	for _, d := range devices {
		if d.ID == deviceID {
			return d, nil
		}
	}
	return truenas.VMDevice{}, fmt.Errorf("%w: %d under vm id %d", ErrUnknownDevice, deviceID, vmID)
}

// deviceUpdateKeys lists the attributes the edit dialog may change, per
// device type. Anything else is refused: the route must not become a
// way to point a disk at another VM's zvol, or to change a device type.
var deviceUpdateKeys = map[string]map[string]bool{
	"CDROM":   {"path": true},
	"NIC":     {"nic_attach": true},
	"DISPLAY": {"password": true, "port": true, "web": true, "bind": true},
}

func checkDeviceAttributes(dtype string, attrs map[string]any) error {
	allowed, ok := deviceUpdateKeys[dtype]
	if !ok {
		return fmt.Errorf("%w: a %s device cannot be changed here", ErrBadUpdate, dtype)
	}
	for key := range attrs {
		if !allowed[key] {
			return fmt.Errorf("%w: %s on a %s device cannot be changed here", ErrBadUpdate, key, dtype)
		}
	}
	if bind, ok := attrs["bind"]; ok && dtype == "DISPLAY" {
		s, _ := bind.(string)
		if net.ParseIP(s) == nil {
			return fmt.Errorf("%w: listen address %q is not an IP address", ErrBadUpdate, s)
		}
	}
	if dtype == "CDROM" {
		path, _ := attrs["path"].(string)
		if !strings.HasPrefix(path, "/mnt/") || strings.Contains(path, "/../") || strings.HasSuffix(path, "/..") {
			return fmt.Errorf("%w: cd-rom path %q is not a file under /mnt", ErrBadUpdate, path)
		}
	}
	return nil
}
