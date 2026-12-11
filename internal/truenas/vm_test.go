package truenas

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func connectFake(t *testing.T, f *fakeMiddleware) (*Client, context.CancelFunc) {
	t.Helper()
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })
	return c, cancel
}

func TestVMsQuery(t *testing.T) {
	f := newFake(t, false)
	f.vmRows = []map[string]any{
		{"id": 7, "name": "alpine_test", "status": "RUNNING", "devices": []any{
			map[string]any{"id": 2, "order": 1002, "attributes": map[string]any{"dtype": "DISK", "path": "/dev/zvol/tank/vms/alpine-data"}},
			map[string]any{"id": 1, "order": 1001, "attributes": map[string]any{"dtype": "DISK", "path": "/dev/zvol/tank/vms/alpine-boot"}},
			map[string]any{"id": 3, "order": 1003, "attributes": map[string]any{"dtype": "CDROM", "path": "/mnt/tank/isos/a.iso"}},
			map[string]any{"id": 4, "order": 1004, "attributes": map[string]any{"dtype": "DISK", "path": "/mnt/tank/raw/disk.img"}},
		}},
		{"id": 12, "name": "win_test", "status": "STOPPED"},
	}
	c, cancel := connectFake(t, f)
	defer cancel()

	rows, err := c.VMs(context.Background())
	if err != nil {
		t.Fatalf("VMs: %v", err)
	}
	if len(rows) != 2 || rows[0].ID != 7 || rows[0].Name != "alpine_test" || rows[0].Status != "RUNNING" {
		t.Errorf("rows = %+v, want the two canned rows decoded", rows)
	}
	if got := rows[0].Disks; len(got) != 2 || got[0] != "tank/vms/alpine-boot" || got[1] != "tank/vms/alpine-data" {
		t.Errorf("disks = %v, want the two zvols in device order", got)
	}
	if rows[1].Disks == nil || len(rows[1].Disks) != 0 {
		t.Errorf("a VM with no devices has disks %v, want an empty list", rows[1].Disks)
	}
}

func TestVMCreateSendsSafetyFlags(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()

	id, err := c.VMCreate(context.Background(), VMCreateParams{
		Name: "new_vm", MemoryMiB: 2048, VCPUs: 2,
		Bootloader: "UEFI", CPUMode: "HOST-PASSTHROUGH", Time: "LOCAL",
		Description: "a test",
	})
	if err != nil {
		t.Fatalf("VMCreate: %v", err)
	}
	if id == 0 {
		t.Fatal("VMCreate returned id 0")
	}
	if len(f.vmCreates) != 1 {
		t.Fatalf("captured %d creates, want 1", len(f.vmCreates))
	}
	got := f.vmCreates[0]
	if got["name"] != "new_vm" || got["memory"] != float64(2048) || got["vcpus"] != float64(2) {
		t.Errorf("create payload identity = %v", got)
	}
	if got["description"] != "a test" {
		t.Errorf("create payload description = %v, want carried", got["description"])
	}
	// The two flags the provision flow depends on: no implicit
	// display device, no autostart before the devices attach.
	if ensure, _ := got["ensure_display_device"].(bool); ensure {
		t.Error("create payload sets ensure_display_device; the wizard attaches its own display")
	}
	if start, _ := got["autostart"].(bool); start {
		t.Error("create payload sets autostart; it must be enabled only after every device attached")
	}
}

func TestVMCloneAndDelete(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()

	f.vmRows = []map[string]any{{"id": 44, "name": "copy_of_7", "status": "STOPPED"}}
	id, err := c.VMClone(context.Background(), 7, "copy_of_7")
	if err != nil {
		t.Fatalf("VMClone: %v", err)
	}
	if id != 44 {
		t.Errorf("clone id = %d, want 44 from vm.query", id)
	}
	if len(f.cloneNames) != 2 || f.cloneNames[0] != "7" || f.cloneNames[1] != "copy_of_7" {
		t.Errorf("clone args = %v, want [7 copy_of_7]", f.cloneNames)
	}

	if err := c.VMDelete(context.Background(), 7, false); err != nil {
		t.Fatalf("VMDelete: %v", err)
	}
	if len(f.vmDeletes) != 1 || f.vmDeletes[0] != 7 {
		t.Errorf("delete ids = %v, want [7]", f.vmDeletes)
	}
	if len(f.deleteZvols) != 1 || f.deleteZvols[0] {
		t.Errorf("delete zvols = %v, want [false] (rollback keeps zvols)", f.deleteZvols)
	}

	// vm.start sends the id only, so the middleware defaults apply.
	if err := c.VMStart(context.Background(), 7); err != nil {
		t.Fatalf("VMStart: %v", err)
	}
	if len(f.vmStarts) != 1 || len(f.vmStarts[0]) != 1 || f.vmStarts[0][0] != float64(7) {
		t.Errorf("start params = %v, want [[7]]", f.vmStarts)
	}

	if err := c.VMSetAutostart(context.Background(), 7, true); err != nil {
		t.Fatalf("VMSetAutostart: %v", err)
	}
	if len(f.vmUpdates) != 1 || f.vmUpdates[0]["autostart"] != true {
		t.Errorf("update payloads = %v, want autostart true", f.vmUpdates)
	}
}

func TestAttachDeviceShapes(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()
	ctx := context.Background()

	if err := c.VMAttachDisk(ctx, 5, 200, DiskDevice{Zvol: "nvme/vms/new-disk1", SizeMiB: 20480, Bus: "VIRTIO"}); err != nil {
		t.Fatalf("VMAttachDisk: %v", err)
	}
	if err := c.VMAttachCdrom(ctx, 5, 100, "/mnt/tank/isos/install.iso"); err != nil {
		t.Fatalf("VMAttachCdrom: %v", err)
	}
	if err := c.VMAttachNic(ctx, 5, 300, NicDevice{Attach: "br0", Type: "VIRTIO"}); err != nil {
		t.Fatalf("VMAttachNic: %v", err)
	}
	// VNC with a web port asked for: 25.10 refuses web on VNC, so both drop.
	if err := c.VMAttachDisplay(ctx, 5, 400, DisplayDevice{Type: "VNC", Password: "pw", Port: 5900, Bind: "0.0.0.0", WebPort: 5907}); err != nil {
		t.Fatalf("VMAttachDisplay: %v", err)
	}
	if err := c.VMAttachDisplay(ctx, 5, 401, DisplayDevice{Type: "SPICE", Password: "pw", Bind: "0.0.0.0"}); err != nil {
		t.Fatalf("VMAttachDisplay without a port: %v", err)
	}

	if len(f.devices) != 5 {
		t.Fatalf("captured %d devices, want 5", len(f.devices))
	}
	disk := f.devices[0]
	if disk["dtype"] != "DISK" || disk["create_zvol"] != true ||
		disk["zvol_name"] != "nvme/vms/new-disk1" || disk["zvol_volsize"] != float64(20480*1024*1024) {
		t.Errorf("disk attrs = %v", disk)
	}
	if f.devices[1]["dtype"] != "CDROM" || f.devices[1]["path"] != "/mnt/tank/isos/install.iso" {
		t.Errorf("cdrom attrs = %v", f.devices[1])
	}
	nic := f.devices[2]
	if nic["dtype"] != "NIC" || nic["nic_attach"] != "br0" || nic["type"] != "VIRTIO" {
		t.Errorf("nic attrs = %v", nic)
	}
	disp := f.devices[3]
	if disp["dtype"] != "DISPLAY" || disp["bind"] != "0.0.0.0" || disp["web"] != false ||
		disp["password"] != "pw" || disp["port"] != float64(5900) {
		t.Errorf("display attrs = %v", disp)
	}
	if _, has := disp["web_port"]; has {
		t.Error("a VNC display must not carry a web port")
	}
	if f.devices[4]["web"] != true {
		t.Errorf("a SPICE display keeps web access on, got %v", f.devices[4])
	}
	if _, has := f.devices[4]["port"]; has {
		t.Error("display without a port must omit it (auto-assign), got a port key")
	}
}

func TestAttachFailureSurfacesDtype(t *testing.T) {
	f := newFake(t, false)
	f.failDevice = "NIC"
	c, cancel := connectFake(t, f)
	defer cancel()

	err := c.VMAttachNic(context.Background(), 5, 300, NicDevice{Attach: "br0"})
	if err == nil {
		t.Fatal("attaching a NIC the fake refuses returned nil")
	}
	if !strings.Contains(err.Error(), "NIC") {
		t.Errorf("error %q should name the device type", err)
	}
}

func TestNicAttachChoicesBothShapes(t *testing.T) {
	// 25.10 sends a dict keyed by interface; newer builds send a list.
	f := newFake(t, false)
	f.nicChoices = json.RawMessage(`{"br0": "bridge", "br1": "bridge"}`)
	c, cancel := connectFake(t, f)
	defer cancel()

	got, err := c.NicAttachChoices(context.Background())
	if err != nil {
		t.Fatalf("NicAttachChoices (dict): %v", err)
	}
	if len(got) != 2 || got[0] != "br0" || got[1] != "br1" {
		t.Errorf("dict choices = %v, want sorted [br0 br1]", got)
	}

	f2 := newFake(t, false)
	f2.nicChoices = json.RawMessage(`[{"value": "br0", "label": "bridge 0"}]`)
	c2, cancel2 := connectFake(t, f2)
	defer cancel2()
	got2, err := c2.NicAttachChoices(context.Background())
	if err != nil {
		t.Fatalf("NicAttachChoices (list): %v", err)
	}
	if len(got2) != 1 || got2[0] != "br0" {
		t.Errorf("list choices = %v, want [br0]", got2)
	}
}

func TestISOsFilterAndValidate(t *testing.T) {
	f := newFake(t, false)
	f.listdir = map[string][]map[string]any{
		"/mnt/tank/isos": {
			{"name": "b.ISO", "type": "FILE_TYPE"},
			{"name": "a.iso", "type": "FILE"},
			{"name": "c.img", "type": "FILE_TYPE"},
			{"name": "subdir", "type": "DIRECTORY_TYPE"},
		},
	}
	c, cancel := connectFake(t, f)
	defer cancel()

	got, err := c.ISOs(context.Background(), "tank/isos")
	if err != nil {
		t.Fatalf("ISOs: %v", err)
	}
	if len(got) != 2 || got[0] != "a.iso" || got[1] != "b.ISO" {
		t.Errorf("isos = %v, want sorted [a.iso b.ISO] with img and directories dropped", got)
	}

	for _, bad := range []string{"", "/tank/isos", "tank/../isos", "tank/.system", "tank/"} {
		if _, err := c.ISOs(context.Background(), bad); err == nil {
			t.Errorf("ISOs(%q) accepted a path the middleware would refuse", bad)
		}
	}
}

// TestDiskImagesList checks the disk image list: the disk image types
// only, with their sizes, sorted by name.
func TestDiskImagesList(t *testing.T) {
	f := newFake(t, false)
	f.listdir = map[string][]map[string]any{
		"/mnt/tank/isos": {
			{"name": "noble.img", "type": "FILE", "size": 600 << 20},
			{"name": "noble.raw", "type": "FILE", "size": 3 << 30},
			{"name": "a.iso", "type": "FILE"},
			{"name": "haos.qcow2", "type": "FILE", "size": 400 << 20},
			{"name": "old.vmdk", "type": "FILE_TYPE", "size": 10},
			{"name": "notes.txt", "type": "FILE"},
			{"name": "disks.img", "type": "DIRECTORY"},
		},
	}
	c, cancel := connectFake(t, f)
	defer cancel()

	got, err := c.DiskImages(context.Background(), "tank/isos")
	if err != nil {
		t.Fatalf("DiskImages: %v", err)
	}
	// noble.img is not in the list: the middleware does not import .img.
	want := []DiskImage{{"haos.qcow2", 400 << 20}, {"noble.raw", 3 << 30}, {"old.vmdk", 10}}
	if len(got) != len(want) {
		t.Fatalf("disk images = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("disk image %d = %v, want %v", i, got[i], want[i])
		}
	}
}

// TestConvertImage checks the one parameter of vm.device.convert, the
// wait for its job, and the checks before the call.
func TestConvertImage(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()

	if err := c.ConvertImage(context.Background(), "tank/isos", "haos.qcow2", "tank/vms/haos-disk1"); err != nil {
		t.Fatalf("ConvertImage: %v", err)
	}
	f.mu.Lock()
	converts := f.converts
	f.mu.Unlock()
	want := `[{"destination":"/dev/zvol/tank/vms/haos-disk1","source":"/mnt/tank/isos/haos.qcow2"}]`
	if len(converts) != 1 || converts[0] != want {
		t.Errorf("convert params = %v, want %s", converts, want)
	}

	for _, bad := range [][3]string{
		{"tank/isos", "a.iso", "tank/vms/x"},
		{"tank/isos", "a.img", "tank/vms/x"},
		{"tank/isos", "../a.img", "tank/vms/x"},
		{"", "a.img", "tank/vms/x"},
		{"tank/isos", "a.img", "tank/../x"},
	} {
		if err := c.ConvertImage(context.Background(), bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("ConvertImage(%v) was accepted", bad)
		}
	}

	f.mu.Lock()
	f.jobRows = []map[string]any{{"id": 7, "state": "FAILED", "error": "zvol is too small"}}
	f.mu.Unlock()
	if err := c.ConvertImage(context.Background(), "tank/isos", "a.raw", "tank/vms/x"); err == nil || !strings.Contains(err.Error(), "too small") {
		t.Errorf("a failed convert job = %v, want its error", err)
	}
}

// TestVirtualSize checks the size call and its checks.
func TestVirtualSize(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()
	got, err := c.VirtualSize(context.Background(), "tank/isos", "haos.qcow2")
	if err != nil || got != 20<<30 {
		t.Errorf("VirtualSize = %d, %v; want 20 GiB", got, err)
	}
	if _, err := c.VirtualSize(context.Background(), "tank/isos", "a.iso"); err == nil {
		t.Error("VirtualSize accepted an ISO")
	}
}

// TestStoredImageName checks that an .img file is saved as .raw, the
// name that vm.device.convert can import.
func TestStoredImageName(t *testing.T) {
	for in, want := range map[string]string{
		"noble-server-cloudimg-amd64.img": "noble-server-cloudimg-amd64.raw",
		"OS.IMG":                          "OS.raw",
		"haos.qcow2":                      "haos.qcow2",
		"debian.iso":                      "debian.iso",
	} {
		if got := StoredImageName(in); got != want {
			t.Errorf("StoredImageName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestVMGetDecodesConfig(t *testing.T) {
	f := newFake(t, false)
	f.vmInstances = map[int]map[string]any{
		7: {"id": 7, "name": "alpine_test", "description": "a test", "memory": 512,
			"vcpus": 1, "bootloader": "UEFI", "cpu_mode": "HOST-PASSTHROUGH", "cpu_model": "",
			"time": "LOCAL", "autostart": false, "status": "STOPPED"},
	}
	c, cancel := connectFake(t, f)
	defer cancel()

	inst, err := c.VMGet(context.Background(), 7)
	if err != nil {
		t.Fatalf("VMGet: %v", err)
	}
	if inst.Name != "alpine_test" || inst.MemoryMiB != 512 || inst.Bootloader != "UEFI" ||
		inst.CPUMode != "HOST-PASSTHROUGH" || inst.Status != "STOPPED" {
		t.Errorf("instance = %+v, want the canned config decoded", inst)
	}

	if _, err := c.VMGet(context.Background(), 999); err == nil {
		t.Error("VMGet for an id the fake does not know returned nil error")
	}
}

func TestVMDevicesAndGuard(t *testing.T) {
	f := newFake(t, false)
	f.vmDevices = map[int][]map[string]any{
		7: {
			{"id": 3, "order": 100, "dtype": "CDROM", "attributes": map[string]any{"path": "/mnt/tank/isos/a.iso"}},
			{"id": 4, "order": 200, "dtype": "DISPLAY", "attributes": map[string]any{"password": "pw", "port": float64(5900)}},
		},
	}
	c, cancel := connectFake(t, f)
	defer cancel()
	ctx := context.Background()

	devices, err := c.VMDevices(ctx, 7)
	if err != nil {
		t.Fatalf("VMDevices: %v", err)
	}
	if len(devices) != 2 || devices[0].Dtype != "CDROM" || devices[0].Attributes["path"] != "/mnt/tank/isos/a.iso" {
		t.Errorf("devices = %+v, want the two canned rows decoded", devices)
	}

	ok, err := c.HasDevice(ctx, 7, 4)
	if err != nil || !ok {
		t.Errorf("HasDevice(7, 4) = %v %v, want true nil", ok, err)
	}
	ok, err = c.HasDevice(ctx, 7, 999)
	if err != nil || ok {
		t.Errorf("HasDevice(7, 999) = %v %v, want false nil (the guard refuses strangers)", ok, err)
	}
}

// TestVMDeviceDecodesNestedDtype checks the 25.10 row shape, where dtype
// sits inside attributes and not at the top of the row.
func TestVMDeviceDecodesNestedDtype(t *testing.T) {
	raw := `[{"id": 13, "order": 1002, "vm": 4, "attributes": {"dtype": "DISPLAY", "port": 5900, "web_port": 5907, "web": false, "type": "VNC"}}]`
	var items []VMDevice
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(items) != 1 || items[0].Dtype != "DISPLAY" || items[0].ID != 13 || items[0].Attributes["web_port"] != float64(5907) {
		t.Errorf("items = %+v, want a DISPLAY row with web_port 5907", items)
	}
}

func TestVMUpdateFieldsAndDeviceWrites(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()
	ctx := context.Background()

	if err := c.VMUpdateFields(ctx, 7, map[string]any{"autostart": true, "memory": 1024}); err != nil {
		t.Fatalf("VMUpdateFields: %v", err)
	}
	if len(f.vmUpdateIDs) != 1 || f.vmUpdateIDs[0] != 7 {
		t.Errorf("update ids = %v, want [7]", f.vmUpdateIDs)
	}
	if len(f.vmUpdates) != 1 || f.vmUpdates[0]["memory"] != float64(1024) {
		t.Errorf("update fields = %v", f.vmUpdates)
	}

	if err := c.VMUpdateDevice(ctx, 3, map[string]any{"attributes": map[string]any{"path": "/mnt/x.iso"}}); err != nil {
		t.Fatalf("VMUpdateDevice: %v", err)
	}
	if len(f.devUpdates) != 1 || f.devUpdates[0]["id"] != 3 {
		t.Errorf("device updates = %v, want device 3", f.devUpdates)
	}

	if err := c.VMDeleteDevice(ctx, 3, true, false, false); err != nil {
		t.Fatalf("VMDeleteDevice: %v", err)
	}
	if len(f.devDeletes) != 1 {
		t.Fatalf("device deletes = %v, want one", f.devDeletes)
	}
	del := f.devDeletes[0]
	if del["id"] != 3 || del["zvol"] != true || del["raw_file"] != false || del["force"] != false {
		t.Errorf("delete payload = %v, want id 3 zvol true", del)
	}
}

func TestVMStateAcceptsStringAndObject(t *testing.T) {
	var rows []VMRow
	in := `[{"id":1,"name":"a","status":"RUNNING"},
	{"id":2,"name":"b","status":{"state":"STOPPED","pid":null,"domain_state":"SHUTOFF"}},
	{"id":3,"name":"c","status":null}]`
	if err := json.Unmarshal([]byte(in), &rows); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []VMState{"RUNNING", "STOPPED", ""}
	for i, w := range want {
		if rows[i].Status != w {
			t.Errorf("row %d status = %q, want %q", i, rows[i].Status, w)
		}
	}
}
