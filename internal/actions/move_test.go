package actions

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"pademelon/internal/model"
	"pademelon/internal/schedule"
	"pademelon/internal/truenas"
)

type fakeMover struct {
	mu       sync.Mutex
	datasets map[string]truenas.DatasetInfo
	calls    []string
	failCopy bool
}

func (f *fakeMover) note(c string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
}
func (f *fakeMover) Dataset(_ context.Context, id string) (truenas.DatasetInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.datasets[id]
	if !ok {
		return truenas.DatasetInfo{}, truenas.ErrNoDataset
	}
	return d, nil
}
func (f *fakeMover) RenameDataset(_ context.Context, id, newName string) error {
	f.note("rename " + id + " " + newName)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.datasets[newName] = f.datasets[id]
	delete(f.datasets, id)
	return nil
}
func (f *fakeMover) ReplicateLocal(_ context.Context, src, dst string) error {
	f.note("copy " + src + " " + dst)
	if f.failCopy {
		return errors.New("no space")
	}
	return nil
}
func (f *fakeMover) DeleteZvol(_ context.Context, id string) error {
	f.note("delete " + id)
	return nil
}
func (f *fakeMover) CreateSnapshot(_ context.Context, ds, name string) (string, error) {
	f.note("snapshot " + ds)
	return ds + "@" + name, nil
}

type failingUpdates struct{ *fakeProvisioner }

func (f failingUpdates) VMUpdateDevice(context.Context, int, map[string]any) error {
	return errors.New("vm.device.update refused")
}

func moveStore(fp VMProvisioner, mover *fakeMover, tm *fakeTaskManager, state string) *Store {
	s := newProvisionStore(fp)
	s.cfg.Snapshot = snapWith(model.VM{Domain: "4_alpine", State: state,
		Disks: []model.Disk{{Source: "/dev/zvol/tank/vms/a-disk1"}}})
	s.cfg.Mover = mover
	s.cfg.Tasks = tm
	return s
}

func disk() map[int][]truenas.VMDevice {
	return map[int][]truenas.VMDevice{4: {{ID: 57, Dtype: "DISK", Attributes: map[string]any{"dtype": "DISK", "path": "/dev/zvol/tank/vms/a-disk1"}}}}
}

func baseDatasets() map[string]truenas.DatasetInfo {
	return map[string]truenas.DatasetInfo{
		"tank/vms/a-disk1": {Type: "VOLUME", Used: 10 << 30},
		"tank/fast":        {Type: "FILESYSTEM", Available: 100 << 30},
		"nvme/vms":         {Type: "FILESYSTEM", Available: 100 << 30},
		"small/vms":        {Type: "FILESYSTEM", Available: 1 << 30},
	}
}

func TestMoveSamePoolRenamesAndMovesTasks(t *testing.T) {
	fp := &fakeProvisioner{devicesByID: disk()}
	mover := &fakeMover{datasets: baseDatasets()}
	tm := &fakeTaskManager{tasks: []truenas.SnapshotTask{
		{ID: 1, Dataset: "tank/vms/a-disk1", NamingSchema: FreezeSchema, LifetimeValue: 1, LifetimeUnit: "DAY", Schedule: schedule.Schedule{Minute: "0"}},
		{ID: 2, Dataset: "tank/vms", Recursive: true, Enabled: true},
	}}
	s := moveStore(fp, mover, tm, "stopped")
	job, err := s.SubmitZvolMove(context.Background(), MoveOpts{Domain: "4_alpine", VMID: 4, Device: 57, Target: "tank/fast", Name: "a-disk1"})
	if err != nil {
		t.Fatal(err)
	}
	got := waitForJob(t, s, job.ID, StateOK)
	if len(mover.calls) != 1 || mover.calls[0] != "rename tank/vms/a-disk1 tank/fast/a-disk1" {
		t.Errorf("mover calls = %v, want one rename", mover.calls)
	}
	if len(fp.devUpdates) != 1 {
		t.Fatalf("device updates = %v", fp.devUpdates)
	}
	attrs := fp.devUpdates[0][57]["attributes"].(map[string]any)
	if attrs["path"] != "/dev/zvol/tank/fast/a-disk1" {
		t.Errorf("repoint = %v", attrs)
	}
	if spec, ok := tm.updated[1]; !ok || spec.Dataset != "tank/fast/a-disk1" || spec.NamingSchema != FreezeSchema {
		t.Errorf("task 1 update = %+v %v, want it to follow the zvol and keep its schema", spec, ok)
	}
	if !strings.Contains(got.Detail, "2 (tank/vms)") || strings.Contains(got.Detail, "kept") {
		t.Errorf("detail = %q, want task 2 named as lost and no old zvol kept", got.Detail)
	}
}

func TestMoveCrossPoolCopiesAndKeepsOld(t *testing.T) {
	fp := &fakeProvisioner{devicesByID: disk()}
	mover := &fakeMover{datasets: baseDatasets()}
	s := moveStore(fp, mover, &fakeTaskManager{}, "stopped")
	job, err := s.SubmitZvolMove(context.Background(), MoveOpts{Domain: "4_alpine", VMID: 4, Device: 57, Target: "nvme/vms", Name: "a-disk1"})
	if err != nil {
		t.Fatal(err)
	}
	got := waitForJob(t, s, job.ID, StateOK)
	want := []string{"snapshot tank/vms/a-disk1", "copy tank/vms/a-disk1 nvme/vms/a-disk1"}
	if strings.Join(mover.calls, ";") != strings.Join(want, ";") {
		t.Errorf("mover calls = %v, want %v", mover.calls, want)
	}
	if !strings.Contains(got.Detail, "old zvol tank/vms/a-disk1 is kept") {
		t.Errorf("detail = %q", got.Detail)
	}
}

func TestMoveRefusesAndFailsSafely(t *testing.T) {
	ctx := context.Background()
	opts := MoveOpts{Domain: "4_alpine", VMID: 4, Device: 57, Target: "nvme/vms", Name: "a-disk1"}

	running := moveStore(&fakeProvisioner{devicesByID: disk()}, &fakeMover{datasets: baseDatasets()}, &fakeTaskManager{}, "running")
	if _, err := running.SubmitZvolMove(ctx, opts); !errors.Is(err, ErrInvalidState) {
		t.Errorf("running VM: err = %v", err)
	}
	s := moveStore(&fakeProvisioner{devicesByID: disk()}, &fakeMover{datasets: baseDatasets()}, &fakeTaskManager{}, "stopped")
	bad := opts
	bad.Name = "a/b"
	if _, err := s.SubmitZvolMove(ctx, bad); !errors.Is(err, ErrBadMove) {
		t.Errorf("bad name: err = %v", err)
	}
	bad = opts
	bad.Device = 99
	if _, err := s.SubmitZvolMove(ctx, bad); !errors.Is(err, ErrUnknownDevice) {
		t.Errorf("unknown device: err = %v", err)
	}

	// Not enough space on the other pool: fails at the check, nothing copied.
	mover := &fakeMover{datasets: baseDatasets()}
	s = moveStore(&fakeProvisioner{devicesByID: disk()}, mover, &fakeTaskManager{}, "stopped")
	small := opts
	small.Target = "small/vms"
	job, err := s.SubmitZvolMove(ctx, small)
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, s, job.ID, StateFailed)
	if len(mover.calls) != 0 {
		t.Errorf("a move without space made calls %v", mover.calls)
	}

	// The repoint fails after a rename in one pool: the job renames the zvol
	// back.
	mover = &fakeMover{datasets: baseDatasets()}
	s = moveStore(failingUpdates{&fakeProvisioner{devicesByID: disk()}}, mover, &fakeTaskManager{}, "stopped")
	same := opts
	same.Target = "tank/fast"
	job, err = s.SubmitZvolMove(ctx, same)
	if err != nil {
		t.Fatal(err)
	}
	got := waitForJob(t, s, job.ID, StateFailed)
	if len(mover.calls) != 2 || mover.calls[1] != "rename tank/fast/a-disk1 tank/vms/a-disk1" {
		t.Errorf("calls = %v, want the rename back", mover.calls)
	}
	if !strings.Contains(got.Detail, "renamed back") {
		t.Errorf("detail = %q", got.Detail)
	}
}

func TestZvolDestroyRefusesAZvolInUse(t *testing.T) {
	mover := &fakeMover{datasets: map[string]truenas.DatasetInfo{
		"tank/vms/a-disk1": {Type: "VOLUME"}, "tank/vms/old": {Type: "VOLUME"}, "tank/vms": {Type: "FILESYSTEM"},
	}}
	s := moveStore(&fakeProvisioner{}, mover, nil, "stopped")
	ctx := context.Background()
	if _, err := s.SubmitZvolDestroy(ctx, "4_alpine", "tank/vms/a-disk1"); !errors.Is(err, ErrBadMove) {
		t.Errorf("zvol in use: err = %v", err)
	}
	if _, err := s.SubmitZvolDestroy(ctx, "4_alpine", "tank/vms"); !errors.Is(err, ErrBadMove) {
		t.Errorf("a filesystem: err = %v", err)
	}
	if _, err := s.SubmitZvolDestroy(ctx, "4_alpine", "tank"); !errors.Is(err, ErrBadMove) {
		t.Errorf("a pool: err = %v", err)
	}
	job, err := s.SubmitZvolDestroy(ctx, "4_alpine", "tank/vms/old")
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if len(mover.calls) != 1 || mover.calls[0] != "delete tank/vms/old" {
		t.Errorf("calls = %v", mover.calls)
	}
}

// TestDeviceUpdateAllowList: the device-update route accepts only the
// attributes the edit dialog sends, per device type.
func TestDeviceUpdateAllowList(t *testing.T) {
	fp := &fakeProvisioner{devicesByID: map[int][]truenas.VMDevice{4: {
		{ID: 1, Dtype: "CDROM"}, {ID: 2, Dtype: "DISK"}, {ID: 3, Dtype: "DISPLAY"}, {ID: 4, Dtype: "NIC"},
	}}}
	s := newProvisionStore(fp)
	ctx := context.Background()
	bad := []struct {
		dev   int
		attrs map[string]any
	}{
		{2, map[string]any{"path": "/dev/zvol/tank/other-vm-disk"}},
		{1, map[string]any{"dtype": "DISK"}},
		{1, map[string]any{"path": "/etc/passwd"}},
		{1, map[string]any{"path": "/mnt/../etc/passwd"}},
		{3, map[string]any{"bind": "not-an-ip"}},
		{3, map[string]any{"type": "SPICE"}},
		{4, map[string]any{"mac": "00:11:22:33:44:55"}},
	}
	for _, tc := range bad {
		if _, err := s.SubmitDeviceUpdate(ctx, DeviceUpdateOpts{Domain: "4_a", VMID: 4, Device: tc.dev, Attributes: tc.attrs}); !errors.Is(err, ErrBadUpdate) {
			t.Errorf("device %d %v: err = %v, want ErrBadUpdate", tc.dev, tc.attrs, err)
		}
	}
	for _, tc := range []struct {
		dev   int
		attrs map[string]any
	}{
		{1, map[string]any{"path": "/mnt/tank/isos/a.iso"}},
		{3, map[string]any{"password": "pw", "port": 5900, "web": false, "bind": "0.0.0.0"}},
		{4, map[string]any{"nic_attach": nil}},
	} {
		// One domain label each: the store runs one update per VM at a time.
		domain := fmt.Sprintf("4_a%d", tc.dev)
		if _, err := s.SubmitDeviceUpdate(ctx, DeviceUpdateOpts{Domain: domain, VMID: 4, Device: tc.dev, Attributes: tc.attrs}); err != nil {
			t.Errorf("device %d %v: %v", tc.dev, tc.attrs, err)
		}
	}
}

// TestVMDelete: the typed name must match, the VM must be stopped, and a
// delete with the disks names the snapshot tasks left on those zvols.
func TestVMDelete(t *testing.T) {
	ctx := context.Background()
	tm := &fakeTaskManager{tasks: []truenas.SnapshotTask{
		{ID: 3, Dataset: "tank/vms/a-disk1"}, {ID: 4, Dataset: "tank/other"},
	}}

	running := moveStore(&fakeProvisioner{devicesByID: disk()}, &fakeMover{}, tm, "running")
	if _, err := running.SubmitVMDelete(ctx, VMDeleteOpts{Domain: "4_alpine", VMID: 4, Confirm: "4_alpine"}); !errors.Is(err, ErrInvalidState) {
		t.Errorf("running VM: err = %v, want ErrInvalidState", err)
	}

	fp := &fakeProvisioner{devicesByID: disk()}
	s := moveStore(fp, &fakeMover{}, tm, "stopped")
	if _, err := s.SubmitVMDelete(ctx, VMDeleteOpts{Domain: "4_alpine", VMID: 4, Confirm: "4_alpin"}); !errors.Is(err, ErrBadUpdate) {
		t.Errorf("wrong name: err = %v, want ErrBadUpdate", err)
	}
	if _, err := s.SubmitVMDelete(ctx, VMDeleteOpts{Domain: "9_none", VMID: 9, Confirm: "9_none"}); !errors.Is(err, ErrUnknownDomain) {
		t.Errorf("unknown VM: err = %v, want ErrUnknownDomain", err)
	}
	if len(fp.deletes) != 0 {
		t.Fatalf("a refused delete called vm.delete: %v", fp.deletes)
	}

	job, err := s.SubmitVMDelete(ctx, VMDeleteOpts{Domain: "4_alpine", VMID: 4, Confirm: "4_alpine", Zvols: true})
	if err != nil {
		t.Fatal(err)
	}
	got := waitForJob(t, s, job.ID, StateOK)
	if len(fp.deletes) != 1 || fp.deletes[0] != 4 || !fp.deleteZvols[0] {
		t.Errorf("deletes = %v %v, want vm 4 with its zvols", fp.deletes, fp.deleteZvols)
	}
	if !strings.Contains(got.Detail, "3 (tank/vms/a-disk1)") || strings.Contains(got.Detail, "tank/other") {
		t.Errorf("detail = %q, want task 3 named and task 4 left out", got.Detail)
	}

	// Without the disks: the zvols are named as kept.
	fp2 := &fakeProvisioner{devicesByID: disk()}
	s2 := moveStore(fp2, &fakeMover{}, tm, "stopped")
	job, err = s2.SubmitVMDelete(ctx, VMDeleteOpts{Domain: "4_alpine", VMID: 4, Confirm: "4_alpine"})
	if err != nil {
		t.Fatal(err)
	}
	got = waitForJob(t, s2, job.ID, StateOK)
	if fp2.deleteZvols[0] || !strings.Contains(got.Detail, "kept: tank/vms/a-disk1") {
		t.Errorf("zvols = %v, detail = %q", fp2.deleteZvols, got.Detail)
	}
}
