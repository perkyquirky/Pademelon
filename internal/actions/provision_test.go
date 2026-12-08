package actions

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"pademelon/internal/truenas"
)

// fakeProvisioner records every call in order and can refuse one
// device, so the rollback path runs without a NAS.
type fakeProvisioner struct {
	mu           sync.Mutex
	creates      []truenas.VMCreateParams
	cloneIDs     []int
	cloneNames   []string
	deletes      []int
	deleteZvols  []bool
	autostarts   []bool
	calls        []string
	failDevice   string
	failCreate   bool
	updateFields []map[string]any
	updateIDs    []int
	devUpdates   []map[int]map[string]any
	devDeletes   [][4]any
	devicesByID  map[int][]truenas.VMDevice
}

func (f *fakeProvisioner) VMCreate(ctx context.Context, p truenas.VMCreateParams) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, p)
	f.calls = append(f.calls, "create")
	if f.failCreate {
		return 0, errors.New("vm.create refused")
	}
	return 42, nil
}

func (f *fakeProvisioner) VMClone(ctx context.Context, id int, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cloneIDs = append(f.cloneIDs, id)
	f.cloneNames = append(f.cloneNames, name)
	f.calls = append(f.calls, "clone")
	return nil
}

func (f *fakeProvisioner) VMDelete(ctx context.Context, id int, zvols bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deletes = append(f.deletes, id)
	f.deleteZvols = append(f.deleteZvols, zvols)
	f.calls = append(f.calls, "delete")
	return nil
}

func (f *fakeProvisioner) VMSetAutostart(ctx context.Context, id int, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.autostarts = append(f.autostarts, on)
	f.calls = append(f.calls, "autostart")
	return nil
}

func (f *fakeProvisioner) attach(dtype string) func() error {
	return func() error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, dtype)
		if f.failDevice == dtype {
			return errors.New("middleware refused the device")
		}
		return nil
	}
}

func (f *fakeProvisioner) VMAttachDisk(ctx context.Context, vmID, order int, d truenas.DiskDevice) error {
	return f.attach("disk")()
}

func (f *fakeProvisioner) VMAttachCdrom(ctx context.Context, vmID, order int, path string) error {
	return f.attach("iso")()
}

func (f *fakeProvisioner) VMAttachNic(ctx context.Context, vmID, order int, d truenas.NicDevice) error {
	return f.attach("nic")()
}

func (f *fakeProvisioner) VMAttachDisplay(ctx context.Context, vmID, order int, d truenas.DisplayDevice) error {
	return f.attach("display")()
}

func newProvisionStore(p VMProvisioner) *Store {
	nudge := make(chan struct{}, 8)
	return New(Config{
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot:    snapWith(),
		Conn:        &fakeConn{doms: &fakeDomains{}},
		Nudge:       nudge,
		Timeout:     time.Second,
		Provisioner: p,
	})
}

// waitForState polls until the job lands in the wanted state —
// including failed, which waitForJob treats as a fatality.
func waitForState(t *testing.T, s *Store, id, want string) Job {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range s.List() {
			if j.ID == id && j.State == want {
				return j
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("job %s never reached %s", id, want)
	return Job{}
}

func fullCreateOpts() CreateVMOpts {
	return CreateVMOpts{
		Name: "new_vm", MemoryMiB: 2048, VCPUs: 2, Autostart: true,
		Disk:    &CreateDisk{Location: "nvme/vms", Zvol: "new_vm-disk1", SizeGiB: 20},
		ISO:     &CreateISO{Dataset: "tank/isos", Name: "install.iso"},
		NIC:     &CreateNIC{Attach: "br0"},
		Display: &CreateDisplay{Password: "pw", Port: 5900},
	}
}

func TestCreateVMDefaultsAndSequence(t *testing.T) {
	fp := &fakeProvisioner{}
	s := newProvisionStore(fp)

	job, err := s.SubmitCreateVM(fullCreateOpts())
	if err != nil {
		t.Fatalf("SubmitCreateVM: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)

	// The defaults land on the middleware call, not just in the job.
	if len(fp.creates) != 1 {
		t.Fatalf("captured %d creates, want 1", len(fp.creates))
	}
	p := fp.creates[0]
	if p.Bootloader != "UEFI" || p.CPUMode != "HOST-PASSTHROUGH" || p.Time != "LOCAL" {
		t.Errorf("defaults = bootloader %q cpu %q time %q, want UEFI / HOST-PASSTHROUGH / LOCAL", p.Bootloader, p.CPUMode, p.Time)
	}

	// The sequence: create, then devices (iso boots before disk),
	// autostart only after everything attached.
	want := []string{"create", "iso", "disk", "nic", "display", "autostart"}
	if strings.Join(fp.calls, " ") != strings.Join(want, " ") {
		t.Errorf("calls = %v, want %v", fp.calls, want)
	}
	if !strings.Contains(done.Detail, "new_vm created") {
		t.Errorf("detail %q should name the new VM", done.Detail)
	}
	for _, st := range done.Steps {
		if st.State != StepDone {
			t.Errorf("step %q ended %q, want done", st.Name, st.State)
		}
	}
}

func TestCreateVMRollbackKeepsZvols(t *testing.T) {
	fp := &fakeProvisioner{failDevice: "nic"}
	s := newProvisionStore(fp)

	job, err := s.SubmitCreateVM(fullCreateOpts())
	if err != nil {
		t.Fatalf("SubmitCreateVM: %v", err)
	}
	done := waitForState(t, s, job.ID, StateFailed)

	if len(fp.deletes) != 1 || fp.deletes[0] != 42 {
		t.Errorf("rollback deletes = %v, want [42]", fp.deletes)
	}
	if len(fp.deleteZvols) != 1 || fp.deleteZvols[0] {
		t.Error("rollback must keep the zvols (delete zvols=false)")
	}
	if !strings.Contains(done.Detail, "nvme/vms/new_vm-disk1") {
		t.Errorf("detail %q should name the kept zvol", done.Detail)
	}
	// The pills agree: nic failed, display and autostart skipped.
	states := map[string]string{}
	for _, st := range done.Steps {
		states[st.Name] = st.State
	}
	if states["nic"] != StepFailed || states["display"] != StepSkipped || states["autostart"] != StepSkipped {
		t.Errorf("step states = %v, want nic failed, display and autostart skipped", states)
	}
}

func TestCreateVMSkipsUnrequestedDevices(t *testing.T) {
	fp := &fakeProvisioner{}
	s := newProvisionStore(fp)

	opts := CreateVMOpts{Name: "tiny", MemoryMiB: 512, VCPUs: 1, Display: &CreateDisplay{Password: "pw"}}
	job, err := s.SubmitCreateVM(opts)
	if err != nil {
		t.Fatalf("SubmitCreateVM: %v", err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if strings.Join(fp.calls, " ") != "create display" {
		t.Errorf("calls = %v, want only create and display", fp.calls)
	}
	// A nic that was never asked for does not default into existence.
	if len(fp.calls) == 2 && opts.NIC != nil {
		t.Error("unrequested nic attached")
	}
}

func TestSubmitCreateVMValidation(t *testing.T) {
	cases := []struct {
		name string
		opts CreateVMOpts
	}{
		{name: "empty name", opts: CreateVMOpts{Name: "", MemoryMiB: 512, VCPUs: 1, Display: &CreateDisplay{Password: "pw"}}},
		{name: "name with a space", opts: CreateVMOpts{Name: "has space", MemoryMiB: 512, VCPUs: 1, Display: &CreateDisplay{Password: "pw"}}},
		{name: "memory under the floor", opts: CreateVMOpts{Name: "x", MemoryMiB: 10, VCPUs: 1, Display: &CreateDisplay{Password: "pw"}}},
		{name: "bad bootloader", opts: CreateVMOpts{Name: "x", MemoryMiB: 512, VCPUs: 1, Bootloader: "GRUB", Display: &CreateDisplay{Password: "pw"}}},
		{name: "display without a password", opts: CreateVMOpts{Name: "x", MemoryMiB: 512, VCPUs: 1, Display: &CreateDisplay{}}},
		{name: "display port out of range", opts: CreateVMOpts{Name: "x", MemoryMiB: 512, VCPUs: 1, Display: &CreateDisplay{Password: "pw", Port: 80}}},
		{name: "iso is not an iso", opts: CreateVMOpts{Name: "x", MemoryMiB: 512, VCPUs: 1, ISO: &CreateISO{Dataset: "tank/isos", Name: "image.img"}, Display: &CreateDisplay{Password: "pw"}}},
		{name: "disk zvol with a slash", opts: CreateVMOpts{Name: "x", MemoryMiB: 512, VCPUs: 1, Disk: &CreateDisk{Location: "nvme/vms", Zvol: "a/b", SizeGiB: 8}, Display: &CreateDisplay{Password: "pw"}}},
		{name: "nic without a bridge", opts: CreateVMOpts{Name: "x", MemoryMiB: 512, VCPUs: 1, NIC: &CreateNIC{}, Display: &CreateDisplay{Password: "pw"}}},
		{name: "clone request on the wrong submit", opts: CreateVMOpts{Name: "x", MemoryMiB: 512, VCPUs: 1, CloneOf: 7, Display: &CreateDisplay{Password: "pw"}}},
	}
	for _, tc := range cases {
		s := newProvisionStore(&fakeProvisioner{})
		if _, err := s.SubmitCreateVM(tc.opts); !errors.Is(err, ErrBadCreate) {
			t.Errorf("%s: err = %v, want ErrBadCreate", tc.name, err)
		}
	}
}

func TestSubmitCreateAndCloneRefusedWithoutProvisioner(t *testing.T) {
	s := newProvisionStore(nil)
	if _, err := s.SubmitCreateVM(fullCreateOpts()); !errors.Is(err, ErrMiddlewareOff) {
		t.Errorf("create without a provisioner = %v, want ErrMiddlewareOff", err)
	}
	if _, err := s.SubmitCloneVM(7, "copy"); !errors.Is(err, ErrMiddlewareOff) {
		t.Errorf("clone without a provisioner = %v, want ErrMiddlewareOff", err)
	}
}

func TestCloneVM(t *testing.T) {
	fp := &fakeProvisioner{}
	s := newProvisionStore(fp)

	job, err := s.SubmitCloneVM(7, "copy_of_7")
	if err != nil {
		t.Fatalf("SubmitCloneVM: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	if len(fp.cloneIDs) != 1 || fp.cloneIDs[0] != 7 || fp.cloneNames[0] != "copy_of_7" {
		t.Errorf("clone calls = %v %v, want id 7 name copy_of_7", fp.cloneIDs, fp.cloneNames)
	}
	if !strings.Contains(done.Detail, "copy_of_7") {
		t.Errorf("detail %q should name the clone", done.Detail)
	}
	if done.Action != ActionClone {
		t.Errorf("action = %q, want clone", done.Action)
	}
}

func TestCreateVMRefusedAtCreate(t *testing.T) {
	// The very first call failing means there is nothing to roll back.
	fp := &fakeProvisioner{failCreate: true}
	s := newProvisionStore(fp)

	job, err := s.SubmitCreateVM(fullCreateOpts())
	if err != nil {
		t.Fatalf("SubmitCreateVM: %v", err)
	}
	done := waitForState(t, s, job.ID, StateFailed)
	if len(fp.deletes) != 0 {
		t.Errorf("a failed vm.create still rolled back %v", fp.deletes)
	}
	if !strings.Contains(done.Detail, "vm.create refused") {
		t.Errorf("detail %q should carry the middleware refusal", done.Detail)
	}
}

func (f *fakeProvisioner) VMUpdateFields(ctx context.Context, id int, fields map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "update")
	f.updateFields = append(f.updateFields, fields)
	f.updateIDs = append(f.updateIDs, id)
	return nil
}

func (f *fakeProvisioner) VMUpdateDevice(ctx context.Context, id int, fields map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "device-update")
	f.devUpdates = append(f.devUpdates, map[int]map[string]any{id: fields})
	return nil
}

func (f *fakeProvisioner) VMDeleteDevice(ctx context.Context, id int, zvol, rawFile, force bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "device-delete")
	f.devDeletes = append(f.devDeletes, [4]any{id, zvol, rawFile, force})
	return nil
}

func (f *fakeProvisioner) VMDevices(ctx context.Context, id int) ([]truenas.VMDevice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]truenas.VMDevice, 0, len(f.devicesByID))
	for _, d := range f.devicesByID[id] {
		out = append(out, d)
	}
	return out, nil
}

func TestVMUpdateAppliesFields(t *testing.T) {
	fp := &fakeProvisioner{}
	s := newProvisionStore(fp)

	job, err := s.SubmitVMUpdate(UpdateVMOpts{
		Domain: "7_alpine_test", ID: 7, Description: "changed", MemoryMiB: 1024,
		VCPUs: 2, Autostart: true,
	})
	if err != nil {
		t.Fatalf("SubmitVMUpdate: %v", err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if len(fp.updateFields) != 1 {
		t.Fatalf("captured %d updates, want 1", len(fp.updateFields))
	}
	fields := fp.updateFields[0]
	if fields["memory"] != 1024 || fields["autostart"] != true || fields["cpu_mode"] != "HOST-PASSTHROUGH" {
		t.Errorf("update fields = %v, want the form's values with the cpu default", fields)
	}
}

// TestVMUpdateFieldsMatchSchema pins the vm.update body to the 25.10
// schema: empty nullable fields go as null, the cpu model applies only
// in CUSTOM mode, and a zero cores, threads or timeout is left out.
func TestVMUpdateFieldsMatchSchema(t *testing.T) {
	cleared := updateFields(UpdateVMOpts{CPUMode: "HOST-MODEL", CPUModel: "Haswell"})
	for _, key := range []string{"cpu_model", "cpuset", "nodeset", "min_memory", "machine_type", "arch_type"} {
		v, ok := cleared[key]
		if !ok || v != nil {
			t.Errorf("%s = %v (present %v), want null", key, v, ok)
		}
	}
	for _, key := range []string{"cores", "threads", "shutdown_timeout"} {
		if _, ok := cleared[key]; ok {
			t.Errorf("%s is present with a zero value, want it left out", key)
		}
	}

	set := updateFields(UpdateVMOpts{
		CPUMode: "CUSTOM", CPUModel: "Haswell", Cores: 2, Threads: 2, CPUSet: "0-3",
		PinVCPUs: true, MinMemoryMiB: 512, TPM: true, ShutdownTimeout: 120, HyperV: true,
	})
	want := map[string]any{
		"cpu_model": "Haswell", "cores": 2, "threads": 2, "cpuset": "0-3", "pin_vcpus": true,
		"min_memory": 512, "trusted_platform_module": true, "shutdown_timeout": 120,
		"hyperv_enlightenments": true,
	}
	for k, v := range want {
		if set[k] != v {
			t.Errorf("%s = %v, want %v", k, set[k], v)
		}
	}

	// Every key must be one vm.update accepts on 25.10. Name and uuid
	// are left out on purpose: the domain name carries the name.
	accepted := map[string]bool{}
	for _, k := range []string{"command_line_args", "cpu_mode", "cpu_model", "name", "description",
		"vcpus", "cores", "threads", "cpuset", "nodeset", "enable_cpu_topology_extension", "pin_vcpus",
		"suspend_on_snapshot", "trusted_platform_module", "memory", "min_memory", "hyperv_enlightenments",
		"bootloader", "autostart", "hide_from_msr", "ensure_display_device", "time", "shutdown_timeout",
		"arch_type", "machine_type", "uuid"} {
		accepted[k] = true
	}
	for k := range set {
		if !accepted[k] {
			t.Errorf("vm.update does not accept %q on 25.10", k)
		}
	}
}

func TestSubmitVMUpdateValidation(t *testing.T) {
	s := newProvisionStore(&fakeProvisioner{})
	cases := []struct {
		name string
		opts UpdateVMOpts
	}{
		{name: "no id", opts: UpdateVMOpts{Domain: "7_x"}},
		{name: "memory under the floor", opts: UpdateVMOpts{Domain: "7_x", ID: 7, MemoryMiB: 5, VCPUs: 1}},
		{name: "bad bootloader", opts: UpdateVMOpts{Domain: "7_x", ID: 7, MemoryMiB: 512, VCPUs: 1, Bootloader: "GRUB"}},
		{name: "min memory over memory", opts: UpdateVMOpts{Domain: "7_x", ID: 7, MemoryMiB: 512, VCPUs: 1, MinMemoryMiB: 1024}},
		{name: "shutdown timeout too long", opts: UpdateVMOpts{Domain: "7_x", ID: 7, MemoryMiB: 512, VCPUs: 1, ShutdownTimeout: 900}},
		{name: "pin without a cpu set", opts: UpdateVMOpts{Domain: "7_x", ID: 7, MemoryMiB: 512, VCPUs: 1, PinVCPUs: true}},
	}
	for _, tc := range cases {
		if _, err := s.SubmitVMUpdate(tc.opts); !errors.Is(err, ErrBadUpdate) {
			t.Errorf("%s: err = %v, want ErrBadUpdate", tc.name, err)
		}
	}
}

func TestDeviceRoutesGuardAndRun(t *testing.T) {
	fp := &fakeProvisioner{devicesByID: map[int][]truenas.VMDevice{
		7: {{ID: 3, Dtype: "CDROM", Attributes: map[string]any{"path": "/mnt/a.iso"}}},
	}}
	s := newProvisionStore(fp)
	ctx := context.Background()

	// A fabricated device id is refused before any job exists.
	if _, err := s.SubmitDeviceUpdate(ctx, DeviceUpdateOpts{Domain: "7_x", VMID: 7, Device: 999,
		Attributes: map[string]any{"path": "/mnt/b.iso"}}); !errors.Is(err, ErrUnknownDevice) {
		t.Errorf("update for a stranger device = %v, want ErrUnknownDevice", err)
	}

	job, err := s.SubmitDeviceUpdate(ctx, DeviceUpdateOpts{Domain: "7_x", VMID: 7, Device: 3,
		Attributes: map[string]any{"path": "/mnt/b.iso"}})
	if err != nil {
		t.Fatalf("SubmitDeviceUpdate: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	if done.Action != ActionDeviceUpdate {
		t.Errorf("action = %q, want device-update", done.Action)
	}
	if len(fp.devUpdates) != 1 || fp.devUpdates[0][3]["attributes"].(map[string]any)["path"] != "/mnt/b.iso" {
		t.Errorf("device updates = %v, want the new iso path under device 3", fp.devUpdates)
	}

	job2, err := s.SubmitDeviceDelete(ctx, DeviceDeleteOpts{Domain: "7_x", VMID: 7, Device: 3, Zvol: true})
	if err != nil {
		t.Fatalf("SubmitDeviceDelete: %v", err)
	}
	waitForJob(t, s, job2.ID, StateOK)
	if len(fp.devDeletes) != 1 {
		t.Fatalf("device deletes = %v, want one", fp.devDeletes)
	}
	id, zvol, _, _ := fp.devDeletes[0][0].(int), fp.devDeletes[0][1].(bool), fp.devDeletes[0][2].(bool), fp.devDeletes[0][3].(bool)
	if id != 3 || !zvol {
		t.Errorf("delete = id %d zvol %v, want id 3 zvol true", id, zvol)
	}
}
