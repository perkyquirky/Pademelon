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
	attachOrders []int // the order of each attach call
	attachDisks  []truenas.DiskDevice
	attachPaths  []string // cd-rom paths
	converts     []string // disk image imports, "dataset/name -> zvol"
}

func (f *fakeProvisioner) noteOrder(order int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attachOrders = append(f.attachOrders, order)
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

func (f *fakeProvisioner) VMClone(ctx context.Context, id int, name string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cloneIDs = append(f.cloneIDs, id)
	f.cloneNames = append(f.cloneNames, name)
	f.calls = append(f.calls, "clone")
	return 43, nil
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
	f.noteOrder(order)
	f.mu.Lock()
	f.attachDisks = append(f.attachDisks, d)
	f.mu.Unlock()
	return f.attach("disk")()
}

func (f *fakeProvisioner) ConvertImage(ctx context.Context, dataset, name, zvol string) error {
	f.mu.Lock()
	f.converts = append(f.converts, dataset+"/"+name+" -> "+zvol)
	f.mu.Unlock()
	return f.attach("import")()
}

func (f *fakeProvisioner) VMAttachCdrom(ctx context.Context, vmID, order int, path string) error {
	f.noteOrder(order)
	f.mu.Lock()
	f.attachPaths = append(f.attachPaths, path)
	f.mu.Unlock()
	return f.attach("iso")()
}

func (f *fakeProvisioner) VMAttachNic(ctx context.Context, vmID, order int, d truenas.NicDevice) error {
	f.noteOrder(order)
	return f.attach("nic")()
}

func (f *fakeProvisioner) VMAttachDisplay(ctx context.Context, vmID, order int, d truenas.DisplayDevice) error {
	f.noteOrder(order)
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

// waitForState polls until the job is in the wanted state. That
// includes failed, which waitForJob treats as a fatal error.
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

	// The defaults must reach the middleware call, not only the job.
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

// TestCreateVMFromDiskImage checks a disk from a disk image: the job
// makes the zvol, then writes the image into it, as its own step.
func TestCreateVMFromDiskImage(t *testing.T) {
	fp := &fakeProvisioner{}
	s := newProvisionStore(fp)
	opts := fullCreateOpts()
	opts.Disk.Image = &CreateImage{Dataset: "tank/isos", Name: "haos.qcow2"}

	job, err := s.SubmitCreateVM(opts)
	if err != nil {
		t.Fatalf("SubmitCreateVM: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	want := []string{"create", "iso", "disk", "import", "nic", "display", "autostart"}
	if strings.Join(fp.calls, " ") != strings.Join(want, " ") {
		t.Errorf("calls = %v, want %v", fp.calls, want)
	}
	if len(fp.converts) != 1 || fp.converts[0] != "tank/isos/haos.qcow2 -> nvme/vms/new_vm-disk1" {
		t.Errorf("converts = %v", fp.converts)
	}
	var names []string
	for _, st := range done.Steps {
		names = append(names, st.Name)
	}
	if strings.Join(names, " ") != "create iso disk import nic display autostart" {
		t.Errorf("steps = %v", names)
	}
}

// TestCreateVMImportFailRollsBack checks that a failed import deletes
// the half-built VM, keeps the zvol and names it.
func TestCreateVMImportFailRollsBack(t *testing.T) {
	fp := &fakeProvisioner{failDevice: "import"}
	s := newProvisionStore(fp)
	opts := fullCreateOpts()
	opts.Disk.Image = &CreateImage{Dataset: "tank/isos", Name: "haos.qcow2"}

	job, err := s.SubmitCreateVM(opts)
	if err != nil {
		t.Fatalf("SubmitCreateVM: %v", err)
	}
	done := waitForState(t, s, job.ID, StateFailed)
	if len(fp.deletes) != 1 || fp.deleteZvols[0] {
		t.Errorf("rollback deletes = %v zvols %v, want one delete that keeps the zvols", fp.deletes, fp.deleteZvols)
	}
	if !strings.Contains(done.Detail, "nvme/vms/new_vm-disk1") {
		t.Errorf("detail %q should name the kept zvol", done.Detail)
	}
	states := map[string]string{}
	for _, st := range done.Steps {
		states[st.Name] = st.State
	}
	if states["disk"] != StepDone || states["import"] != StepFailed || states["nic"] != StepSkipped {
		t.Errorf("step states = %v", states)
	}
}

// TestCreateVMRefusesBadDiskImage checks the image name and location
// before the job starts.
func TestCreateVMRefusesBadDiskImage(t *testing.T) {
	s := newProvisionStore(&fakeProvisioner{})
	for _, img := range []CreateImage{
		{Dataset: "tank/isos", Name: "debian.iso"},
		{Dataset: "tank/isos", Name: "noble.img"},
		{Dataset: "tank/isos", Name: "../x.img"},
		{Dataset: "", Name: "x.img"},
	} {
		opts := fullCreateOpts()
		opts.Disk.Image = &img
		if _, err := s.SubmitCreateVM(opts); !errors.Is(err, ErrBadCreate) {
			t.Errorf("image %+v = %v, want ErrBadCreate", img, err)
		}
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
	// A default must not add a NIC that nobody asked for.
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
	if _, err := s.SubmitCloneVM(7, "copy", nil); !errors.Is(err, ErrMiddlewareOff) {
		t.Errorf("clone without a provisioner = %v, want ErrMiddlewareOff", err)
	}
}

func TestCloneVM(t *testing.T) {
	fp := &fakeProvisioner{}
	s := newProvisionStore(fp)

	job, err := s.SubmitCloneVM(7, "copy_of_7", nil)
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

// TestVMUpdateFieldsMatchSchema checks the vm.update body against the
// 25.10 schema. An empty field that can be null goes as null. The CPU
// model applies only in CUSTOM mode. A zero cores, threads or timeout
// stays out.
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

// TestSubmitDeviceAdd adds each device type to a VM that has devices. The
// attach runs one time, with order = highest + 1. The disk path is the
// location and the zvol name together.
func TestSubmitDeviceAdd(t *testing.T) {
	existing := []truenas.VMDevice{{ID: 1, Order: 1001, Dtype: "NIC"}, {ID: 2, Order: 1004, Dtype: "DISK"}}
	cases := []struct {
		name string
		opts DeviceAddOpts
		call string
	}{
		{"cd-rom", DeviceAddOpts{ISO: &CreateISO{Dataset: "tank/isos", Name: "a.iso"}}, "iso"},
		{"disk", DeviceAddOpts{Disk: &CreateDisk{Location: "tank/vms", Zvol: "alpine-disk2", SizeGiB: 1}}, "disk"},
		{"nic", DeviceAddOpts{NIC: &CreateNIC{Attach: "br0"}}, "nic"},
		{"console", DeviceAddOpts{Display: &CreateDisplay{Type: "SPICE", Password: "pw"}}, "display"},
	}
	for _, tc := range cases {
		fp := &fakeProvisioner{devicesByID: map[int][]truenas.VMDevice{4: existing}}
		s := newProvisionStore(fp)
		tc.opts.Domain, tc.opts.VMID = "4_alpine", 4
		job, err := s.SubmitDeviceAdd(context.Background(), tc.opts)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		waitForJob(t, s, job.ID, StateOK)
		if len(fp.calls) != 1 || fp.calls[0] != tc.call {
			t.Errorf("%s: calls = %v, want [%s]", tc.name, fp.calls, tc.call)
		}
		if len(fp.attachOrders) != 1 || fp.attachOrders[0] != 1005 {
			t.Errorf("%s: orders = %v, want [1005]", tc.name, fp.attachOrders)
		}
	}
}

// TestSubmitDeviceAddDiskImage checks a disk from a disk image in the
// edit dialog: attach, then import; a failed import names the disk.
func TestSubmitDeviceAddDiskImage(t *testing.T) {
	for _, fail := range []bool{false, true} {
		fp := &fakeProvisioner{devicesByID: map[int][]truenas.VMDevice{4: nil}}
		if fail {
			fp.failDevice = "import"
		}
		s := newProvisionStore(fp)
		job, err := s.SubmitDeviceAdd(context.Background(), DeviceAddOpts{Domain: "4_alpine", VMID: 4,
			Disk: &CreateDisk{Location: "tank/vms", Zvol: "alpine-disk2", SizeGiB: 10,
				Image: &CreateImage{Dataset: "tank/isos", Name: "noble.raw"}}})
		if err != nil {
			t.Fatalf("fail=%v: %v", fail, err)
		}
		if strings.Join(fp.callsAfter(t, s, job.ID, fail), " ") != "disk import" {
			t.Errorf("fail=%v: calls = %v, want [disk import]", fail, fp.calls)
		}
		if len(fp.converts) != 1 || fp.converts[0] != "tank/isos/noble.raw -> tank/vms/alpine-disk2" {
			t.Errorf("fail=%v: converts = %v", fail, fp.converts)
		}
	}
}

// callsAfter waits for the job to end (failed or ok) and gives the calls.
func (f *fakeProvisioner) callsAfter(t *testing.T, s *Store, id string, fail bool) []string {
	t.Helper()
	if fail {
		done := waitForState(t, s, id, StateFailed)
		if !strings.Contains(done.Detail, "tank/vms/alpine-disk2 stays attached") {
			t.Errorf("failed import detail %q should name the empty disk", done.Detail)
		}
	} else {
		done := waitForJob(t, s, id, StateOK)
		if !strings.Contains(done.Detail, "from noble.raw") {
			t.Errorf("detail %q should name the image", done.Detail)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// TestSubmitDeviceAddOrderAndPaths checks the fallback order for a VM
// without devices, and the paths the attach receives.
func TestSubmitDeviceAddOrderAndPaths(t *testing.T) {
	fp := &fakeProvisioner{}
	s := newProvisionStore(fp)
	job, err := s.SubmitDeviceAdd(context.Background(), DeviceAddOpts{Domain: "4_a", VMID: 4,
		Disk: &CreateDisk{Location: "tank/vms", Zvol: "a-disk1", SizeGiB: 2}})
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if fp.attachOrders[0] != 200 {
		t.Errorf("order = %d, want the wizard's disk order 200", fp.attachOrders[0])
	}
	if d := fp.attachDisks[0]; d.Zvol != "tank/vms/a-disk1" || d.SizeMiB != 2048 || d.Bus != "VIRTIO" {
		t.Errorf("disk = %+v, want tank/vms/a-disk1, 2048 MiB, the VIRTIO default", d)
	}

	job, err = s.SubmitDeviceAdd(context.Background(), DeviceAddOpts{Domain: "4_a", VMID: 4,
		ISO: &CreateISO{Dataset: "tank/isos", Name: "b.iso"}})
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if fp.attachPaths[0] != "/mnt/tank/isos/b.iso" {
		t.Errorf("cd-rom path = %q", fp.attachPaths[0])
	}
}

// TestSubmitDeviceAddRefuses covers the requests that must fail at
// submit, before any job starts.
func TestSubmitDeviceAddRefuses(t *testing.T) {
	s := newProvisionStore(&fakeProvisioner{})
	cases := []struct {
		name string
		opts DeviceAddOpts
		want error
	}{
		{"no device", DeviceAddOpts{}, ErrBadUpdate},
		{"two devices", DeviceAddOpts{NIC: &CreateNIC{Attach: "br0"}, ISO: &CreateISO{Dataset: "t", Name: "a.iso"}}, ErrBadUpdate},
		{"bad zvol name", DeviceAddOpts{Disk: &CreateDisk{Location: "tank", Zvol: "a/b", SizeGiB: 1}}, ErrBadCreate},
		{"console without a password", DeviceAddOpts{Display: &CreateDisplay{Type: "VNC"}}, ErrBadCreate},
		{"nic without a bridge", DeviceAddOpts{NIC: &CreateNIC{}}, ErrBadCreate},
		{"not an iso", DeviceAddOpts{ISO: &CreateISO{Dataset: "tank/isos", Name: "a.img"}}, ErrBadCreate},
	}
	for _, tc := range cases {
		tc.opts.Domain, tc.opts.VMID = "4_a", 4
		if _, err := s.SubmitDeviceAdd(context.Background(), tc.opts); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}

// newCloneStore is a store with a provisioner and a zvol mover, for the
// clone disk names.
func newCloneStore(p VMProvisioner, m ZvolMover) *Store {
	s := newProvisionStore(p)
	s.cfg.Mover = m
	return s
}

// cloneDevices is the device list of clone 43: the two zvols get the
// default names of the middleware.
func cloneDevices() map[int][]truenas.VMDevice {
	disk := func(id int, path string) truenas.VMDevice {
		return truenas.VMDevice{ID: id, Dtype: "DISK", Attributes: map[string]any{"dtype": "DISK", "path": path}}
	}
	return map[int][]truenas.VMDevice{43: {
		disk(101, "/dev/zvol/tank/vms/alpine-boot_copy"),
		disk(102, "/dev/zvol/tank/vms/alpine-data_copy"),
		{ID: 103, Dtype: "CDROM", Attributes: map[string]any{"dtype": "CDROM", "path": "/mnt/tank/isos/a.iso"}},
	}}
}

func TestCloneRenamesDisks(t *testing.T) {
	fp := &fakeProvisioner{devicesByID: cloneDevices()}
	fm := &fakeMover{datasets: map[string]truenas.DatasetInfo{
		"tank/vms/alpine-boot_copy": {Type: "VOLUME"},
		"tank/vms/alpine-data_copy": {Type: "VOLUME"},
	}}
	s := newCloneStore(fp, fm)

	// The boot disk gets a new name. The data disk keeps the default
	// name, so it needs no rename.
	job, err := s.SubmitCloneVM(7, "copy", map[string]string{
		"tank/vms/alpine-boot": "copy-boot",
		"tank/vms/alpine-data": "alpine-data_copy",
	})
	if err != nil {
		t.Fatalf("SubmitCloneVM: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	if len(fm.calls) != 1 || fm.calls[0] != "rename tank/vms/alpine-boot_copy tank/vms/copy-boot" {
		t.Errorf("mover calls = %v, want one rename of the boot disk", fm.calls)
	}
	if len(fp.devUpdates) != 1 {
		t.Fatalf("device updates = %v, want one", fp.devUpdates)
	}
	attrs := fp.devUpdates[0][101]["attributes"].(map[string]any)
	if attrs["path"] != "/dev/zvol/tank/vms/copy-boot" {
		t.Errorf("device 101 path = %v, want the new name", attrs["path"])
	}
	if !strings.Contains(done.Detail, "copy-boot") {
		t.Errorf("detail %q should name the renamed disk", done.Detail)
	}
}

func TestCloneRefusesTakenDiskName(t *testing.T) {
	fp := &fakeProvisioner{devicesByID: cloneDevices()}
	fm := &fakeMover{datasets: map[string]truenas.DatasetInfo{"tank/vms/taken": {Type: "VOLUME"}}}
	s := newCloneStore(fp, fm)
	job, err := s.SubmitCloneVM(7, "copy", map[string]string{"tank/vms/alpine-boot": "taken"})
	if err != nil {
		t.Fatalf("SubmitCloneVM: %v", err)
	}
	done := waitForState(t, s, job.ID, StateFailed)
	if len(fp.cloneIDs) != 0 {
		t.Error("the job cloned the VM although the disk name is taken")
	}
	if !strings.Contains(done.Detail, "tank/vms/taken exists already") {
		t.Errorf("detail %q should name the taken zvol", done.Detail)
	}
}

func TestCloneDiskNameChecks(t *testing.T) {
	s := newCloneStore(&fakeProvisioner{}, &fakeMover{datasets: map[string]truenas.DatasetInfo{}})
	for _, disks := range []map[string]string{
		{"tank/vms/a": "bad/name"},
		{"tank/vms/a": ".hidden"},
		{"tank/vms/a": ""},
		{"tank/vms/a": "has space"},
		{"tank/vms/a": "a"},
		{"tank/vms/a": "same", "tank/vms/b": "same"},
		{"notapath": "x"},
	} {
		if _, err := s.SubmitCloneVM(7, "copy", disks); !errors.Is(err, ErrBadCreate) {
			t.Errorf("disks %v = %v, want ErrBadCreate", disks, err)
		}
	}
	noMover := newProvisionStore(&fakeProvisioner{})
	if _, err := noMover.SubmitCloneVM(7, "copy", map[string]string{"tank/vms/a": "b"}); !errors.Is(err, ErrMiddlewareOff) {
		t.Errorf("disk names without a mover = %v, want ErrMiddlewareOff", err)
	}
	// Only default names: no mover needed, no rename step.
	if _, err := noMover.SubmitCloneVM(7, "copy2", map[string]string{"tank/vms/a": "a_copy2"}); err != nil {
		t.Errorf("default names without a mover = %v, want nil", err)
	}
}

// TestVideoCardField checks the video card of a VM. vm.update gets the
// field only when the request has a value, because a release before
// TrueNAS 27 refuses it.
func TestVideoCardField(t *testing.T) {
	if v, ok := updateFields(UpdateVMOpts{})["video_model"]; ok {
		t.Errorf("no video card chosen, but vm.update gets %v", v)
	}
	if got := updateFields(UpdateVMOpts{VideoModel: "QXL"})["video_model"]; got != "QXL" {
		t.Errorf("video_model = %v, want QXL", got)
	}
	for value, ok := range map[string]bool{"": true, "VGA": true, "QXL": true, "VIRTIO": true, "vga": false, "CIRRUS": false} {
		err := normalizeVMExtras(ErrBadUpdate, &CreateVMOpts{VideoModel: value})
		if (err == nil) != ok {
			t.Errorf("video card %q: err = %v, want ok %v", value, err, ok)
		}
	}
}
