package libvirtsrc

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/digitalocean/go-libvirt"

	"pademelon/internal/model"
)

// Before TrueNAS 27, the name of a domain is "<vm_id>_<vm_name>", and
// TrueNAS defines a domain for each VM. From TrueNAS 27, the name is the
// UUID of the VM, the VM name is in <title>, and TrueNAS defines a domain
// only when the VM starts.

// uuidNamed tells if the name of the domain is its own UUID.
func uuidNamed(d libvirt.Domain) bool {
	return plainUUID(d.Name) == hex.EncodeToString(d.UUID[:])
}

// plainUUID removes the differences in the text form of a UUID.
func plainUUID(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "-", ""))
}

// mergeDefinitions adds the VM list of the middleware to the rows from
// libvirt. A row gets the TrueNAS id and name, and the key
// "<vm_id>_<vm_name>". A stopped VM gets its configuration from the list,
// because TrueNAS writes the domain again only at the next start. A VM
// without a domain gets a stopped row. With an empty list, the rows do not
// change.
func mergeDefinitions(rows, defs []model.VM) []model.VM {
	if len(defs) == 0 {
		return rows
	}
	byUUID := make(map[string]model.VM, len(defs))
	for _, def := range defs {
		byUUID[plainUUID(def.UUID)] = def
	}
	listed := map[string]bool{}
	for i := range rows {
		row := &rows[i]
		key := plainUUID(row.LibvirtName)
		def, ok := byUUID[key]
		if !ok {
			continue
		}
		listed[key] = true
		row.ID, row.Name, row.Domain = def.ID, def.Name, vmKey(def)
		if row.State == stateStopped || row.State == stateCrashed {
			row.VCPUs, row.MemTotalKiB = def.VCPUs, def.MemTotalKiB
			row.Disks, row.Nics, row.Display = def.Disks, def.Nics, def.Display
		}
	}
	for _, def := range defs {
		if listed[plainUUID(def.UUID)] {
			continue
		}
		row := def
		row.Domain = vmKey(def)
		row.State = stateStopped
		row.Undefined = true
		row.Agent = model.AgentAbsent
		row.Interfaces = []model.Iface{}
		row.Filesystems = []model.Filesystem{}
		row.Updated = time.Now()
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(a, b int) bool { return rows[a].ID < rows[b].ID })
	return rows
}

// vmKey is the key of a VM in Pademelon, the same on each release.
func vmKey(vm model.VM) string {
	return fmt.Sprintf("%d_%s", vm.ID, vm.Name)
}
