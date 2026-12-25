package truenas

// vm.go uses the vm.* methods of the middleware. The wizard reads the
// VMs, the bridge choices and the ISO files in the image location. The
// jobs write: they create VMs, attach devices and clone. The API docs and
// the official MCP reference set the shapes, and the tests keep them.
// The code handles two 25.10 quirks on purpose: a display needs a
// password, and the NIC attach choices come as a dict, not a list.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// VMState is the run state of a VM, for example RUNNING or STOPPED.
// Older releases send it as a plain string. TrueNAS 25.10 sends an
// object with the fields state, pid and domain_state. UnmarshalJSON
// accepts both shapes and keeps only the state text.
type VMState string

// UnmarshalJSON reads the string shape or the object shape.
func (v *VMState) UnmarshalJSON(b []byte) error {
	var text string
	if err := json.Unmarshal(b, &text); err == nil {
		*v = VMState(text)
		return nil
	}
	var obj struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(b, &obj); err != nil {
		*v = ""
		return nil // a null or an unknown shape is not worth a failed load
	}
	*v = VMState(obj.State)
	return nil
}

// VMRow is one entry of vm.query. The clone list and the name check
// of the wizard need only these three fields.
type VMRow struct {
	ID     int     `json:"id"`
	Name   string  `json:"name"`
	Status VMState `json:"status"`
	// Disks are the zvols of the DISK devices, without the /dev/zvol/
	// prefix, in device order. The clone dialog names the new disks
	// from them.
	Disks []string `json:"disks"`
}

// VMCreateParams is what the wizard sends to vm.create. A zero value
// leaves the field out, so the middleware default applies. A flag is
// the one exception: the client sends a flag only when it is true,
// because every flag is false by default on 25.10.
type VMCreateParams struct {
	Name        string
	Description string
	MemoryMiB   int
	VCPUs       int
	Bootloader  string // UEFI or UEFI_CSM
	CPUMode     string // CUSTOM, HOST-MODEL or HOST-PASSTHROUGH
	CPUModel    string // empty lets the hypervisor pick
	VideoModel  string // VGA, QXL or VIRTIO; empty lets TrueNAS pick
	Time        string // LOCAL or UTC

	Cores             int
	Threads           int
	CPUSet            string
	NodeSet           string
	PinVCPUs          bool
	CPUTopology       bool // enable_cpu_topology_extension
	HideFromMSR       bool
	MinMemoryMiB      int // turns memory ballooning on
	BootloaderOVMF    string
	SecureBoot        bool
	TPM               bool
	ArchType          string
	MachineType       string
	HyperV            bool // hyperv_enlightenments
	ShutdownTimeout   int  // seconds
	SuspendOnSnapshot bool
	CommandLineArgs   string
	UUID              string
}

// DiskDevice is a disk on a new zvol. The wizard makes only new
// zvols, so the shape allows only that. Zvol is the full dataset
// path ("tank/vms/disk1"). The middleware makes the serial, and it
// refuses a serial from the client. The client leaves out a zero
// tuning field, so the middleware default applies.
type DiskDevice struct {
	Zvol           string
	SizeMiB        uint64
	Bus            string // VIRTIO or AHCI
	IOType         string // THREADS, NATIVE or IO_URING
	LogicalSector  int    // 512 or 4096
	PhysicalSector int    // 512 or 4096; needs LogicalSector
}

// NicDevice attaches to a host bridge. Attach is the value the nic
// choices call returned. The middleware generates the MAC unless
// MAC is set.
type NicDevice struct {
	Attach              string
	Type                string // VIRTIO or E1000
	MAC                 string
	TrustGuestRxFilters bool
}

// DisplayDevice is the console. The client always sends Bind. The
// middleware default is 127.0.0.1, and no other machine on the LAN can
// reach a console there. The wizard must not use that default. NoWeb
// turns the TrueNAS web listener off for a SPICE device. A VNC device
// never gets one: see VMAttachDisplay.
type DisplayDevice struct {
	Type       string // VNC or SPICE
	Password   string // 25.10 requires a non-blank one
	Port       int    // 0 lets the middleware pick
	Bind       string
	Resolution string // empty keeps the middleware default
	WebPort    int    // 0 lets the middleware pick
	Wait       bool
	NoWeb      bool
}

// VMs lists the middleware's VMs: the wizard's clone source list.
func (c *Client) VMs(ctx context.Context) ([]VMRow, error) {
	res, err := c.Call(ctx, "vm.query")
	if err != nil {
		return nil, err
	}
	var items []struct {
		ID      int        `json:"id"`
		Name    string     `json:"name"`
		Status  VMState    `json:"status"`
		Devices []VMDevice `json:"devices"`
	}
	if err := json.Unmarshal(res, &items); err != nil {
		return nil, fmt.Errorf("decode vm query: %w", err)
	}
	out := make([]VMRow, 0, len(items))
	for _, it := range items {
		row := VMRow{ID: it.ID, Name: it.Name, Status: it.Status, Disks: []string{}}
		sort.SliceStable(it.Devices, func(a, b int) bool { return it.Devices[a].Order < it.Devices[b].Order })
		for _, d := range it.Devices {
			if path, _ := d.Attributes["path"].(string); d.Dtype == "DISK" && strings.HasPrefix(path, "/dev/zvol/") {
				row.Disks = append(row.Disks, strings.TrimPrefix(path, "/dev/zvol/"))
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// VMInstance is the configuration of one VM that you can edit, as
// vm.get_instance reports it. It has only the fields that the edit
// dialog shows. The json tags use the snake_case of the middleware,
// because this struct decodes the reply of the middleware. The web
// layer encodes again what it serves to the page.
type VMInstance struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MemoryMiB   int    `json:"memory"`
	VCPUs       int    `json:"vcpus"`
	Bootloader  string `json:"bootloader"`
	CPUMode     string `json:"cpu_mode"`
	CPUModel    string `json:"cpu_model"`
	// VideoModel is empty before TrueNAS 27, which has no choice.
	VideoModel string  `json:"video_model"`
	Time       string  `json:"time"`
	Autostart  bool    `json:"autostart"`
	Status     VMState `json:"status"`

	// The fields below are editable through vm.update on 25.10. A null
	// from the middleware decodes to the zero value.
	Cores             int    `json:"cores"`
	Threads           int    `json:"threads"`
	CPUSet            string `json:"cpuset"`
	NodeSet           string `json:"nodeset"`
	PinVCPUs          bool   `json:"pin_vcpus"`
	CPUTopology       bool   `json:"enable_cpu_topology_extension"`
	HideFromMSR       bool   `json:"hide_from_msr"`
	MinMemoryMiB      int    `json:"min_memory"`
	TPM               bool   `json:"trusted_platform_module"`
	MachineType       string `json:"machine_type"`
	ArchType          string `json:"arch_type"`
	HyperV            bool   `json:"hyperv_enlightenments"`
	ShutdownTimeout   int    `json:"shutdown_timeout"`
	SuspendOnSnapshot bool   `json:"suspend_on_snapshot"`
	CommandLineArgs   string `json:"command_line_args"`

	// Read only: vm.update does not accept these on 25.10.
	BootloaderOVMF string `json:"bootloader_ovmf"`
	SecureBoot     bool   `json:"enable_secure_boot"`
}

// VMDevice is one row of vm.device.query. Attributes stays the open
// map of the middleware, with a different shape for each type. A
// struct for each dtype would claim a shape that the schema does not
// give. The dtype field tells what the map holds.
type VMDevice struct {
	ID         int            `json:"id"`
	Order      int            `json:"order"`
	Dtype      string         `json:"dtype"`
	Attributes map[string]any `json:"attributes"`
}

// UnmarshalJSON accepts both device shapes. Older releases put dtype at
// the top of the row. TrueNAS 25.10 puts it inside attributes, and a
// struct tag alone leaves Dtype empty on that shape.
func (d *VMDevice) UnmarshalJSON(b []byte) error {
	var raw struct {
		ID         int            `json:"id"`
		Order      int            `json:"order"`
		Dtype      string         `json:"dtype"`
		Attributes map[string]any `json:"attributes"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if raw.Dtype == "" {
		raw.Dtype, _ = raw.Attributes["dtype"].(string)
	}
	*d = VMDevice{ID: raw.ID, Order: raw.Order, Dtype: raw.Dtype, Attributes: raw.Attributes}
	return nil
}

// VMGet fetches one VM's editable config.
func (c *Client) VMGet(ctx context.Context, id int) (VMInstance, error) {
	res, err := c.Call(ctx, "vm.get_instance", id)
	if err != nil {
		return VMInstance{}, err
	}
	var inst VMInstance
	if err := json.Unmarshal(res, &inst); err != nil {
		return VMInstance{}, fmt.Errorf("decode vm.get_instance: %w", err)
	}
	if inst.ID == 0 {
		return VMInstance{}, fmt.Errorf("vm.get_instance for id %d sent no id back", id)
	}
	return inst, nil
}

// VMDevices lists one VM's devices, filtered server-side to that
// VM. The reply is also the submit-time id guard for the device
// routes: a device id the list does not carry is not reachable.
func (c *Client) VMDevices(ctx context.Context, id int) ([]VMDevice, error) {
	res, err := c.Call(ctx, "vm.device.query", [][]any{{"vm", "=", id}})
	if err != nil {
		return nil, err
	}
	var items []VMDevice
	if err := json.Unmarshal(res, &items); err != nil {
		return nil, fmt.Errorf("decode vm.device.query: %w", err)
	}
	return items, nil
}

// HasDevice tells if deviceID belongs to vmID. A device update or
// delete uses this guard. Thus a false id from a browser cannot reach
// the device of another VM.
func (c *Client) HasDevice(ctx context.Context, vmID, deviceID int) (bool, error) {
	devices, err := c.VMDevices(ctx, vmID)
	if err != nil {
		return false, err
	}
	for _, d := range devices {
		if d.ID == deviceID {
			return true, nil
		}
	}
	return false, nil
}

// VMUpdateFields applies a change to the configuration. The field
// map follows the open schema of the middleware. The caller decides
// what changes, and the middleware checks every value against the
// live state of the host.
func (c *Client) VMUpdateFields(ctx context.Context, id int, fields map[string]any) error {
	if _, err := c.Call(ctx, "vm.update", id, fields); err != nil {
		return fmt.Errorf("update vm id %d: %w", id, err)
	}
	return nil
}

// VMUpdateDevice changes part of a device: the order, the
// attributes, or both. The middleware merges them with the stored
// values. The middleware refuses attribute changes to a running VM
// without force. That refusal is the correct answer, so the client
// does not send force.
func (c *Client) VMUpdateDevice(ctx context.Context, id int, fields map[string]any) error {
	if _, err := c.Call(ctx, "vm.device.update", id, fields); err != nil {
		return fmt.Errorf("update device id %d: %w", id, err)
	}
	return nil
}

// VMDeleteDevice removes one device. The caller sets the flags. zvol
// destroys the disk volume, and raw_file deletes a raw image. Both are
// false by default, so a plain remove never destroys data. The
// middleware refuses while the VM runs, also with force. The option is
// "zvol" here. vm.delete uses "zvols", and 25.10 refuses that spelling
// on vm.device.delete.
func (c *Client) VMDeleteDevice(ctx context.Context, id int, zvol, rawFile, force bool) error {
	_, err := c.Call(ctx, "vm.device.delete", id, map[string]any{
		"zvol":     zvol,
		"raw_file": rawFile,
		"force":    force,
	})
	if err != nil {
		return fmt.Errorf("delete device id %d: %w", id, err)
	}
	return nil
}

// VMCreate makes the VM row and returns the new id. The call always
// sends two flags that the live tests found necessary:
//   - No automatic display device: the wizard attaches its own.
//   - No autostart: a VM with missing devices must never start at the
//     next host boot. A separate update turns autostart on after every
//     device attaches.
func (c *Client) VMCreate(ctx context.Context, p VMCreateParams) (int, error) {
	req := map[string]any{
		"name":                  p.Name,
		"memory":                p.MemoryMiB,
		"vcpus":                 p.VCPUs,
		"bootloader":            p.Bootloader,
		"cpu_mode":              p.CPUMode,
		"time":                  p.Time,
		"ensure_display_device": false,
		"autostart":             false,
	}
	if p.Description != "" {
		req["description"] = p.Description
	}
	if p.CPUModel != "" {
		req["cpu_model"] = p.CPUModel
	}
	// One table per value type keeps the optional fields in one place:
	// a field the wizard gained is one more row, not another branch.
	for key, value := range map[string]int{
		"cores":            p.Cores,
		"threads":          p.Threads,
		"min_memory":       p.MinMemoryMiB,
		"shutdown_timeout": p.ShutdownTimeout,
	} {
		if value > 0 {
			req[key] = value
		}
	}
	for key, value := range map[string]string{
		"cpuset":            p.CPUSet,
		"nodeset":           p.NodeSet,
		"bootloader_ovmf":   p.BootloaderOVMF,
		"arch_type":         p.ArchType,
		"machine_type":      p.MachineType,
		"uuid":              p.UUID,
		"command_line_args": p.CommandLineArgs,
		"video_model":       p.VideoModel,
	} {
		if value != "" {
			req[key] = value
		}
	}
	for key, on := range map[string]bool{
		"pin_vcpus":                     p.PinVCPUs,
		"enable_cpu_topology_extension": p.CPUTopology,
		"hide_from_msr":                 p.HideFromMSR,
		"enable_secure_boot":            p.SecureBoot,
		"trusted_platform_module":       p.TPM,
		"hyperv_enlightenments":         p.HyperV,
		"suspend_on_snapshot":           p.SuspendOnSnapshot,
	} {
		if on {
			req[key] = true
		}
	}
	res, err := c.Call(ctx, "vm.create", req)
	if err != nil {
		return 0, err
	}
	var r struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return 0, fmt.Errorf("decode vm.create result: %w (%.120s)", err, res)
	}
	if r.ID == 0 {
		return 0, fmt.Errorf("vm.create succeeded but the middleware sent no id")
	}
	return r.ID, nil
}

// VMClone copies VM id under a new name: the configuration, the devices
// and the zvol contents. It uses the middleware's own clone verb, which
// the clone button of the TrueNAS UI also uses. The middleware names
// each new zvol <source zvol>_<name>. vm.clone does not give the id of
// the new VM, so VMClone finds it by name and returns it.
func (c *Client) VMClone(ctx context.Context, id int, name string) (int, error) {
	res, err := c.Call(ctx, "vm.clone", id, name)
	if err != nil {
		return 0, err
	}
	var ok bool
	if err := json.Unmarshal(res, &ok); err != nil || !ok {
		return 0, fmt.Errorf("vm.clone for %q did not confirm success (%.120s)", name, res)
	}
	res, err = c.Call(ctx, "vm.query", [][]any{{"name", "=", name}})
	if err != nil {
		return 0, fmt.Errorf("cloned %q, but cannot find it: %w", name, err)
	}
	var rows []struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(res, &rows); err != nil || len(rows) != 1 {
		return 0, fmt.Errorf("cloned %q, but vm.query did not give one VM with that name (%.120s)", name, res)
	}
	return rows[0].ID, nil
}

// VMDelete removes the VM row. The caller sets zvols. True also
// destroys the disk volumes. The rollback of the provision job sends
// false: it keeps a zvol that it made, names it, and never destroys
// it silently.
func (c *Client) VMDelete(ctx context.Context, id int, zvols bool) error {
	_, err := c.Call(ctx, "vm.delete", id, map[string]any{"zvols": zvols, "force": false})
	if err != nil {
		return fmt.Errorf("delete vm id %d: %w", id, err)
	}
	return nil
}

// VMStart starts a VM through the middleware. Before TrueNAS starts the
// VM, it writes the libvirt domain from its own device list. Thus the
// devices added or changed after the last start work. A libvirt start
// skips that step and boots the old definition. The call sends only the
// id, so the middleware defaults apply. Some releases answer with a job
// id; the client then waits for that job.
func (c *Client) VMStart(ctx context.Context, id int) error {
	res, err := c.Call(ctx, "vm.start", id)
	if err != nil {
		return fmt.Errorf("start vm id %d: %w", id, err)
	}
	if job, ok := jobID(res); ok {
		if err := c.WaitJob(ctx, job, time.Second); err != nil {
			return fmt.Errorf("start vm id %d: %w", id, err)
		}
	}
	return nil
}

// VMSetAutostart is the second half of a create with autostart. The job
// calls it only after every device attaches. Thus a VM whose create
// failed never starts at the next host boot.
func (c *Client) VMSetAutostart(ctx context.Context, id int, on bool) error {
	_, err := c.Call(ctx, "vm.update", id, map[string]any{"autostart": on})
	if err != nil {
		return fmt.Errorf("set autostart on vm id %d: %w", id, err)
	}
	return nil
}

// attachDevice is the one wire shape every device create shares:
// the vm id, the boot order, and the type-specific attributes.
func (c *Client) attachDevice(ctx context.Context, vmID, order int, attrs map[string]any) error {
	_, err := c.Call(ctx, "vm.device.create", map[string]any{
		"vm":         vmID,
		"order":      order,
		"attributes": attrs,
	})
	if err != nil {
		return fmt.Errorf("attach %s: %w", attrs["dtype"], err)
	}
	return nil
}

// VMAttachDisk provisions a new zvol and attaches it. Size goes as
// bytes because that is what zvol_volsize takes. The serial stays with
// the middleware, which generates it.
func (c *Client) VMAttachDisk(ctx context.Context, vmID, order int, d DiskDevice) error {
	attrs := map[string]any{
		"dtype":        "DISK",
		"type":         d.Bus,
		"create_zvol":  true,
		"zvol_name":    d.Zvol,
		"zvol_volsize": d.SizeMiB * 1024 * 1024,
	}
	if d.IOType != "" {
		attrs["iotype"] = d.IOType
	}
	if d.LogicalSector > 0 {
		attrs["logical_sectorsize"] = d.LogicalSector
	}
	if d.PhysicalSector > 0 {
		attrs["physical_sectorsize"] = d.PhysicalSector
	}
	return c.attachDevice(ctx, vmID, order, attrs)
}

// VMAttachCdrom attaches an installer ISO. The middleware checks that
// the libvirt user can read the file. The wizard cannot do that check
// earlier, so a bad ACL shows here, by design.
func (c *Client) VMAttachCdrom(ctx context.Context, vmID, order int, path string) error {
	return c.attachDevice(ctx, vmID, order, map[string]any{
		"dtype": "CDROM",
		"path":  path,
	})
}

// VMAttachNic attaches the guest NIC to a host bridge.
func (c *Client) VMAttachNic(ctx context.Context, vmID, order int, d NicDevice) error {
	attrs := map[string]any{
		"dtype":      "NIC",
		"type":       d.Type,
		"nic_attach": d.Attach,
	}
	if d.MAC != "" {
		attrs["mac"] = colonMAC(d.MAC)
	}
	if d.TrustGuestRxFilters {
		attrs["trust_guest_rx_filters"] = true
	}
	return c.attachDevice(ctx, vmID, order, attrs)
}

// bareMACRE matches six hex pairs with ":", "-" or no separator.
var bareMACRE = regexp.MustCompile(`^([0-9A-Fa-f]{2}[:-]?){5}[0-9A-Fa-f]{2}$`)

// colonMAC writes a MAC address with colons. TrueNAS 27 refuses the
// other forms. A value that is not a MAC address stays as it is, and
// the middleware refuses it.
func colonMAC(mac string) string {
	if !bareMACRE.MatchString(mac) {
		return mac
	}
	hex := strings.NewReplacer(":", "", "-", "").Replace(mac)
	pairs := make([]string, 0, 6)
	for i := 0; i < len(hex); i += 2 {
		pairs = append(pairs, hex[i:i+2])
	}
	return strings.ToLower(strings.Join(pairs, ":"))
}

// VMAttachDisplay attaches the console. The client always sends web, so
// a new middleware default cannot change the device. TrueNAS 25.10
// refuses web access on a VNC device ("please use SPICE instead"). Thus a
// VNC device always gets web false and no web port. The browser console
// for VNC goes through Pademelon's own proxy.
func (c *Client) VMAttachDisplay(ctx context.Context, vmID, order int, d DisplayDevice) error {
	web := !d.NoWeb && !strings.EqualFold(d.Type, "VNC")
	attrs := map[string]any{
		"dtype":    "DISPLAY",
		"type":     d.Type,
		"password": d.Password,
		"bind":     d.Bind,
		"web":      web,
	}
	if d.Port > 0 {
		attrs["port"] = d.Port
	}
	if d.Resolution != "" {
		attrs["resolution"] = d.Resolution
	}
	if web && d.WebPort > 0 {
		attrs["web_port"] = d.WebPort
	}
	if d.Wait {
		attrs["wait"] = true
	}
	return c.attachDevice(ctx, vmID, order, attrs)
}

// NicAttachChoices lists what a NIC can attach to. 25.10 answers with
// a dict, with one key for each interface. TrueNAS 27 answers with two
// lists of interfaces, under "BRIDGE" and "MACVLAN". The client also
// accepts a list of {value,label} rows.
func (c *Client) NicAttachChoices(ctx context.Context) ([]string, error) {
	res, err := c.Call(ctx, "vm.device.nic_attach_choices")
	if err != nil {
		return nil, err
	}
	var grouped struct {
		Bridge  []string `json:"BRIDGE"`
		Macvlan []string `json:"MACVLAN"`
	}
	if json.Unmarshal(res, &grouped) == nil && (grouped.Bridge != nil || grouped.Macvlan != nil) {
		out := append(append([]string{}, grouped.Bridge...), grouped.Macvlan...)
		sort.Strings(out)
		return out, nil
	}
	var asMap map[string]json.RawMessage
	if json.Unmarshal(res, &asMap) == nil {
		out := make([]string, 0, len(asMap))
		for k := range asMap {
			out = append(out, k)
		}
		sort.Strings(out)
		return out, nil
	}
	var asList []struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(res, &asList); err != nil {
		return nil, fmt.Errorf("decode nic choices: %w (%.120s)", err, res)
	}
	out := make([]string, 0, len(asList))
	for _, it := range asList {
		out = append(out, it.Value)
	}
	return out, nil
}

// ISOs lists the ISO files in one dataset, the image location of the
// settings. It returns only the names. The wizard keeps the dataset
// and makes the /mnt path when it submits. The provision job checks
// both parts again.
func (c *Client) ISOs(ctx context.Context, dataset string) ([]string, error) {
	files, err := c.imageFiles(ctx, dataset)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, f := range files {
		if strings.HasSuffix(strings.ToLower(f.Name), ".iso") {
			out = append(out, f.Name)
		}
	}
	return out, nil
}

// DiskImageExtensions are the disk image types that vm.device.convert
// imports. The middleware picks the direction of a convert by these
// suffixes (VALID_DISK_FORMATS in plugins/vm/vm_devices.py), so a file
// with another suffix, such as .img, cannot be imported as it is. See
// StoredImageName.
var DiskImageExtensions = []string{".qcow2", ".qed", ".raw", ".vdi", ".vhdx", ".vmdk"}

// StoredImageName gives the name that an uploaded or downloaded image gets
// in the dataset. An .img file is saved as .raw: vm.device.convert does
// not take .img, and qemu-img reads the real format (raw or qcow2) from
// the content, not from the name. Other names stay as they are.
func StoredImageName(name string) string {
	if strings.HasSuffix(strings.ToLower(name), ".img") {
		return name[:len(name)-len(".img")] + ".raw"
	}
	return name
}

// DiskImage is one disk image file in the image location. Size is the
// size of the file in bytes. For a raw image it is the disk size; a
// qcow2 file is often much smaller than its disk. VirtualSize gives the
// disk size.
type DiskImage struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// IsDiskImage tells if a file name has a disk image extension.
func IsDiskImage(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range DiskImageExtensions {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// DiskImages lists the disk image files in the image location, by name.
func (c *Client) DiskImages(ctx context.Context, dataset string) ([]DiskImage, error) {
	files, err := c.imageFiles(ctx, dataset)
	if err != nil {
		return nil, err
	}
	out := []DiskImage{}
	for _, f := range files {
		if IsDiskImage(f.Name) {
			out = append(out, f)
		}
	}
	return out, nil
}

// imageFiles lists the plain files of the image location, sorted by name.
func (c *Client) imageFiles(ctx context.Context, dataset string) ([]DiskImage, error) {
	if err := ValidDatasetName(dataset); err != nil {
		return nil, err
	}
	// The second parameter is query_filters, a list. An object is refused.
	res, err := c.Call(ctx, "filesystem.listdir", "/mnt/"+dataset, []any{})
	if err != nil {
		return nil, err
	}
	var items []struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Size int64  `json:"size"`
	}
	if err := json.Unmarshal(res, &items); err != nil {
		return nil, fmt.Errorf("decode image listing for %s: %w", dataset, err)
	}
	out := []DiskImage{}
	for _, it := range items {
		// The middleware sends FILE. FILE_TYPE is the older spelling.
		if it.Type != "FILE" && it.Type != "FILE_TYPE" {
			continue
		}
		out = append(out, DiskImage{Name: it.Name, Size: it.Size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ConvertImage writes a disk image from the image location into an
// existing zvol, with vm.device.convert (TrueNAS 25.04 and later). The
// middleware runs qemu-img, so a qcow2, vmdk or other image becomes the
// raw disk of the zvol. The zvol must be at least as large as the disk
// of the image. The call is a job, and ConvertImage waits for it.
//
// The middleware (TrueNAS 25.10, plugins/vm/vm_devices.py) takes the
// source as an absolute path under /mnt, and the destination as a zvol
// path with or without /dev/zvol. The zvol must exist, must be at least
// as large as the disk of the image, and must not be in a running VM.
func (c *Client) ConvertImage(ctx context.Context, dataset, name, zvol string) error {
	if err := ValidDatasetName(dataset); err != nil {
		return err
	}
	if err := ValidImageName(name); err != nil || !IsDiskImage(name) {
		return fmt.Errorf("%q is not a disk image name", name)
	}
	if err := ValidDatasetName(zvol); err != nil {
		return err
	}
	res, err := c.Call(ctx, "vm.device.convert", convertBody(dataset, name, zvol))
	if err != nil {
		return fmt.Errorf("import %s into %s: %w", name, zvol, err)
	}
	if job, ok := jobID(res); ok {
		if err := c.WaitJob(ctx, job, 3*time.Second); err != nil {
			return fmt.Errorf("import %s into %s: %w", name, zvol, err)
		}
	}
	return nil
}

// VirtualSize gives the disk size of a disk image in bytes, from
// vm.device.virtual_size (qemu-img info on the NAS). For a qcow2 image it
// is the size of the disk, not of the file.
func (c *Client) VirtualSize(ctx context.Context, dataset, name string) (int64, error) {
	if err := ValidDatasetName(dataset); err != nil {
		return 0, err
	}
	if err := ValidImageName(name); err != nil || !IsDiskImage(name) {
		return 0, fmt.Errorf("%q is not a disk image name", name)
	}
	res, err := c.Call(ctx, "vm.device.virtual_size", map[string]any{"path": "/mnt/" + dataset + "/" + name})
	if err != nil {
		return 0, err
	}
	var size int64
	if err := json.Unmarshal(res, &size); err != nil {
		return 0, fmt.Errorf("decode virtual size of %s: %w", name, err)
	}
	return size, nil
}

// convertBody is the one parameter of vm.device.convert.
func convertBody(dataset, name, zvol string) map[string]any {
	return map[string]any{
		"source":      "/mnt/" + dataset + "/" + name,
		"destination": "/dev/zvol/" + zvol,
	}
}

// ValidDatasetName accepts the plain dataset paths that the guards of
// the middleware also accept. A part must not start with a dot,
// because those are datasets of the middleware. There must be no
// "..", and no absolute path. The settings of the wizard chose the
// dataset, but the value still comes from a browser. Thus this
// function checks it and does not trust it.
func ValidDatasetName(dataset string) error {
	if dataset == "" {
		return fmt.Errorf("dataset name is empty")
	}
	if strings.HasPrefix(dataset, "/") || strings.HasSuffix(dataset, "/") {
		return fmt.Errorf("dataset %q is not a plain dataset path", dataset)
	}
	for _, part := range strings.Split(dataset, "/") {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
			return fmt.Errorf("dataset %q has an unusable component %q", dataset, part)
		}
	}
	return nil
}
