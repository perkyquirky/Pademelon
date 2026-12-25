package truenas

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

// TrueNAS 27 sends no snapshot property unless the query asks for it.
func TestSnapshotsAsksForTheProperties(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()
	if _, err := c.Snapshots(context.Background(), "tank/vms/a"); err != nil {
		t.Fatalf("Snapshots: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	want := `{"extra":{"properties":["creation","used","referenced"]}}`
	if len(f.snapshotOpts) != 1 || f.snapshotOpts[0] != want {
		t.Errorf("query options = %v, want %s", f.snapshotOpts, want)
	}
}

// TrueNAS 27 groups the NIC choices under "BRIDGE" and "MACVLAN".
func TestNicAttachChoicesGrouped(t *testing.T) {
	f := newFake(t, false)
	f.nicChoices = json.RawMessage(`{"BRIDGE": ["br0"], "MACVLAN": ["enp5s0", "bond0"]}`)
	c, cancel := connectFake(t, f)
	defer cancel()
	got, err := c.NicAttachChoices(context.Background())
	if err != nil {
		t.Fatalf("NicAttachChoices: %v", err)
	}
	if want := []string{"bond0", "br0", "enp5s0"}; !reflect.DeepEqual(got, want) {
		t.Errorf("choices = %v, want %v", got, want)
	}
}

func TestColonMAC(t *testing.T) {
	for in, want := range map[string]string{
		"00:A0:98:1B:2C:3D": "00:a0:98:1b:2c:3d",
		"00-a0-98-1b-2c-3d": "00:a0:98:1b:2c:3d",
		"00a0981b2c3d":      "00:a0:98:1b:2c:3d",
		"not a mac":         "not a mac",
	} {
		if got := colonMAC(in); got != want {
			t.Errorf("colonMAC(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDefinesOnStart(t *testing.T) {
	for version, want := range map[string]bool{
		"25.04.2":               false,
		"TrueNAS-SCALE-25.10.5": false,
		"26.0.0-BETA.1":         true,
		"27.0.1":                true,
		"TrueNAS-27.0.0":        true,
		"":                      false,
	} {
		if got := definesOnStart(version); got != want {
			t.Errorf("definesOnStart(%q) = %v, want %v", version, got, want)
		}
	}
}

func TestDefinitions(t *testing.T) {
	rows := []map[string]any{{
		"id": 3, "uuid": "6f1c0e0a-0000-4000-8000-000000000003", "name": "alpine",
		"vcpus": 2, "cores": 2, "threads": 1, "memory": 512,
		"status": map[string]any{"state": "STOPPED"},
		"devices": []any{
			map[string]any{"id": 4, "order": 1004, "attributes": map[string]any{"dtype": "DISPLAY", "type": "VNC", "port": 5900, "bind": "0.0.0.0"}},
			map[string]any{"id": 1, "order": 1000, "attributes": map[string]any{"dtype": "CDROM", "path": "/mnt/tank/a.iso"}},
			map[string]any{"id": 2, "order": 1001, "attributes": map[string]any{"dtype": "DISK", "type": "AHCI", "path": "/dev/zvol/tank/a"}},
			map[string]any{"id": 3, "order": 1002, "attributes": map[string]any{"dtype": "DISK", "type": "VIRTIO", "path": "/dev/zvol/tank/b"}},
			map[string]any{"id": 5, "order": 1005, "attributes": map[string]any{"dtype": "NIC", "nic_attach": "br0", "mac": "00:A0:98:1B:2C:3D"}},
		},
	}}

	old := newFake(t, false)
	old.vmRows = rows
	c, cancel := connectFake(t, old)
	defer cancel()
	if got := c.Definitions(); got != nil {
		t.Errorf("25.10: definitions = %+v, want nil", got)
	}

	f := newFake(t, false)
	f.version = "27.0.1"
	f.vmRows = rows
	c27, cancel27 := connectFake(t, f)
	defer cancel27()
	got := c27.Definitions()
	if len(got) != 1 {
		t.Fatalf("definitions = %+v, want one VM", got)
	}
	vm := got[0]
	if vm.ID != 3 || vm.Name != "alpine" || vm.VCPUs != 4 || vm.MemTotalKiB != 512*1024 || vm.LibvirtName != vm.UUID {
		t.Errorf("vm = %+v", vm)
	}
	// The CD-ROM takes "sda", so the AHCI disk is "sdb".
	if len(vm.Disks) != 2 || vm.Disks[0].Dev != "sdb" || vm.Disks[1].Dev != "vda" || vm.Disks[0].Source != "/dev/zvol/tank/a" {
		t.Errorf("disks = %+v", vm.Disks)
	}
	if len(vm.Nics) != 1 || vm.Nics[0].Bridge != "br0" || vm.Nics[0].MAC != "00:a0:98:1b:2c:3d" {
		t.Errorf("nics = %+v", vm.Nics)
	}
	if vm.Display == nil || vm.Display.Protocol != "vnc" || vm.Display.Port != "5900" {
		t.Errorf("display = %+v", vm.Display)
	}
}
