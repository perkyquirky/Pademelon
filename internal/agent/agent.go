// Package agent implements the JSON protocol of the QEMU guest agent.
//
// The package knows nothing about libvirt. Callers supply a Caller that
// sends the command string to the agent and returns the reply. This
// keeps the package easy to test with canned JSON.
//
// The package does not implement guest-exec. It gives remote code
// execution into the guest. Nothing here needs it. Do not add it.
package agent

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"

	"pademelon/internal/model"
)

// Caller sends one JSON command to a guest agent and returns the raw reply.
type Caller func(cmd string) (string, error)

// call runs cmd and unwraps the {"return": ...} envelope into out.
func call(c Caller, cmd string, out any) error {
	raw, err := c(cmd)
	if err != nil {
		return err
	}
	return Decode(raw, out)
}

// Decode unwraps the {"return": value} envelope of one raw reply into out.
// The actions package sends the write commands itself, because the CI
// keeps every agent write in internal/actions. It uses Decode to read
// the replies.
func Decode(raw string, out any) error {
	var env struct {
		Return json.RawMessage `json:"return"`
		Error  *struct {
			Class string `json:"class"`
			Desc  string `json:"desc"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return fmt.Errorf("decode reply: %w", err)
	}
	if env.Error != nil {
		return fmt.Errorf("agent error: %s: %s", env.Error.Class, env.Error.Desc)
	}
	if len(env.Return) == 0 {
		return fmt.Errorf("empty reply")
	}
	if err := json.Unmarshal(env.Return, out); err != nil {
		return fmt.Errorf("decode return: %w", err)
	}
	return nil
}

// Ping checks that the agent answers. Call it before the other
// commands. Then a dead agent shows as a ping failure, not as a
// failure of the first command in the list.
func Ping(c Caller) error {
	// guest-ping returns an empty object. call rejects an empty return.
	// Ping reads the raw reply itself.
	raw, err := c(`{"execute":"guest-ping"}`)
	if err != nil {
		return err
	}
	var env struct {
		Return *json.RawMessage `json:"return"`
		Error  *struct {
			Desc string `json:"desc"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return fmt.Errorf("decode ping reply: %w", err)
	}
	if env.Error != nil {
		return fmt.Errorf("agent error: %s", env.Error.Desc)
	}
	if env.Return == nil {
		return fmt.Errorf("unexpected ping reply: %.80s", raw)
	}
	return nil
}

// Info returns the version that the agent reports (for example "8.2")
// and the commands that this build supports. The version shows why a
// VM does not show a feature. Later features can check the command
// list. They hide on old agents instead of throwing errors.
func Info(c Caller) (version string, commands []string, err error) {
	var r struct {
		Version   string `json:"version"`
		Supported []struct {
			Name string `json:"name"`
		} `json:"supported_commands"`
	}
	if err := call(c, `{"execute":"guest-info"}`, &r); err != nil {
		return "", nil, err
	}
	names := make([]string, 0, len(r.Supported))
	for _, cmd := range r.Supported {
		names = append(names, cmd.Name)
	}
	return r.Version, names, nil
}

// Time returns the guest clock as nanoseconds since the epoch. The
// reply is the bare number, `{"return":<nanos>}`, not an object. A
// live test against a QGA 11 agent confirmed this format. The docs
// disagree. Compare the value with the host clock at poll time to get
// the drift. A paused or restored VM is minutes out. A healthy VM
// stays within one or two seconds.
func Time(c Caller) (int64, error) {
	var nanos int64
	if err := call(c, `{"execute":"guest-get-time"}`, &nanos); err != nil {
		return 0, err
	}
	return nanos, nil
}

// Hostname returns the guest's hostname.
func Hostname(c Caller) (string, error) {
	var r struct {
		HostName string `json:"host-name"`
	}
	if err := call(c, `{"execute":"guest-get-host-name"}`, &r); err != nil {
		return "", err
	}
	return r.HostName, nil
}

// OSInfo returns the guest's pretty OS name and kernel release, for example
// "Ubuntu 24.04.2 LTS" and "6.8.0-51-generic". Windows has no kernel. qemu-ga
// puts the build number in kernel-release, so it returns "OS Build: N".
func OSInfo(c Caller) (osName, kernel string, err error) {
	var r struct {
		PrettyName    string `json:"pretty-name"`
		Name          string `json:"name"`
		Version       string `json:"version"`
		KernelRelease string `json:"kernel-release"`
		ID            string `json:"id"`
	}
	if err := call(c, `{"execute":"guest-get-osinfo"}`, &r); err != nil {
		return "", "", err
	}
	osName = r.PrettyName
	if osName == "" {
		osName = strings.TrimSpace(r.Name + " " + r.Version)
	}
	kernel = r.KernelRelease
	if kernel != "" && strings.EqualFold(r.ID, "mswindows") {
		kernel = "OS Build: " + kernel
	}
	return osName, kernel, nil
}

// Interfaces returns the guest network interfaces. It flags the
// container and virtual interfaces instead of dropping them. The web
// layer decides what to show.
func Interfaces(c Caller) ([]model.Iface, error) {
	var r []struct {
		Name string `json:"name"`
		MAC  string `json:"hardware-address"`
		IPs  []struct {
			Type    string `json:"ip-address-type"`
			Address string `json:"ip-address"`
			Prefix  int    `json:"prefix"`
		} `json:"ip-addresses"`
	}
	if err := call(c, `{"execute":"guest-network-get-interfaces"}`, &r); err != nil {
		return nil, err
	}

	out := make([]model.Iface, 0, len(r))
	for _, in := range r {
		iface := model.Iface{
			Name:    in.Name,
			MAC:     in.MAC,
			Virtual: isVirtualIface(in.Name, in.MAC),
		}
		for _, a := range in.IPs {
			if skipAddr(a.Address) {
				continue
			}
			switch a.Type {
			case "ipv4":
				iface.IPv4 = append(iface.IPv4, a.Address)
			case "ipv6":
				iface.IPv6 = append(iface.IPv6, a.Address)
			}
		}
		out = append(out, iface)
	}
	return out, nil
}

// Filesystems returns the real mounted filesystems of the guest.
//
// The filter exists for Ubuntu. A stock 24.04 install reports every
// snap as a squashfs loop mount at 100% full. These rows fill the
// dashboard and hide the real disks. Windows needs the filter too.
// Mounted ISOs report as CDFS or UDF at 100% full. Volumes without a
// drive letter report their volume label ("System Reserved") as the
// mountpoint.
func Filesystems(c Caller) ([]model.Filesystem, error) {
	var r []struct {
		Name       string `json:"name"`
		Mountpoint string `json:"mountpoint"`
		Type       string `json:"type"`
		UsedBytes  uint64 `json:"used-bytes"`
		TotalBytes uint64 `json:"total-bytes"`
	}
	if err := call(c, `{"execute":"guest-get-fsinfo"}`, &r); err != nil {
		return nil, err
	}

	out := make([]model.Filesystem, 0, len(r))
	for _, in := range r {
		if skipFilesystem(in.Type, in.Mountpoint, in.TotalBytes) {
			continue
		}
		out = append(out, model.Filesystem{
			Mountpoint: in.Mountpoint,
			Type:       in.Type,
			UsedBytes:  in.UsedBytes,
			TotalBytes: in.TotalBytes,
		})
	}
	return out, nil
}

// virtualIfacePrefixes lists the name prefixes of the interfaces that
// container and VM runtimes create. These interfaces are real. But
// they never carry the IP that a user needs to reach the guest. The
// match lowercases the name first. Linux names are lowercase. Windows
// reports "vEthernet (WSL)" and Hyper-V switches with capital letters.
var virtualIfacePrefixes = []string{
	"docker", "br-", "veth", "virbr", "cni", "flannel", "cali", "tap", "kube",
	"loopback",
}

func isVirtualIface(name, mac string) bool {
	if name == "lo" || strings.HasPrefix(name, "lo:") {
		return true
	}
	// An empty or all-zero MAC marks loopback or another virtual interface.
	if mac == "" || mac == "00:00:00:00:00:00" {
		return true
	}
	lower := strings.ToLower(name)
	for _, p := range virtualIfacePrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// skipAddr drops the addresses that no reader needs: loopback,
// unspecified, and IPv6 link-local. Every interface has a link-local
// address. No connection uses it.
func skipAddr(addr string) bool {
	ip := net.ParseIP(addr)
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
}

// pseudoFilesystems never represent real storage.
var pseudoFilesystems = map[string]bool{
	"squashfs": true, "tmpfs": true, "devtmpfs": true, "overlay": true,
	"ramfs": true, "autofs": true, "efivarfs": true, "configfs": true,
	"debugfs": true, "tracefs": true, "securityfs": true, "pstore": true,
	"bpf": true, "cgroup": true, "cgroup2": true, "mqueue": true,
	"hugetlbfs": true, "proc": true, "sysfs": true, "devpts": true,
	"binfmt_misc": true, "fusectl": true, "nsfs": true, "fuse.snapfuse": true,
	"iso9660": true,
	// Windows reports mounted optical media as CDFS or UDF. Like iso9660,
	// they always show 100% full and hide the real disks.
	"cdfs": true, "udf": true,
}

// pseudoMounts lists the mount trees that never get a row in the table.
var pseudoMounts = []string{"/snap/", "/sys/", "/proc/", "/dev/", "/run/", "/var/lib/docker/"}

func skipFilesystem(fsType, mount string, total uint64) bool {
	if total == 0 {
		return true
	}
	if pseudoFilesystems[strings.ToLower(fsType)] {
		return true
	}
	for _, p := range pseudoMounts {
		if strings.HasPrefix(mount, p) {
			return true
		}
	}
	// Windows qemu-ga reports the volume label as the mountpoint for a
	// volume without a drive letter. The EFI and recovery partitions show
	// as "System Reserved". These volumes hold system files. The user
	// never stores data there, so they get no row. A real mountpoint is a
	// Unix path or a Windows drive letter ("C:\").
	if !strings.HasPrefix(mount, "/") && !isDriveLetterPath(mount) {
		return true
	}
	return false
}

// isDriveLetterPath reports whether mount looks like a Windows drive-letter
// path, "C:" or "C:\...".
func isDriveLetterPath(mount string) bool {
	if len(mount) < 2 || mount[1] != ':' {
		return false
	}
	c := mount[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// Users returns the users logged in to the guest. The agent gives one
// entry for each user, with the time of the first login.
func Users(c Caller) ([]model.GuestUser, error) {
	var r []struct {
		User      string  `json:"user"`
		Domain    string  `json:"domain"`
		LoginTime float64 `json:"login-time"`
	}
	if err := call(c, `{"execute":"guest-get-users"}`, &r); err != nil {
		return nil, err
	}
	out := make([]model.GuestUser, 0, len(r))
	for _, u := range r {
		out = append(out, model.GuestUser{User: u.User, Domain: u.Domain, LoginTime: u.LoginTime})
	}
	return out, nil
}

// TrimReply is the reply of guest-fstrim. Linux gives the trimmed bytes
// for each mountpoint. Windows gives the paths with no amounts.
type TrimReply struct {
	Paths []TrimPath `json:"paths"`
}

// TrimPath is the result of the trim for one mountpoint. Trimmed is
// nil when the guest does not report an amount.
type TrimPath struct {
	Path    string  `json:"path"`
	Trimmed *uint64 `json:"trimmed"`
	Error   string  `json:"error"`
}

// SSHKeys is the reply of guest-ssh-get-authorized-keys.
type SSHKeys struct {
	Keys []string `json:"keys"`
}
