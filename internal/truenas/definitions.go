package truenas

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"pademelon/internal/model"
)

// TrueNAS 27 changed the libvirt domains. The name of a domain is the
// UUID of the VM, and TrueNAS defines a domain only when the VM starts.
// Thus libvirt does not list a VM that did not start, and the definition
// of a stopped VM can be old. The poller uses the VM list of the
// middleware to repair both. Older releases do not need it.

// firstDefinitionsMajor is the first release that needs the VM list.
// The betas of TrueNAS 27 had the number 26.
const firstDefinitionsMajor = 26

var versionRE = regexp.MustCompile(`(\d+)\.\d+`)

// definesOnStart tells if a release defines a domain only at VM start.
// An unknown version gives false.
func definesOnStart(version string) bool {
	m := versionRE.FindStringSubmatch(version)
	if m == nil {
		return false
	}
	major, err := strconv.Atoi(m[1])
	return err == nil && major >= firstDefinitionsMajor
}

// firstVideoChoiceMajor is the first release with a video card for each
// VM. The betas with the number 26 did not have it.
const firstVideoChoiceMajor = 27

// VideoModels lists the video cards that the TrueNAS release with this
// version lets you choose for a VM. TrueNAS 27 added the choice. The
// first entry is the one that TrueNAS uses when you choose none. On an
// older release the result is empty.
func VideoModels(version string) []string {
	m := versionRE.FindStringSubmatch(version)
	if m == nil {
		return []string{}
	}
	if major, err := strconv.Atoi(m[1]); err != nil || major < firstVideoChoiceMajor {
		return []string{}
	}
	return []string{"VGA", "QXL", "VIRTIO"}
}

// Definitions gives each VM as the middleware stores it, for TrueNAS 27
// and later. On an older release the result is nil. After a failed read,
// the result is the last good list, so that the rows do not change their
// names during a short outage.
func (c *Client) Definitions() []model.VM {
	if !definesOnStart(c.Status().Version) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout())
	defer cancel()
	defs, err := c.readDefinitions(ctx)

	c.defsMu.Lock()
	defer c.defsMu.Unlock()
	if err != nil {
		// Log the first failure only. The poller calls this each interval.
		if !c.defsFailed {
			c.log.Warn("cannot read the VM list from TrueNAS; a VM that did not start does not show", "err", err)
		}
		c.defsFailed = true
		return c.defs
	}
	c.defsFailed = false
	c.defs = defs
	return defs
}

func (c *Client) readDefinitions(ctx context.Context) ([]model.VM, error) {
	res, err := c.Call(ctx, "vm.query")
	if err != nil {
		return nil, err
	}
	var items []struct {
		ID      int        `json:"id"`
		UUID    string     `json:"uuid"`
		Name    string     `json:"name"`
		VCPUs   int        `json:"vcpus"`
		Cores   int        `json:"cores"`
		Threads int        `json:"threads"`
		Memory  int        `json:"memory"` // MiB
		Devices []VMDevice `json:"devices"`
	}
	if err := json.Unmarshal(res, &items); err != nil {
		return nil, fmt.Errorf("decode vm query: %w", err)
	}
	out := make([]model.VM, 0, len(items))
	for _, it := range items {
		vm := model.VM{
			ID:          it.ID,
			Name:        it.Name,
			UUID:        it.UUID,
			LibvirtName: it.UUID,
			VCPUs:       max(it.VCPUs, 1) * max(it.Cores, 1) * max(it.Threads, 1),
			MemTotalKiB: uint64(max(it.Memory, 0)) * 1024,
		}
		vm.Disks, vm.Nics, vm.Display = deviceShapes(it.Devices)
		out = append(out, vm)
	}
	return out, nil
}

// deviceShapes turns the device rows of a VM into the shapes that the
// poller reads from a domain XML. The disk names follow the order that
// TrueNAS uses when it writes the XML: "vd" for virtio, and "sd" for
// AHCI, where a CD-ROM also takes a letter.
func deviceShapes(devices []VMDevice) ([]model.Disk, []model.Nic, *model.Display) {
	sorted := append([]VMDevice(nil), devices...)
	sort.SliceStable(sorted, func(a, b int) bool {
		if sorted[a].Order != sorted[b].Order {
			return sorted[a].Order < sorted[b].Order
		}
		return sorted[a].ID < sorted[b].ID
	})

	disks := []model.Disk{}
	nics := []model.Nic{}
	var vnc, spice *model.Display
	virtio, sata := 0, 0
	for _, d := range sorted {
		text := func(key string) string {
			s, _ := d.Attributes[key].(string)
			return s
		}
		switch d.Dtype {
		case "DISK", "RAW":
			disk := model.Disk{Source: text("path"), Format: "raw", Discard: "unmap"}
			if text("type") == "VIRTIO" {
				disk.Bus, disk.Dev = "virtio", "vd"+diskLetters(virtio)
				virtio++
			} else {
				disk.Bus, disk.Dev = "sata", "sd"+diskLetters(sata)
				sata++
			}
			disks = append(disks, disk)
		case "CDROM":
			sata++
		case "NIC":
			nic := model.Nic{MAC: strings.ToLower(text("mac"))}
			if attach := text("nic_attach"); strings.HasPrefix(attach, "br") {
				nic.Bridge = attach
			}
			nics = append(nics, nic)
		case "DISPLAY":
			shown := &model.Display{Protocol: strings.ToLower(text("type")), Listen: text("bind")}
			if port, ok := d.Attributes["port"].(float64); ok {
				shown.Port = strconv.Itoa(int(port))
			}
			switch {
			case shown.Protocol == "vnc" && vnc == nil:
				vnc = shown
			case shown.Protocol == "spice" && spice == nil:
				spice = shown
			}
		}
	}
	// The browser console uses only VNC.
	if vnc != nil {
		return disks, nics, vnc
	}
	return disks, nics, spice
}

// diskLetters gives the letters of disk number n: a to z, then aa.
func diskLetters(n int) string {
	if n < 26 {
		return string(rune('a' + n))
	}
	return diskLetters(n/26-1) + diskLetters(n%26)
}
