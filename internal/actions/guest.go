package actions

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/digitalocean/go-libvirt"

	"pademelon/internal/agent"
	"pademelon/internal/clocks"
	"pademelon/internal/libvirtsrc"
	"pademelon/internal/model"
)

// The guest agent jobs. Every agent write command of Pademelon is in
// this package. The CI checks that rule.

// Limits of the guest account requests.
const (
	maxGuestUser     = 64
	maxGuestPassword = 256
	maxSSHKeys       = 16
	maxSSHKeyBytes   = 16 << 10
)

// guestRequest holds the fields of one password or SSH key job. The store
// keeps it outside the Job, so the password never goes into the job list,
// a copy of a job, or the JSON. The runner takes it out of the map when
// the job runs.
type guestRequest struct {
	user     string
	password string
	keys     []string
}

// agentCommandFor gives the agent command that a verb needs. An empty
// string means that the verb has a fallback without the agent.
func agentCommandFor(a Action) string {
	switch a {
	case ActionTrim:
		return "guest-fstrim"
	case ActionSyncClock:
		return "guest-set-time"
	case ActionGuestPassword:
		return "guest-set-user-password"
	case ActionSSHKeys:
		return "guest-ssh-add-authorized-keys"
	default:
		return ""
	}
}

// Trimmable tells if a scheduled trim includes the VM: it runs, and its
// agent answers and supports guest-fstrim. The command name stays in this
// package, with the other agent writes.
func Trimmable(vm *model.VM) bool {
	return vm.State == "running" && agentCan(vm, agentCommandFor(ActionTrim)) == nil
}

// agentCan checks the last poll: the agent must answer, and it must list
// the command.
func agentCan(vm *model.VM, command string) error {
	if vm.Agent != model.AgentOK {
		return fmt.Errorf("%w: the guest agent of %s is not connected", ErrAgentUnsupported, vm.Domain)
	}
	if !vm.Supports(command) {
		return fmt.Errorf("%w: the agent in %s does not support %s", ErrAgentUnsupported, vm.Domain, command)
	}
	return nil
}

// agentWrite sends one agent write command. An empty reply is a success.
// An error envelope in the reply is a failure.
func agentWrite(doms libvirtsrc.Domains, dom libvirt.Domain, timeout time.Duration, cmd string) (string, error) {
	raw, err := rawAgentCall(doms, dom, int32(timeout/time.Second), cmd)
	if err != nil {
		return "", err
	}
	if raw == "" {
		return "", nil
	}
	var out json.RawMessage
	if err := agent.Decode(raw, &out); err != nil {
		return "", err
	}
	return raw, nil
}

// command makes the JSON of one agent command with arguments.
func command(execute string, args any) string {
	b, _ := json.Marshal(struct {
		Execute   string `json:"execute"`
		Arguments any    `json:"arguments,omitempty"`
	}{execute, args})
	return string(b)
}

// restartGuest restarts the guest OS in place. QEMU continues to run, so
// the VM keeps the device list of its last start. The agent restart comes
// first, because it is the cleanest. The ACPI reboot is the fallback.
// guest-shutdown does not reply on success, so an empty reply and the
// "agent disappeared" error both mean success, as for a shutdown.
func (s *Store) restartGuest(doms libvirtsrc.Domains, dom libvirt.Domain, domain string) (string, error) {
	const note = "TrueNAS device changes apply only after a full reboot"
	if s.agentConnected(domain) {
		_, err := rawAgentCall(doms, dom, int32(s.cfg.AgentTimeout/time.Second),
			command("guest-shutdown", map[string]string{"mode": "reboot"}))
		if err == nil || isAgentGoneErr(err) {
			s.nudgePoller()
			return "guest restart sent by the agent; " + note, nil
		}
		s.logDebug("agent restart failed, using ACPI", domain, err)
	}
	if err := doms.DomainReboot(dom, libvirt.DomainRebootAcpiPowerBtn); err != nil {
		return "", err
	}
	s.nudgePoller()
	return "guest restart sent by the ACPI power button; " + note, nil
}

// trim discards the unused blocks of the guest filesystems. The zvol gets
// the space back only if the disk driver passes the discards through.
func (s *Store) trim(doms libvirtsrc.Domains, dom libvirt.Domain, domain string) (string, error) {
	raw, err := agentWrite(doms, dom, clocks.TrimTimeout, `{"execute":"guest-fstrim"}`)
	if err != nil {
		return "", err
	}
	var reply agent.TrimReply
	if raw != "" {
		if err := agent.Decode(raw, &reply); err != nil {
			return "", err
		}
	}
	detail := trimDetail(reply)
	if vm := s.lookupVM(s.cfg.Snapshot(), domain); vm != nil && !discardOn(vm.Disks) {
		detail += ". The disk driver does not pass discards to the zvol, so the zvol keeps the space (see documentation/troubleshooting.md)"
	}
	return detail, nil
}

// trimDetail tells the result of a trim for each mountpoint.
func trimDetail(reply agent.TrimReply) string {
	var parts []string
	var total uint64
	amounts := false
	for _, p := range reply.Paths {
		switch {
		case p.Error != "":
			parts = append(parts, p.Path+": "+p.Error)
		case p.Trimmed != nil:
			amounts = true
			total += *p.Trimmed
			parts = append(parts, p.Path+" "+humanBytes(*p.Trimmed))
		default:
			parts = append(parts, p.Path)
		}
	}
	if len(parts) == 0 {
		return "trim sent; the guest reported no filesystems"
	}
	if !amounts {
		return "trim done on " + strings.Join(parts, ", ") + "; the guest does not report amounts"
	}
	return fmt.Sprintf("trimmed %s: %s", humanBytes(total), strings.Join(parts, ", "))
}

// discardOn tells if a trim in the guest reaches the zvols. It is true
// when the VM has no zvol disk, because then there is nothing to warn
// about.
func discardOn(disks []model.Disk) bool {
	zvols := 0
	for _, d := range disks {
		if !strings.HasPrefix(d.Source, "/dev/zvol/") {
			continue
		}
		zvols++
		if d.Discard == "unmap" {
			return true
		}
	}
	return zvols == 0
}

// humanBytes writes a byte count with a binary unit, for example "1.5 GiB".
func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// syncClock sets the guest clock from the host clock.
func (s *Store) syncClock(doms libvirtsrc.Domains, dom libvirt.Domain) error {
	_, err := agentWrite(doms, dom, s.cfg.AgentTimeout,
		command("guest-set-time", map[string]int64{"time": s.cfg.Now().UnixNano()}))
	return err
}

// syncAfterResume sets the guest clock after a resume. The clock of a
// paused guest stops, so after the resume it is late by the time of the
// pause. The last poll saw a paused guest, whose agent does not answer.
// Thus the function tries when the VM has an agent channel at all. A
// failure does not fail the resume; the detail tells it.
func (s *Store) syncAfterResume(doms libvirtsrc.Domains, dom libvirt.Domain, domain string) string {
	vm := s.lookupVM(s.cfg.Snapshot(), domain)
	if vm == nil || vm.Agent == model.AgentAbsent || vm.Agent == model.AgentDisconnected {
		return ""
	}
	if err := s.syncClock(doms, dom); err != nil {
		s.logDebug("clock sync after resume failed", domain, err)
		return "resume requested; the guest clock sync failed: " + err.Error()
	}
	return "resume requested; guest clock set from the host clock"
}

// SubmitGuestPassword queues a job that sets the password of one guest
// user. The password does not go into the job, the log or an error.
func (s *Store) SubmitGuestPassword(domain, user, password string) (*Job, error) {
	if err := checkGuestUser(user); err != nil {
		return nil, err
	}
	if len(password) == 0 || len(password) > maxGuestPassword {
		return nil, fmt.Errorf("%w: the password must have 1 to %d bytes", ErrBadGuestRequest, maxGuestPassword)
	}
	if strings.ContainsRune(password, 0) {
		return nil, fmt.Errorf("%w: the password must not contain a NUL character", ErrBadGuestRequest)
	}
	return s.submitGuest(domain, ActionGuestPassword, guestRequest{user: user, password: password})
}

// SubmitSSHKeys queues a job that adds public keys to the
// authorized_keys file of one guest user. The guest keeps its other keys.
func (s *Store) SubmitSSHKeys(domain, user string, keys []string) (*Job, error) {
	if err := checkGuestUser(user); err != nil {
		return nil, err
	}
	clean, err := FilterSSHKeys(keys)
	if err != nil {
		return nil, err
	}
	return s.submitGuest(domain, ActionSSHKeys, guestRequest{user: user, keys: clean})
}

// submitGuest does the checks of Submit for a guest account job, and
// keeps the request fields outside the job.
func (s *Store) submitGuest(domain string, action Action, req guestRequest) (*Job, error) {
	vm := s.lookupVM(s.cfg.Snapshot(), domain)
	if vm == nil {
		return nil, ErrUnknownDomain
	}
	if !allowedStates(action)[vm.State] {
		return nil, fmt.Errorf("%w: %s is %s, %s needs running", ErrInvalidState, domain, vm.State, action)
	}
	if err := agentCan(vm, agentCommandFor(action)); err != nil {
		return nil, err
	}
	return s.register(domain, action, func() *Job {
		job := &Job{
			ID:        s.cfg.NewID(),
			Domain:    domain,
			Action:    action,
			State:     StatePending,
			Requested: s.cfg.Now(),
		}
		// register holds the store lock while it calls build.
		if s.guest == nil {
			s.guest = map[string]guestRequest{}
		}
		s.guest[job.ID] = req
		return job
	})
}

// takeGuest removes the request fields of a job from the store and gives
// them to the runner.
func (s *Store) takeGuest(id string) (guestRequest, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	req, ok := s.guest[id]
	delete(s.guest, id)
	return req, ok
}

// setGuestPassword sends guest-set-user-password. The agent wants the
// password in base64. crypted false means a clear password, which the
// guest hashes.
func (s *Store) setGuestPassword(doms libvirtsrc.Domains, dom libvirt.Domain, job *Job) (string, error) {
	req, ok := s.takeGuest(job.ID)
	if !ok {
		return "", fmt.Errorf("%w: the job has no request fields", ErrBadGuestRequest)
	}
	cmd := command("guest-set-user-password", map[string]any{
		"username": req.user,
		"password": base64.StdEncoding.EncodeToString([]byte(req.password)),
		"crypted":  false,
	})
	if _, err := agentWrite(doms, dom, s.cfg.AgentTimeout, cmd); err != nil {
		// The agent error names the user, never the password.
		return "", fmt.Errorf("set the password of %s: %w", req.user, err)
	}
	return "password changed for " + req.user, nil
}

// addSSHKeys sends guest-ssh-add-authorized-keys. reset false keeps the
// keys that the guest has.
func (s *Store) addSSHKeys(doms libvirtsrc.Domains, dom libvirt.Domain, job *Job) (string, error) {
	req, ok := s.takeGuest(job.ID)
	if !ok {
		return "", fmt.Errorf("%w: the job has no request fields", ErrBadGuestRequest)
	}
	cmd := command("guest-ssh-add-authorized-keys", map[string]any{
		"username": req.user,
		"keys":     req.keys,
		"reset":    false,
	})
	if _, err := agentWrite(doms, dom, s.cfg.AgentTimeout, cmd); err != nil {
		return "", fmt.Errorf("add keys for %s: %w", req.user, err)
	}
	return fmt.Sprintf("%d key(s) added for %s", len(req.keys), req.user), nil
}

// GuestSSHKeys reads the authorized_keys file of one guest user. It is a
// read, but the web layer serves it only with the login, because it
// shows who can log in to the guest.
func (s *Store) GuestSSHKeys(domain, user string) ([]string, error) {
	if err := checkGuestUser(user); err != nil {
		return nil, err
	}
	vm := s.lookupVM(s.cfg.Snapshot(), domain)
	if vm == nil {
		return nil, ErrUnknownDomain
	}
	if err := agentCan(vm, "guest-ssh-get-authorized-keys"); err != nil {
		return nil, err
	}
	var keys agent.SSHKeys
	err := s.cfg.Conn.WithConnection(func(doms libvirtsrc.Domains) error {
		dom, err := s.findDomain(doms, domain)
		if err != nil {
			return err
		}
		raw, err := rawAgentCall(doms, dom, int32(s.cfg.AgentTimeout/time.Second),
			command("guest-ssh-get-authorized-keys", map[string]string{"username": user}))
		if err != nil {
			return err
		}
		return agent.Decode(raw, &keys)
	})
	if err != nil {
		return nil, err
	}
	return keys.Keys, nil
}

// checkGuestUser refuses an empty or long user name, and a name with
// control characters or spaces.
func checkGuestUser(user string) error {
	if user == "" || len(user) > maxGuestUser {
		return fmt.Errorf("%w: the user name must have 1 to %d bytes", ErrBadGuestRequest, maxGuestUser)
	}
	for _, r := range user {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("%w: the user name must not contain spaces or control characters", ErrBadGuestRequest)
		}
	}
	return nil
}

// sshKeyPrefixes are the starts of the public key types that OpenSSH
// accepts in authorized_keys.
var sshKeyPrefixes = []string{"ssh-", "ecdsa-", "sk-"}

// FilterSSHKeys keeps the public key lines and refuses the request if a
// line is not a public key. A pasted private key fails, so it never
// reaches the guest. Empty lines and comment lines go away.
func FilterSSHKeys(lines []string) ([]string, error) {
	var out []string
	size := 0
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, "PRIVATE KEY") {
			return nil, fmt.Errorf("%w: this is a private key; paste the public key (.pub) only", ErrBadGuestRequest)
		}
		if strings.ContainsAny(line, "\r\n\x00") {
			return nil, fmt.Errorf("%w: a key line must not contain control characters", ErrBadGuestRequest)
		}
		ok := false
		for _, p := range sshKeyPrefixes {
			if strings.HasPrefix(line, p) {
				ok = true
				break
			}
		}
		if !ok || len(strings.Fields(line)) < 2 {
			// The error gives the line number, not the text. The text
			// can be a part of a private key.
			return nil, fmt.Errorf("%w: line %d is not a public key", ErrBadGuestRequest, i+1)
		}
		size += len(line)
		out = append(out, line)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no public key found", ErrBadGuestRequest)
	}
	if len(out) > maxSSHKeys || size > maxSSHKeyBytes {
		return nil, fmt.Errorf("%w: at most %d keys and %d KiB", ErrBadGuestRequest, maxSSHKeys, maxSSHKeyBytes>>10)
	}
	return out, nil
}
