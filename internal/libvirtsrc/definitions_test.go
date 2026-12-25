package libvirtsrc

import (
	"testing"

	"github.com/digitalocean/go-libvirt"

	"pademelon/internal/model"
)

const testUUID = "6f1c0e0a-0000-4000-8000-000000000003"

var testUUIDBytes = libvirt.UUID{0x6f, 0x1c, 0x0e, 0x0a, 0, 0, 0x40, 0, 0x80, 0, 0, 0, 0, 0, 0, 0x03}

func TestUUIDNamed(t *testing.T) {
	if !uuidNamed(libvirt.Domain{Name: testUUID, UUID: testUUIDBytes}) {
		t.Error("a TrueNAS 27 domain name must count as a UUID name")
	}
	if uuidNamed(libvirt.Domain{Name: "3_alpine", UUID: testUUIDBytes}) {
		t.Error("a TrueNAS 25 domain name is not a UUID name")
	}
}

func TestParseDomainTitle(t *testing.T) {
	dx := parseDomainXML("<domain><name>" + testUUID + "</name><title>alpine</title></domain>")
	if dx.Title != "alpine" {
		t.Errorf("title = %q", dx.Title)
	}
}

func TestMergeDefinitions(t *testing.T) {
	disk := func(src string) []model.Disk { return []model.Disk{{Dev: "vda", Source: src}} }
	defs := []model.VM{
		{ID: 3, Name: "alpine", UUID: testUUID, LibvirtName: testUUID, VCPUs: 4, Disks: disk("/dev/zvol/tank/new")},
		{ID: 1, Name: "windows", UUID: "aaaa", LibvirtName: "aaaa", VCPUs: 2, Disks: disk("/dev/zvol/tank/win")},
	}
	row := func(state string) []model.VM {
		return []model.VM{{Domain: "alpine", Name: "alpine", LibvirtName: testUUID, State: state, VCPUs: 1, Disks: disk("/dev/zvol/tank/old")}}
	}

	// A stopped VM gets its configuration from TrueNAS. A VM without a
	// domain gets a stopped row.
	got := mergeDefinitions(row(stateStopped), defs)
	if len(got) != 2 {
		t.Fatalf("rows = %+v, want 2", got)
	}
	win, alpine := got[0], got[1]
	if win.Domain != "1_windows" || win.State != stateStopped || !win.Undefined || win.Interfaces == nil {
		t.Errorf("VM without a domain = %+v", win)
	}
	if alpine.Domain != "3_alpine" || alpine.ID != 3 || alpine.Undefined || alpine.VCPUs != 4 || alpine.Disks[0].Source != "/dev/zvol/tank/new" {
		t.Errorf("stopped VM = %+v", alpine)
	}

	// A running VM keeps the data of its live domain.
	got = mergeDefinitions(row("running"), defs)
	if alpine = got[1]; alpine.Domain != "3_alpine" || alpine.VCPUs != 1 || alpine.Disks[0].Source != "/dev/zvol/tank/old" {
		t.Errorf("running VM = %+v", alpine)
	}

	// Without a list, nothing changes.
	if got = mergeDefinitions(row("running"), nil); len(got) != 1 || got[0].Domain != "alpine" {
		t.Errorf("no definitions: %+v", got)
	}
}
