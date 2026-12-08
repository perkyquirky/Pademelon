package truenas

// vm.go speaks the middleware's vm.* surface: the wizard's reads
// (existing VMs, bridge choices, the image location's ISO files) and
// the provision job's writes (create, device attach, clone). Shapes
// are pinned by the API docs and the official MCP reference; the
// 25.10 quirks the recon flagged are deliberate here — a display
// password is mandatory, and nic attach choices arrive as a dict
// rather than a list.

import (
	"context"
	"encoding/json"
	"fmt"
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

// VMRow is one entry of vm.query — the clone list and the wizard's
// name-collision guard need only these three fields.
type VMRow struct {
	ID     int     `json:"id"`
	Name   string  `json:"name"`
	Status VMState `json:"status"`
}

// VMCreateParams is what the wizard sends to vm.create. A zero value
// leaves the field out, so the middleware default applies. The one
// exception is a flag: a flag is sent only when true, because every
// flag defaults to false on 25.10.
type VMCreateParams struct {
	Name        string
	Description string
	MemoryMiB   int
	VCPUs       int
	Bootloader  string // UEFI or UEFI_CSM
	CPUMode     string // CUSTOM, HOST-MODEL or HOST-PASSTHROUGH
	CPUModel    string // empty lets the hypervisor pick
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

// DiskDevice is a create-zvol disk. The wizard only ever provisions
// a new zvol, so the shape is closed to that: Zvol is the full
// dataset path ("tank/vms/disk1"), and the middleware generates the
// serial itself — sending one is refused. A zero tuning field is
// left out so the middleware default applies.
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

// DisplayDevice is the console. Bind is always sent: the middleware
// default binds 127.0.0.1, which would put the console out of reach
// from every other machine on the LAN — the one default the wizard
// must not inherit. NoWeb turns the web listener off; the zero value
// keeps it on, because the in-browser console needs it.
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
		ID     int     `json:"id"`
		Name   string  `json:"name"`
		Status VMState `json:"status"`
	}
	if err := json.Unmarshal(res, &items); err != nil {
		return nil, fmt.Errorf("decode vm query: %w", err)
	}
	out := make([]VMRow, 0, len(items))
	for _, it := range items {
		out = append(out, VMRow{ID: it.ID, Name: it.Name, Status: it.Status})
	}
	return out, nil
}

// VMInstance is the editable config of one VM as vm.get_instance
// reports it — the fields the edit dialog shows, nothing more. The
// json tags speak the middleware's snake_case because this struct
// decodes the middleware's reply directly; the web layer re-encodes
// what it serves the page.
type VMInstance struct {
	ID          int     `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	MemoryMiB   int     `json:"memory"`
	VCPUs       int     `json:"vcpus"`
	Bootloader  string  `json:"bootloader"`
	CPUMode     string  `json:"cpu_mode"`
	CPUModel    string  `json:"cpu_model"`
	Time        string  `json:"time"`
	Autostart   bool    `json:"autostart"`
	Status      VMState `json:"status"`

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

// VMDevice is one row of vm.device.query. Attributes stay the
// middleware's open per-type map — a closed struct per dtype would
// pretend a shape the schema does not promise, and the one field
// every consumer keys on (dtype) decides what the map holds.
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

// HasDevice reports whether deviceID belongs to vmID — the guard a
// device update or delete submits against, so a fabricated id from
// a browser cannot reach another VM's device.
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

// VMUpdateFields applies a config update. The field map is the
// middleware's open schema — the caller decides what changes, and
// the middleware validates every value against live host state.
func (c *Client) VMUpdateFields(ctx context.Context, id int, fields map[string]any) error {
	if _, err := c.Call(ctx, "vm.update", id, fields); err != nil {
		return fmt.Errorf("update vm id %d: %w", id, err)
	}
	return nil
}

// VMUpdateDevice applies a partial device update: order and/or
// attributes, merged with what is stored. Attribute changes to a
// running VM are refused by the middleware unless force is set —
// the refusal is the honest answer, so no force is sent here.
func (c *Client) VMUpdateDevice(ctx context.Context, id int, fields map[string]any) error {
	if _, err := c.Call(ctx, "vm.device.update", id, fields); err != nil {
		return fmt.Errorf("update device id %d: %w", id, err)
	}
	return nil
}

// VMDeleteDevice removes one device. The flags are the caller's
// explicit choice: zvol destroys the disk volume, raw_file unlinks
// a raw image; both default false so a plain remove never destroys
// data. The middleware refuses while the VM runs, even with force.
// The option is "zvol" here. vm.delete uses "zvols", and 25.10 refuses
// that spelling on vm.device.delete.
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
// sends the two flags the recon proved matter: no implicit display
// device (the wizard attaches its own), and no autostart (a
// half-built VM must never come up at the next host boot —
// autostart is enabled by a separate update once every device has
// attached).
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

// VMClone clones VM id under a new name — config, devices and zvol
// contents — the middleware's own clone verb, the one the TrueNAS
// UI's clone button uses.
func (c *Client) VMClone(ctx context.Context, id int, name string) error {
	res, err := c.Call(ctx, "vm.clone", id, name)
	if err != nil {
		return err
	}
	var ok bool
	if err := json.Unmarshal(res, &ok); err != nil || !ok {
		return fmt.Errorf("vm.clone for %q did not confirm success (%.120s)", name, res)
	}
	return nil
}

// VMDelete removes the VM row. zvols is the caller's explicit
// choice: true also destroys the disk volumes; the provision job's
// rollback passes false — a zvol that was created is kept and
// named, never silently destroyed.
func (c *Client) VMDelete(ctx context.Context, id int, zvols bool) error {
	_, err := c.Call(ctx, "vm.delete", id, map[string]any{"zvols": zvols, "force": false})
	if err != nil {
		return fmt.Errorf("delete vm id %d: %w", id, err)
	}
	return nil
}

// VMStart starts a VM through the middleware. TrueNAS writes the libvirt
// domain from its own device list before it starts the VM, so devices
// added or changed since the last start take effect. A libvirt start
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

// VMSetAutostart is the second half of a create with autostart:
// called only after every device has attached, so a VM that failed
// mid-build never starts at the next host boot.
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

// VMAttachDisk provisions a new zvol and attaches it. Size rides as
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

// VMAttachCdrom attaches an installer ISO. The middleware checks
// that the file is readable by the libvirt user — the one check the
// wizard cannot make earlier, so a bad ACL surfaces here, by design.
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
		attrs["mac"] = d.MAC
	}
	if d.TrustGuestRxFilters {
		attrs["trust_guest_rx_filters"] = true
	}
	return c.attachDevice(ctx, vmID, order, attrs)
}

// VMAttachDisplay attaches the console. Web is sent explicitly, so a
// changed middleware default cannot change the device. TrueNAS 25.10
// refuses web access on a VNC device ("please use SPICE instead"), so
// a VNC device always gets web false and no web port. The browser
// console for VNC goes through Pademelon's own proxy instead.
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

// NicAttachChoices lists what a NIC can attach to. 25.10 answers
// with a dict keyed by interface; later builds answer with a list
// of {value,label} rows — both are accepted so a TrueNAS upgrade
// does not break the wizard's dropdown.
func (c *Client) NicAttachChoices(ctx context.Context) ([]string, error) {
	res, err := c.Call(ctx, "vm.device.nic_attach_choices")
	if err != nil {
		return nil, err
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

// ISOs lists the ISO files in one dataset — the settings' image
// location. Only the names come back; the wizard remembers the
// dataset and composes the /mnt path when it submits, and the
// provision job re-validates both parts.
func (c *Client) ISOs(ctx context.Context, dataset string) ([]string, error) {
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
	}
	if err := json.Unmarshal(res, &items); err != nil {
		return nil, fmt.Errorf("decode iso listing for %s: %w", dataset, err)
	}
	out := []string{}
	for _, it := range items {
		// The middleware sends FILE. FILE_TYPE is the older spelling.
		if it.Type != "FILE" && it.Type != "FILE_TYPE" {
			continue
		}
		if strings.HasSuffix(strings.ToLower(it.Name), ".iso") {
			out = append(out, it.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ValidDatasetName accepts the plain dataset paths the middleware's
// own guards also enforce — no dot-prefixed component (its
// bookkeeping), no traversal, no absolute path. The wizard's
// settings chose the dataset, but the value still crosses the wire
// from a browser, so it is checked here rather than trusted.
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
