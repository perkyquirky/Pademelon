// Package model holds the shape of everything pademelon knows about a VM,
// plus the cache the web layer reads from.
package model

import (
	"sync"
	"time"
)

// AgentState says whether Pademelon can communicate with the QEMU guest
// agent inside a VM.
// StateNotResponding is the state of a VM whose libvirt calls did not
// return in one poll. The QEMU process can be stuck, for example while a
// force off waits for the kernel. The row keeps the last data that the
// poller read.
const StateNotResponding = "not responding"

type AgentState string

const (
	// AgentAbsent means the domain XML has no guest agent channel at all.
	// This should not happen on TrueNAS, which adds one to every VM, but
	// handle it.
	AgentAbsent AgentState = "absent"

	// AgentDisconnected means that the channel exists, but nothing in
	// the guest listens. qemu-guest-agent is not installed or does not
	// run. The poller reads this state from the XML and skips all agent
	// calls, so a VM without an agent costs nothing.
	AgentDisconnected AgentState = "disconnected"

	// AgentOK means the poller asked the agent something and it answered.
	AgentOK AgentState = "ok"

	// AgentError means the channel claimed to be connected but the call
	// failed or timed out anyway.
	AgentError AgentState = "error"
)

// Iface is one network interface as the guest sees it.
type Iface struct {
	Name    string   `json:"name"`
	MAC     string   `json:"mac"`
	IPv4    []string `json:"ipv4"`
	IPv6    []string `json:"ipv6"`
	Virtual bool     `json:"virtual"` // loopback, docker bridge, veth, etc
}

// Disk is one virtual disk, as the host side sees it. The shape comes from
// the domain XML. The rates come from libvirt's cumulative block counters,
// converted to bytes-per-second the same way as the CPU column.
type Disk struct {
	Dev           string `json:"dev"`              // vda, sdb, ...
	Source        string `json:"source,omitempty"` // zvol path or file path
	Format        string `json:"format,omitempty"` // raw, qcow2, ...
	Bus           string `json:"bus,omitempty"`    // virtio, sata, ...
	CapacityBytes uint64 `json:"capacityBytes"`    // 0 when unknown
	// Discard is the discard mode of the disk driver in the XML. With
	// "unmap", a trim in the guest frees space on the zvol. With another
	// value, the trim stops at the virtual disk.
	Discard    string `json:"discard,omitempty"`
	RdBytesPS  uint64 `json:"rdBytesPs"`
	WrBytesPS  uint64 `json:"wrBytesPs"`
	RatesKnown bool   `json:"ratesKnown"` // false on the first poll, no delta yet
}

// Nic is one virtual network interface, on the host side. Device is
// the tap device that libvirt made for it. The poller sets GuestName
// when the agent's interface list has the same MAC. Thus the row can
// show "eth0", not "tap-something".
type Nic struct {
	Device     string `json:"device"`
	MAC        string `json:"mac,omitempty"`
	Bridge     string `json:"bridge,omitempty"`
	GuestName  string `json:"guestName,omitempty"`
	RxBytesPS  uint64 `json:"rxBytesPs"`
	TxBytesPS  uint64 `json:"txBytesPs"`
	RatesKnown bool   `json:"ratesKnown"`
}

// Filesystem is one mounted filesystem inside the guest.
type Filesystem struct {
	Mountpoint string `json:"mountpoint"`
	Type       string `json:"type"`
	UsedBytes  uint64 `json:"usedBytes"`
	TotalBytes uint64 `json:"totalBytes"`
}

// UsedPercent is how full this filesystem is, 0 when unknown.
func (f Filesystem) UsedPercent() float64 {
	if f.TotalBytes == 0 {
		return 0
	}
	return float64(f.UsedBytes) / float64(f.TotalBytes) * 100
}

// GuestUser is one login session in the guest. LoginTime is in epoch
// seconds. Domain is the Windows domain, and is empty on Linux.
type GuestUser struct {
	User      string  `json:"user"`
	Domain    string  `json:"domain,omitempty"`
	LoginTime float64 `json:"loginTime"`
}

// ZfsSnapshot is one zvol snapshot as TrueNAS sees it. The snapshots of
// Pademelon and of periodic tasks are the same ZFS objects. Only the
// name is different: pademelon-<vm>-<ts>, auto-<time>, or a name that
// the user chose. Thus you can also see and manage them in the TrueNAS
// UI.
type ZfsSnapshot struct {
	ID         string `json:"id"`      // dataset@name
	Dataset    string `json:"dataset"` // nvme/vms/alpine_test-bxuwle
	Name       string `json:"name"`    // snapshot name alone
	Created    int64  `json:"created"` // epoch seconds
	Used       uint64 `json:"used"`    // copy-on-write divergence, bytes
	Referenced uint64 `json:"referenced"`
}

// Display is the console device of one VM, where a desktop VNC or
// SPICE client connects. Port is the configured number, as the XML
// writes it, for example "5900". "-1" is the QEMU marker for "picked at
// start", and a client cannot dial it. Listen is the bind address. It is
// usually 0.0.0.0, every interface, so the client dials the NAS address.
type Display struct {
	Protocol string `json:"protocol"` // vnc or spice
	Port     string `json:"port"`
	Listen   string `json:"listen"`
	Password string `json:"-"` // served by /api/vm/{name}/display only
}

// VM is everything Pademelon knows about one virtual machine.
type VM struct {
	// Identity. Domain is the key of the VM in Pademelon, for example
	// "12_test". ID and Name are the TrueNAS id and name. Before TrueNAS 27,
	// Domain is also the name in libvirt. LibvirtName is that name on each
	// release. Without the VM list of TrueNAS 27, Domain is the VM name.
	Domain string `json:"domain"`
	ID     int    `json:"id"`
	Name   string `json:"name"`
	UUID   string `json:"uuid"`

	LibvirtName string `json:"-"`
	// Undefined is true for a VM that libvirt does not know. TrueNAS 27
	// defines a domain only when the VM starts.
	Undefined bool `json:"-"`

	// Host-side state. Always available, even for a VM with no agent.
	State   string `json:"state"`
	Running bool   `json:"running"`

	VCPUs       int     `json:"vcpus"`
	MemTotalKiB uint64  `json:"memTotalKiB"`
	MemUsedKiB  uint64  `json:"memUsedKiB"`
	MemKnown    bool    `json:"memKnown"` // false when the balloon gave no reading
	CPUPercent  float64 `json:"cpuPercent"`
	CPUKnown    bool    `json:"cpuKnown"` // false on the first poll, no delta yet

	// The state in the guest, from the QEMU guest agent.
	Agent      AgentState `json:"agent"`
	AgentError string     `json:"agentError,omitempty"`
	Hostname   string     `json:"hostname,omitempty"`
	OS         string     `json:"os,omitempty"`
	Kernel     string     `json:"kernel,omitempty"`

	// AgentVersion is the version that guest-info gives, for example
	// "8.2". It quickly answers "why does this VM not show X?".
	// ClockDriftSeconds is the guest clock minus the host clock at the
	// poll. A positive value means that the guest is ahead. The clock of
	// a paused or restored VM drifts. A good guest stays within one or
	// two seconds.
	AgentVersion      string  `json:"agentVersion,omitempty"`
	ClockDriftSeconds float64 `json:"clockDriftSeconds"`
	ClockDriftKnown   bool    `json:"clockDriftKnown"`

	// AgentCommands is the list of commands that the agent supports, from
	// guest-info. The page shows a button only if the guest supports its
	// command, and the actions check the list again.
	AgentCommands []string `json:"agentCommands,omitempty"`

	// Users is the list of users logged in to the guest, from
	// guest-get-users. It is empty when nobody is logged in, and when the
	// agent does not have the command.
	Users []GuestUser `json:"users,omitempty"`

	Interfaces  []Iface      `json:"interfaces"`
	Filesystems []Filesystem `json:"filesystems"`

	// Host-side shapes from the domain XML, with rates filled in while the
	// VM runs. These work whether or not the guest has an agent.
	Disks []Disk `json:"disks"`
	Nics  []Nic  `json:"nics"`

	// Display is the console device (VNC or SPICE) from the domain XML,
	// nil when the VM has none. The password is in the struct but never
	// the JSON: only /api/vm/{name}/display serves it, and /api/vms must
	// never carry it.
	Display *Display `json:"display,omitempty"`

	// XML is the raw domain definition from the last poll. The route
	// /api/vm/{name}/xml serves it. With the XML in the cache, the rule
	// stays true: the poller connects to libvirt, and handlers read the
	// cache. It is not in the JSON, on purpose. Only that route serves
	// it, and the full XML of every VM on every /api/vms fetch would
	// waste bytes.
	XML string `json:"-"`

	Updated time.Time `json:"updated"`
	Stale   bool      `json:"stale"` // last poll failed, showing older data
}

// MemUsedPercent is the percentage of its allocated RAM that the guest uses.
func (v VM) MemUsedPercent() float64 {
	if !v.MemKnown || v.MemTotalKiB == 0 {
		return 0
	}
	return float64(v.MemUsedKiB) / float64(v.MemTotalKiB) * 100
}

// RealInterfaces drops the noise: loopback, docker bridges, veth pairs.
// A VM that runs Docker reports a dozen interfaces, and only one matters
// to the user.
func (v VM) RealInterfaces() []Iface {
	out := make([]Iface, 0, len(v.Interfaces))
	for _, i := range v.Interfaces {
		if !i.Virtual {
			out = append(out, i)
		}
	}
	return out
}

// PrimaryIPs answers "what is this box's address" in short form: every
// non-virtual IPv4 address, in interface order.
func (v VM) PrimaryIPs() []string {
	var out []string
	for _, i := range v.RealInterfaces() {
		out = append(out, i.IPv4...)
	}
	return out
}

// Snapshot is one complete poll result, and what the JSON API hands out.
// Zvol snapshots are not part of it: the middleware lists them on demand
// (internal/snapshots), never on the poll timer.
type Snapshot struct {
	VMs       []VM      `json:"vms"`
	Polled    time.Time `json:"polled"`
	PollMS    int64     `json:"pollMs"`
	Connected bool      `json:"connected"`
	Error     string    `json:"error,omitempty"`
}

// Cache holds the last good Snapshot. The poller writes it, and the HTTP
// handlers read it. The server never polls for a request, because a slow
// guest agent must not make the page load slowly.
type Cache struct {
	mu   sync.RWMutex
	snap Snapshot
}

// NewCache returns an empty cache that reports itself as disconnected until
// the first poll finishes.
func NewCache() *Cache {
	return &Cache{snap: Snapshot{VMs: []VM{}}}
}

// Set replaces the cached snapshot.
func (c *Cache) Set(s Snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snap = s
}

// Get returns the cached snapshot.
func (c *Cache) Get() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.snap
}

// SetError marks the cache as disconnected, but keeps the VM list. When
// libvirt drops, the page shows old data with a warning, not an empty page.
func (c *Cache) SetError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snap.Connected = false
	c.snap.Error = err.Error()
	for i := range c.snap.VMs {
		c.snap.VMs[i].Stale = true
	}
}

// Supports tells if the agent of the VM lists the command. It is false
// when the agent did not answer guest-info.
func (vm *VM) Supports(command string) bool {
	for _, c := range vm.AgentCommands {
		if c == command {
			return true
		}
	}
	return false
}
