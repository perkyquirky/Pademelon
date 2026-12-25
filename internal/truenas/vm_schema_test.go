package truenas

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"testing"
)

// schemaFile is the middleware's own description of vm.create and
// vm.device.create, saved from a 25.10 host with core.get_methods. Save
// a new copy after each TrueNAS upgrade: this test then names every
// field that is new.
const schemaFile = "testdata/vm-schema-25.10.json"

type schemaProps struct {
	Properties map[string]json.RawMessage `json:"properties"`
}

type deviceSchema struct {
	Title string `json:"title"`
	schemaProps
}

func loadSchema(t *testing.T) (vm schemaProps, devices map[string]deviceSchema) {
	t.Helper()
	raw, err := os.ReadFile(schemaFile)
	if err != nil {
		t.Fatalf("read %s: %v", schemaFile, err)
	}
	var file struct {
		VMCreate     schemaProps `json:"vm.create"`
		DeviceCreate struct {
			Properties struct {
				Attributes struct {
					OneOf []deviceSchema `json:"oneOf"`
				} `json:"attributes"`
			} `json:"properties"`
		} `json:"vm.device.create"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("decode %s: %v", schemaFile, err)
	}
	devices = map[string]deviceSchema{}
	for _, d := range file.DeviceCreate.Properties.Attributes.OneOf {
		devices[d.Title] = d
	}
	if len(file.VMCreate.Properties) == 0 || len(devices) == 0 {
		t.Fatalf("%s has no fields; did the file change shape?", schemaFile)
	}
	return file.VMCreate, devices
}

// missingFrom lists the schema fields that are not in the wizard's
// payload and not in the reviewed skip list. It also lists the skip
// entries that do not name a schema field.
func missingFrom(schema map[string]json.RawMessage, sent map[string]any, skip map[string]string) (uncovered, stale []string) {
	for name := range schema {
		_, isSent := sent[name]
		_, isSkipped := skip[name]
		if !isSent && !isSkipped {
			uncovered = append(uncovered, name)
		}
	}
	for name := range skip {
		if _, ok := schema[name]; !ok {
			stale = append(stale, name)
		}
	}
	sort.Strings(uncovered)
	sort.Strings(stale)
	return uncovered, stale
}

// TestWizardCoversTheMiddlewareSchema fails when the middleware offers
// a field that the wizard neither sends nor lists as left out on
// purpose. Each skip entry carries its reason, so a reader can judge
// the choice.
func TestWizardCoversTheMiddlewareSchema(t *testing.T) {
	vm, devices := loadSchema(t)

	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()
	ctx := context.Background()

	// Every optional input is set, so the payload shows every field the
	// wizard can send.
	if _, err := c.VMCreate(ctx, VMCreateParams{
		Name: "all", Description: "d", MemoryMiB: 2048, VCPUs: 2,
		Bootloader: "UEFI", CPUMode: "CUSTOM", CPUModel: "m", Time: "UTC",
		Cores: 2, Threads: 2, CPUSet: "0-1", NodeSet: "0", PinVCPUs: true,
		CPUTopology: true, HideFromMSR: true, MinMemoryMiB: 512,
		BootloaderOVMF: "OVMF_CODE.fd", SecureBoot: true, TPM: true,
		ArchType: "x86_64", MachineType: "q35", HyperV: true,
		ShutdownTimeout: 60, SuspendOnSnapshot: true,
		CommandLineArgs: "-x", UUID: "00000000-0000-0000-0000-000000000000",
	}); err != nil {
		t.Fatalf("VMCreate: %v", err)
	}
	if err := c.VMAttachDisk(ctx, 5, 200, DiskDevice{Zvol: "a/b", SizeMiB: 1, Bus: "VIRTIO", IOType: "NATIVE", LogicalSector: 512, PhysicalSector: 4096}); err != nil {
		t.Fatalf("VMAttachDisk: %v", err)
	}
	if err := c.VMAttachCdrom(ctx, 5, 100, "/mnt/a.iso"); err != nil {
		t.Fatalf("VMAttachCdrom: %v", err)
	}
	if err := c.VMAttachNic(ctx, 5, 300, NicDevice{Attach: "br0", Type: "E1000", MAC: "00:a0:98:12:34:56", TrustGuestRxFilters: true}); err != nil {
		t.Fatalf("VMAttachNic: %v", err)
	}
	// SPICE, because 25.10 refuses web access (and so a web port) on VNC.
	if err := c.VMAttachDisplay(ctx, 5, 400, DisplayDevice{Type: "SPICE", Password: "pw", Port: 5900, Bind: "0.0.0.0", Resolution: "1920x1080", WebPort: 5901, Wait: true}); err != nil {
		t.Fatalf("VMAttachDisplay: %v", err)
	}
	byType := map[string]map[string]any{}
	for _, d := range f.devices {
		byType[d["dtype"].(string)] = d
	}

	cases := []struct {
		label  string
		schema map[string]json.RawMessage
		sent   map[string]any
		skip   map[string]string
	}{
		{"vm.create", vm.Properties, f.vmCreates[0], map[string]string{}},
		{"DISK", devices["VMDiskDevice"].Properties, byType["DISK"], map[string]string{
			"path":   "the wizard always makes a new zvol; attaching an existing zvol or file is not built",
			"serial": "the middleware generates it, and 25.10 refuses a sent value",
		}},
		{"CDROM", devices["VMCDROMDevice"].Properties, byType["CDROM"], map[string]string{}},
		{"NIC", devices["VMNICDevice"].Properties, byType["NIC"], map[string]string{}},
		{"DISPLAY", devices["VMDisplayDevice"].Properties, byType["DISPLAY"], map[string]string{}},
	}
	for _, tc := range cases {
		uncovered, stale := missingFrom(tc.schema, tc.sent, tc.skip)
		if len(uncovered) > 0 {
			t.Errorf("%s: the middleware offers %v and the wizard neither sends nor skips them — add the field, or add a reviewed skip entry", tc.label, uncovered)
		}
		if len(stale) > 0 {
			t.Errorf("%s: skip entries %v no longer name a schema field — remove them", tc.label, stale)
		}
	}

	// List here, on purpose, each device type that the wizard cannot
	// make. Thus a new type causes a failure, not silence.
	notBuilt := map[string]string{
		"VMRAWDevice": "raw file disks are not built; the wizard makes zvol disks",
		"VMPCIDevice": "PCI passthrough needs host device selection that the wizard does not offer",
		"VMUSBDevice": "USB passthrough needs host device selection that the wizard does not offer",
	}
	built := map[string]bool{"VMDiskDevice": true, "VMCDROMDevice": true, "VMNICDevice": true, "VMDisplayDevice": true}
	var unknown []string
	for title := range devices {
		if _, skipped := notBuilt[title]; !built[title] && !skipped {
			unknown = append(unknown, title)
		}
	}
	sort.Strings(unknown)
	if len(unknown) > 0 {
		t.Errorf("the middleware offers device types %v that the wizard neither builds nor lists as not built", unknown)
	}
}

// TestVMCreateOmitsUnsetOptions checks the other half of the rule. A
// field that the operator did not change stays out of the payload. Thus
// the middleware default applies, and the wizard never sends an old one.
func TestVMCreateOmitsUnsetOptions(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()

	if _, err := c.VMCreate(context.Background(), VMCreateParams{
		Name: "plain", MemoryMiB: 512, VCPUs: 1, Bootloader: "UEFI", CPUMode: "HOST-PASSTHROUGH", Time: "LOCAL",
	}); err != nil {
		t.Fatalf("VMCreate: %v", err)
	}
	got := f.vmCreates[0]
	for _, name := range []string{
		"cores", "threads", "cpuset", "nodeset", "pin_vcpus", "enable_cpu_topology_extension",
		"hide_from_msr", "min_memory", "bootloader_ovmf", "enable_secure_boot", "trusted_platform_module",
		"arch_type", "machine_type", "hyperv_enlightenments", "shutdown_timeout", "suspend_on_snapshot",
		"command_line_args", "uuid", "cpu_model", "description", "video_model",
	} {
		if _, present := got[name]; present {
			t.Errorf("payload carries %q although the operator set nothing", name)
		}
	}
}

// TestVMCreateSendsSetOptions checks that each option reaches the wire
// under the middleware's own key and type.
func TestVMCreateSendsSetOptions(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()

	if _, err := c.VMCreate(context.Background(), VMCreateParams{
		Name: "tuned", MemoryMiB: 4096, VCPUs: 4, Bootloader: "UEFI", CPUMode: "HOST-PASSTHROUGH", Time: "LOCAL",
		Cores: 2, Threads: 2, CPUSet: "0-3", MinMemoryMiB: 1024, SecureBoot: true, TPM: true,
		MachineType: "q35", ShutdownTimeout: 120, VideoModel: "VIRTIO",
	}); err != nil {
		t.Fatalf("VMCreate: %v", err)
	}
	got := f.vmCreates[0]
	want := map[string]any{
		"cores": float64(2), "threads": float64(2), "cpuset": "0-3", "min_memory": float64(1024),
		"enable_secure_boot": true, "trusted_platform_module": true, "machine_type": "q35",
		"shutdown_timeout": float64(120), "video_model": "VIRTIO",
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("payload %q = %v, want %v", key, got[key], value)
		}
	}
}

// TestDeviceOptionsReachTheWire checks the optional device fields and
// the defaults that must not change:
//   - The web listener stays on for SPICE.
//   - The web listener is always off for VNC, because 25.10 refuses it.
//   - The client sends a sector size only if the operator picks one.
func TestDeviceOptionsReachTheWire(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()
	ctx := context.Background()

	if err := c.VMAttachDisk(ctx, 5, 200, DiskDevice{Zvol: "a/b", SizeMiB: 1, Bus: "VIRTIO"}); err != nil {
		t.Fatalf("VMAttachDisk: %v", err)
	}
	if err := c.VMAttachDisplay(ctx, 5, 400, DisplayDevice{Type: "SPICE", Password: "pw", Bind: "0.0.0.0"}); err != nil {
		t.Fatalf("VMAttachDisplay: %v", err)
	}
	if err := c.VMAttachDisplay(ctx, 5, 401, DisplayDevice{Type: "SPICE", Password: "pw", Bind: "127.0.0.1", NoWeb: true, Resolution: "1280x720", WebPort: 5950, Wait: true}); err != nil {
		t.Fatalf("VMAttachDisplay with options: %v", err)
	}
	if err := c.VMAttachDisplay(ctx, 5, 402, DisplayDevice{Type: "VNC", Password: "pw", Bind: "0.0.0.0", WebPort: 5951}); err != nil {
		t.Fatalf("VMAttachDisplay VNC: %v", err)
	}
	disk, plain, tuned, vnc := f.devices[0], f.devices[1], f.devices[2], f.devices[3]
	if vnc["web"] != false {
		t.Errorf("VNC display web = %v, want false; 25.10 refuses web access on VNC", vnc["web"])
	}
	if _, has := vnc["web_port"]; has {
		t.Errorf("VNC display carries a web port: %v", vnc)
	}
	for _, name := range []string{"iotype", "logical_sectorsize", "physical_sectorsize"} {
		if _, present := disk[name]; present {
			t.Errorf("disk payload carries %q although none was chosen", name)
		}
	}
	if plain["web"] != true {
		t.Errorf("SPICE display web = %v, want true by default", plain["web"])
	}
	if tuned["web"] != false || tuned["resolution"] != "1280x720" || tuned["wait"] != true || tuned["bind"] != "127.0.0.1" {
		t.Errorf("display options = %v", tuned)
	}
	// A web port without web access means nothing, so do not send it.
	if _, has := tuned["web_port"]; has {
		t.Errorf("display with web off carries a web port: %v", tuned)
	}
}
