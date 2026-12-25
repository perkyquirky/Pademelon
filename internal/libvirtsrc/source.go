// Package libvirtsrc connects to libvirt on the TrueNAS host and turns what it
// finds into model.Snapshot values.
//
// Everything in this package is read-only. No call creates, destroys,
// defines, undefines or changes a domain, and no call must ever do that.
// The container holds a read-write libvirt handle only because libvirt
// classes guest agent commands as writes. The container does not change
// anything.
//
// There is one hand-off: WithConnection lends the live connection to a
// callback. The action layer (internal/actions) reaches libvirt through it
// when -allow-actions is on. This package has no write verbs; the
// interface below only declares names. The CI allowlist keeps it so.
//
// An event subscription is a read. libvirt reports when a guest-agent
// channel changes state; libvirt watches that state already. The package
// uses the event to nudge the poll loop, and never to write.
package libvirtsrc

import (
	"context"
	"encoding/xml"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/digitalocean/go-libvirt"
	"github.com/digitalocean/go-libvirt/socket/dialers"

	"pademelon/internal/agent"
	"pademelon/internal/clocks"
	"pademelon/internal/model"
)

// Memory stat tags from libvirt-domain.h. The package writes the numbers
// instead of the generated constants, so you can see the meaning where the
// code uses them. These numbers are part of the stable libvirt ABI.
const (
	memStatUnused     int32 = 4 // MemFree in the guest
	memStatAvailable  int32 = 5 // MemTotal in the guest
	memStatUsable     int32 = 8 // MemAvailable — free plus reclaimable cache
	memStatLastUpdate int32 = 9 // host unix time the stats were collected
)

// guestAgentChannel is the virtio-serial channel TrueNAS adds to every VM.
const guestAgentChannel = "org.qemu.guest_agent.0"

// The states of a VM that is off.
const (
	stateStopped = "stopped"
	stateCrashed = "crashed"
)

// domainNameRE splits the "<vm_id>_<vm_name>" domain names of TrueNAS 25.
var domainNameRE = regexp.MustCompile(`^(\d+)_(.+)$`)

// Config is everything the Source needs to know.
type Config struct {
	// Definitions gives the VM list of TrueNAS 27. It gives nothing on an
	// older release, and it can be nil.
	Definitions func() []model.VM

	// Socket is the libvirt unix socket. On TrueNAS this is the non-standard
	// /run/truenas_libvirt/libvirt-sock, not /var/run/libvirt/libvirt-sock.
	Socket string

	// AgentTimeout is how long to give a guest agent command. libvirt's API
	// takes whole seconds; main rejects sub-second values at startup, so
	// one stuck guest cannot stall a poll.
	AgentTimeout time.Duration

	// StatsPeriod is how often QEMU collects balloon stats from the
	// guest again. QEMU collects only while its poll timer runs, and
	// the TrueNAS domain XML never sets one. Without it, every reading
	// is one snapshot from the guest boot. 0 turns it off and keeps
	// that behaviour; the poller then refuses stale readings.
	StatsPeriod time.Duration

	// Concurrency caps how many VMs the poller interrogates at once. 0 (or
	// less) means auto: one worker per VM, so a poll runs in one wave. A
	// positive value caps the parallelism instead.
	Concurrency int

	// Notify runs each time libvirt reports a state change of a
	// guest-agent channel on a domain. libvirt sends what it watches
	// already, so Pademelon does not wait for the next poll. Notify must
	// not block: main connects it to the one-slot nudge channel of the
	// poll loop. The poll stays the only writer of the cache; the event
	// only makes the next poll come sooner. Nil turns events off.
	Notify func()

	Log *slog.Logger
}

// Source is a live connection to libvirt, plus the small amount of state
// the poller needs to compute rates of change between polls.
type Source struct {
	cfg Config
	log *slog.Logger

	mu   sync.Mutex
	conn *libvirt.Libvirt

	// prevCPU holds the last CPU time sample per domain, so the poller can
	// turn libvirt's cumulative nanosecond counter into a percentage.
	prevCPU map[string]cpuSample

	// prevBlock and prevNet hold the total byte counters of the last
	// poll for each disk and NIC, by domain and device. The throughput
	// uses the difference between two polls, as the CPU column does.
	prevBlock map[string]blockSample
	prevNet   map[string]netSample

	// lastAgent remembers each VM's agent state so the poller logs the
	// transition once, instead of a warning every 30 seconds about the
	// same missing agent.
	lastAgent map[string]model.AgentState

	// lastMemStale remembers which VMs the poller already warned about
	// stale balloon stats, so a stuck guest costs one log line, not one
	// per poll.
	lastMemStale map[string]bool

	// statsPeriodSet remembers for which VMs the poller switched on QEMU's
	// balloon stats poll timer during this boot of each VM.
	statsPeriodSet map[string]bool

	// agentEvents holds one pending agent hint for each libvirt domain
	// ID. A hint records a channel state change that libvirt reported.
	// The next poll confirms it and clears it. There is one entry for
	// each domain: an agent that starts and stops during a guest boot
	// replaces its entry and does not add more.
	agentEvents map[int32]time.Time

	// inspecting holds, by domain name, the phase of each inspect that
	// has not returned. The next poll does not start a second inspect on
	// a domain that is in this map. Thus calls do not stack on a stuck
	// domain. lastRows holds the last full row of each domain, for a
	// poll that must show a domain without new data.
	inspecting map[string]string
	lastRows   map[string]model.VM
	// readErrs holds, by domain and read, the error of each read that
	// failed in the last poll. noteRead logs a failure once, and not
	// again in each poll.
	readErrs map[string]string
	// lastPollVMs is the number of VMs in the last poll, or -1 before
	// the first poll. logPoll uses it.
	lastPollVMs int
	// inspectBudget is clocks.InspectBudget. Tests make it short.
	inspectBudget time.Duration

	// subscribe opens the guest-agent event stream. A test hook; New
	// points it at the real libvirt subscription.
	subscribe eventSubscriber

	// eventCancel cancels the live event subscription. Nil when none is
	// running; the drain goroutine exits on its own once it fires.
	eventCancel context.CancelFunc

	// eventsUnavailable records if the poller warned about a failed
	// subscription. Thus a libvirt without events does not cause a new
	// warning at each reconnect.
	eventsUnavailable bool
}

type cpuSample struct {
	cpuTime uint64
	at      time.Time
}

type blockSample struct {
	rdBytes, wrBytes uint64
	at               time.Time
}

type netSample struct {
	rxBytes, txBytes uint64
	at               time.Time
}

// New makes a Source. It does not connect. Poll connects when necessary,
// and connects again if the socket goes away.
func New(cfg Config) *Source {
	if cfg.AgentTimeout <= 0 {
		cfg.AgentTimeout = clocks.DefaultAgentTimeout
	}
	// Concurrency keeps its value as-is: 0 is meaningful now (auto size at
	// poll time), so there is no fallback default to normalise.
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	// When the poller reads a balloon reading, the reading is one to two
	// collection periods old. QEMU collects on its own timer, and the poll
	// reads when its own timer fires. If 2× the period reaches the stale
	// limit, the poller refuses most readings as too old. The memory column
	// then shows "allocated". That is a configuration mistake, so the
	// poller logs one warning.
	if cfg.StatsPeriod > 0 && 2*cfg.StatsPeriod >= clocks.BalloonStaleAfter {
		cfg.Log.Warn("stats period close to staleness threshold, most memory readings will be rejected",
			"stats_period", cfg.StatsPeriod,
			"stale_after", clocks.BalloonStaleAfter,
		)
	}
	if cfg.Notify != nil {
		cfg.Log.Info("guest agent lifecycle events enabled; a channel state change nudges the poll loop")
	}
	return &Source{
		cfg:            cfg,
		log:            cfg.Log,
		prevCPU:        map[string]cpuSample{},
		prevBlock:      map[string]blockSample{},
		prevNet:        map[string]netSample{},
		lastAgent:      map[string]model.AgentState{},
		lastMemStale:   map[string]bool{},
		statsPeriodSet: map[string]bool{},
		agentEvents:    map[int32]time.Time{},
		subscribe:      subscribeAgentLifecycle,
		inspecting:     map[string]string{},
		readErrs:       map[string]string{},
		lastPollVMs:    -1,
		lastRows:       map[string]model.VM{},
		inspectBudget:  clocks.InspectBudget,
	}
}

// ConnSource is everything the action layer needs from the connection
// owner. *Source implements it; a test fake can too.
type ConnSource interface {
	WithConnection(fn func(Domains) error) error
}

// Domains is the part of the libvirt connection that the action layer may
// use. *Libvirt satisfies it. This package declares it next to the
// connection that it lends, so the loan stays limited to these verbs. The
// CI lists, reviews and greps the verbs.
type Domains interface {
	DomainCreate(d libvirt.Domain) error
	DomainShutdownFlags(d libvirt.Domain, flags libvirt.DomainShutdownFlagValues) error
	DomainDestroy(d libvirt.Domain) error
	DomainReboot(d libvirt.Domain, flags libvirt.DomainRebootFlagValues) error
	DomainSuspend(d libvirt.Domain) error
	DomainResume(d libvirt.Domain) error
	DomainPmWakeup(d libvirt.Domain, flags uint32) error
	DomainGetInfo(d libvirt.Domain) (rState uint8, rMaxMem uint64, rMemory uint64, rNrVirtCPU uint16, rCPUTime uint64, err error)
	QEMUDomainAgentCommand(d libvirt.Domain, cmd string, timeout int32, flags uint32) (libvirt.OptString, error)
	ConnectListAllDomains(need int32, flags libvirt.ConnectListAllDomainsFlags) ([]libvirt.Domain, uint32, error)
}

// WithConnection lends the live connection to fn. Like Poll, it gets the
// connection under the lock and then runs fn without the lock. Thus a slow
// fn, for example a slow shutdown, does not stop the poll loop. If libvirt
// restarts while fn runs, the calls fail, and the action layer reports a
// failed job. The fix for that is a retry, not a lock.
func (s *Source) WithConnection(fn func(Domains) error) error {
	conn, err := s.connect()
	if err != nil {
		return err
	}
	return fn(conn)
}

// Close drops the libvirt connection.
func (s *Source) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopAgentEvents()
	if s.conn != nil {
		_ = s.conn.Disconnect()
		s.conn = nil
	}
}

// eventSubscriber opens a guest-agent lifecycle event stream on a
// connection. It exists so tests can inject a fake; New points it at the
// real libvirt subscription.
type eventSubscriber func(ctx context.Context, l *libvirt.Libvirt) (<-chan interface{}, error)

// subscribeAgentLifecycle opens libvirt's stream of guest-agent events for
// every domain. A subscription changes nothing on the daemon or in a
// domain; libvirt only shares what it watches already. Thus this is a read
// call, and it is in this package, not in internal/actions.
func subscribeAgentLifecycle(ctx context.Context, l *libvirt.Libvirt) (<-chan interface{}, error) {
	return l.SubscribeEvents(ctx, libvirt.DomainEventIDAgentLifecycle, nil)
}

// startAgentEvents subscribes and starts the drain goroutine. The caller
// holds the mutex, directly after a connect that worked. A subscription
// belongs to one connection and ends with it. A failure does not stop the
// poll. Without events, the poll interval is the only source of the agent
// state, as it was before this feature.
func (s *Source) startAgentEvents(l *libvirt.Libvirt) {
	if s.cfg.Notify == nil {
		return // feature not wired up; the poll ticker is the whole story
	}

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := s.subscribe(ctx, l)
	if err != nil {
		cancel()
		s.warnEventsUnavailable(err)
		return
	}
	s.eventCancel = cancel
	go s.drainAgentEvents(ctx, ch)
}

// stopAgentEvents cancels the live subscription. The drain goroutine exits
// on its own: the event channel closes when the context ends.
func (s *Source) stopAgentEvents() {
	if s.eventCancel != nil {
		s.eventCancel()
		s.eventCancel = nil
	}
}

// drainAgentEvents turns each event into a hint and a nudge, until the
// stream ends. The stream ends when the source cancels it because the
// connection died, or when libvirt closes it. A lost event makes the data
// one poll interval older at most. It never makes the data wrong.
func (s *Source) drainAgentEvents(ctx context.Context, ch <-chan interface{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if msg, ok := ev.(*libvirt.DomainEventCallbackAgentLifecycleMsg); ok {
				s.handleAgentEvent(msg)
			}
		}
	}
}

// handleAgentEvent records a channel state change as a hint for the next
// poll and pokes the notify callback so that poll happens sooner. Repeated
// events for the same domain overwrite the hint rather than accumulate.
func (s *Source) handleAgentEvent(msg *libvirt.DomainEventCallbackAgentLifecycleMsg) {
	s.mu.Lock()
	s.agentEvents[msg.Dom.ID] = time.Now()
	s.mu.Unlock()

	s.log.Debug("guest agent channel event",
		"domain_id", msg.Dom.ID,
		"state", libvirt.ConnectDomainEventAgentLifecycleState(msg.State),
		"reason", libvirt.ConnectDomainEventAgentLifecycleReason(msg.Reason),
	)

	if s.cfg.Notify != nil {
		s.cfg.Notify()
	}
}

// consumeAgentEvent returns and clears the pending agent hint for one
// domain. The hint is a record, never the state. The poll that uses it
// still reads the channel state from the XML and writes the real state.
func (s *Source) consumeAgentEvent(id int32) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.agentEvents[id]
	if ok {
		delete(s.agentEvents, id)
	}
	return at, ok
}

// warnEventsUnavailable logs a failed event subscription. It logs at warn
// level one time for each process, and at debug level after that. Thus a
// libvirt without events does not cause a warning at each reconnect.
func (s *Source) warnEventsUnavailable(err error) {
	s.mu.Lock()
	first := !s.eventsUnavailable
	s.eventsUnavailable = true
	s.mu.Unlock()

	if first {
		s.log.Warn("guest agent lifecycle events unavailable; agent state follows the poll interval only", "err", err)
		return
	}
	s.log.Debug("guest agent lifecycle events still unavailable", "err", err)
}

// connect returns a live libvirt handle. It dials if necessary.
//
// /run is tmpfs, so the host makes the socket directory again at boot,
// and libvirtd makes the socket again when it restarts. The function
// connects again and does not trust an old handle. Thus the container
// continues after a NAS reboot and does not need a restart.
func (s *Source) connect() (*libvirt.Libvirt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.conn != nil && s.conn.IsConnected() {
		return s.conn, nil
	}
	if s.conn != nil {
		// Kill the event subscription before the connection that it uses,
		// so the drain goroutine never outlives the socket it reads from.
		s.stopAgentEvents()
		_ = s.conn.Disconnect()
		s.conn = nil
	}

	l := libvirt.NewWithDialer(dialers.NewLocal(
		dialers.WithSocket(s.cfg.Socket),
		dialers.WithLocalTimeout(10*time.Second),
	))
	if err := l.Connect(); err != nil {
		return nil, fmt.Errorf("connect to %s: %w", s.cfg.Socket, err)
	}
	s.log.Info("connected to libvirt", "socket", s.cfg.Socket)
	s.conn = l
	s.startAgentEvents(l)
	return l, nil
}

// Poll gathers the current state of every VM.
func (s *Source) Poll() (model.Snapshot, error) {
	start := time.Now()

	conn, err := s.connect()
	if err != nil {
		return model.Snapshot{}, err
	}

	domains, _, err := conn.ConnectListAllDomains(1, 0)
	if err != nil {
		// Almost always means the connection died. Drop it so the next
		// poll redials rather than retrying on a dead connection.
		s.Close()
		return model.Snapshot{}, fmt.Errorf("list domains: %w", err)
	}

	vms, slowest, slowestTook := s.collect(domains, func(d libvirt.Domain) model.VM { return s.inspect(conn, d) })
	if s.cfg.Definitions != nil {
		vms = mergeDefinitions(vms, s.cfg.Definitions())
	}

	withAgent := 0
	for _, v := range vms {
		if v.Agent == model.AgentOK {
			withAgent++
		}
	}

	took := time.Since(start)
	s.logPoll(len(vms), withAgent, took, slowest, slowestTook)
	s.log.Info("poll ok",
		"vms", len(vms),
		"with_agent", withAgent,
		"took", took.Round(time.Millisecond),
	)

	return model.Snapshot{
		VMs:       vms,
		Polled:    time.Now(),
		PollMS:    took.Milliseconds(),
		Connected: true,
	}, nil
}

// The phases of an inspect. A poll that ends while a domain is in the
// agent phase shows the last row of the domain without a change: the
// guest agent is slow, and the agent calls have their own limit. A poll
// that ends in the libvirt phase marks the domain "not responding".
const (
	phaseLibvirt = "libvirt"
	phaseAgent   = "agent"
)

// collect runs inspect for each domain, and waits at most inspectBudget.
// One stuck domain thus cannot stop the data of the other domains. A
// domain whose inspect did not return gets its last row. The inspect
// continues, and the next poll does not start a second one on it.
func (s *Source) collect(domains []libvirt.Domain, inspect func(libvirt.Domain) model.VM) (vms []model.VM, slowest string, slowestTook time.Duration) {
	vms = make([]model.VM, len(domains))
	type result struct {
		i    int
		vm   model.VM
		took time.Duration
	}
	results := make(chan result, len(domains))

	// Auto concurrency: one worker per VM, so a poll interrogates every
	// guest in a single wave. A positive -concurrency caps it instead.
	workers := s.cfg.Concurrency
	if workers <= 0 {
		workers = len(domains)
		if workers < 1 {
			workers = 1
		}
	}
	sem := make(chan struct{}, workers)

	started := make([]bool, len(domains))
	waiting := 0
	s.mu.Lock()
	for i, d := range domains {
		if _, busy := s.inspecting[d.Name]; busy {
			continue
		}
		s.inspecting[d.Name] = phaseLibvirt
		started[i] = true
		waiting++
	}
	s.mu.Unlock()

	for i, d := range domains {
		if !started[i] {
			continue
		}
		go func(i int, d libvirt.Domain) {
			sem <- struct{}{}
			defer func() { <-sem }()
			start := time.Now()
			vm := inspect(d)
			took := time.Since(start)
			if took >= clocks.SlowPoll {
				s.log.Warn("slow VM poll", "domain", d.Name, "took", took.Round(time.Millisecond))
			}
			s.mu.Lock()
			delete(s.inspecting, d.Name)
			s.lastRows[d.Name] = vm
			s.mu.Unlock()
			results <- result{i, vm, took}
		}(i, d)
	}

	got := make([]bool, len(domains))
	deadline := time.NewTimer(s.inspectBudget)
	defer deadline.Stop()
wait:
	for waiting > 0 {
		select {
		case r := <-results:
			vms[r.i] = r.vm
			got[r.i] = true
			if r.took > slowestTook {
				slowest, slowestTook = domains[r.i].Name, r.took
			}
			waiting--
		case <-deadline.C:
			break wait
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	live := make(map[string]bool, len(domains))
	for i, d := range domains {
		live[d.Name] = true
		if got[i] {
			continue
		}
		vms[i] = s.overdueRowLocked(d, s.inspecting[d.Name])
	}
	// Forget the rows and read errors of domains that are gone.
	for name := range s.lastRows {
		if !live[name] {
			delete(s.lastRows, name)
		}
	}
	for key := range s.readErrs {
		if domain, _, _ := strings.Cut(key, "\x00"); !live[domain] {
			delete(s.readErrs, key)
		}
	}
	return vms, slowest, slowestTook
}

// logPoll writes the line for one poll. A normal poll logs at debug
// level, so the info log does not get a line each interval. The first
// poll and a change in the number of VMs log at info. A slow poll logs a
// warning.
func (s *Source) logPoll(vms, withAgent int, took time.Duration, slowest string, slowestTook time.Duration) {
	s.mu.Lock()
	prev := s.lastPollVMs
	s.lastPollVMs = vms
	s.mu.Unlock()

	args := []any{
		"vms", vms,
		"with_agent", withAgent,
		"took", took.Round(time.Millisecond),
		"slowest", slowest,
		"slowest_took", slowestTook.Round(time.Millisecond),
	}
	switch {
	case took >= clocks.SlowPoll:
		s.log.Warn("slow poll", args...)
	case prev < 0:
		s.log.Info("first poll ok", args...)
	case prev != vms:
		s.log.Info("poll ok; the number of VMs changed", append(args, "was", prev)...)
	default:
		s.log.Debug("poll ok", args...)
	}
}

// overdueRowLocked is the row of a domain whose inspect did not return in
// the budget. The caller holds s.mu.
func (s *Source) overdueRowLocked(d libvirt.Domain, phase string) model.VM {
	vm, ok := s.lastRows[d.Name]
	if !ok {
		vm = baseRow(d)
		vm.State = "unknown"
	}
	if phase == phaseAgent && ok {
		// The guest agent is slow. The libvirt data is good, so the row
		// stays as it was in the last poll.
		return vm
	}
	if phase == "" {
		phase = phaseLibvirt
	}
	s.log.Warn("domain not responding", "domain", d.Name, "phase", phase,
		"budget", s.inspectBudget)
	vm.State = model.StateNotResponding
	vm.Agent = model.AgentError
	vm.AgentError = fmt.Sprintf("libvirt did not answer for this VM in %s", s.inspectBudget)
	return vm
}

// setPhase records the phase of a running inspect.
func (s *Source) setPhase(domain, phase string) {
	s.mu.Lock()
	if _, ok := s.inspecting[domain]; ok {
		s.inspecting[domain] = phase
	}
	s.mu.Unlock()
}

// baseRow is the row of a domain before the poller reads anything.
func baseRow(d libvirt.Domain) model.VM {
	vm := model.VM{
		Domain:      d.Name,
		Name:        d.Name,
		LibvirtName: d.Name,
		Interfaces:  []model.Iface{},
		Filesystems: []model.Filesystem{},
		Updated:     time.Now(),
	}
	// TrueNAS names domains "<vm_id>_<vm_name>". Split it so the UI can show
	// "test" rather than "12_test". Note this id is TrueNAS's, and is not the
	// same number as libvirt's runtime d.ID.
	if m := domainNameRE.FindStringSubmatch(d.Name); m != nil {
		if id, err := strconv.Atoi(m[1]); err == nil {
			vm.ID = id
			vm.Name = m[2]
		}
	}
	return vm
}

// inspect collects all data about one domain. It never returns an error.
// A VM that the poller cannot read fully still gets a row with the data
// that the poller read. "This VM exists and runs, but the agent does not
// answer" is useful information, not a failure.
func (s *Source) inspect(conn *libvirt.Libvirt, d libvirt.Domain) model.VM {
	// Take the pending agent hint of this domain first, so that a hint
	// never lives longer than its poll. libvirt uses domain IDs again. The
	// poll logs the confirmation at the end, when it knows the real state.
	eventAt, hadAgentEvent := s.consumeAgentEvent(d.ID)

	vm := baseRow(d)

	state, maxMem, _, vcpus, cpuTime, err := conn.DomainGetInfo(d)
	if err != nil {
		s.log.Warn("domain info failed", "domain", d.Name, "err", err)
		vm.State = "unknown"
		// The poller never got far enough to ask the agent anything.
		// Report that as an error rather than the zero value, which the
		// API would render as an unexplained empty "agent" field.
		vm.Agent = model.AgentError
		vm.AgentError = err.Error()
		return vm
	}

	vm.State = stateName(state)
	vm.Running = libvirt.DomainState(state) == libvirt.DomainRunning
	vm.VCPUs = int(vcpus)
	vm.MemTotalKiB = maxMem

	// The XML is worth fetching for every VM, running or not: disks, NICs
	// and the agent channel state all live in it. A stopped VM reports the
	// shapes (which disk, which bus) but libvirt cannot answer capacity or
	// rate questions about a machine that is not running.
	xmlDesc, err := conn.DomainGetXMLDesc(d, 0)
	if err != nil {
		s.log.Warn("domain xml failed", "domain", d.Name, "err", err)
		if !vm.Running {
			vm.Agent = model.AgentAbsent
			return vm
		}
		vm.Agent = model.AgentError
		vm.AgentError = err.Error()
		return vm
	}
	vm.XML = xmlDesc

	dx := parseDomainXML(xmlDesc)
	vm.UUID = dx.UUID
	if dx.Title != "" && uuidNamed(d) {
		vm.Domain, vm.Name = dx.Title, dx.Title
	}
	vm.Disks = diskShapes(&dx)
	vm.Nics = nicShapes(&dx)
	vm.Display = displayShape(&dx)

	if !vm.Running {
		// A stopped VM has no more data, but it stays in the list. A
		// monitoring tool is useless here if a VM goes away when it shuts
		// down.
		s.forgetCPU(d.Name)
		s.forgetDomainSamples(d.Name)
		s.forgetStatsPeriod(d.Name)
		s.forgetReadErrs(d.Name)
		vm.Agent = model.AgentAbsent
		return vm
	}

	vm.CPUPercent, vm.CPUKnown = s.cpuPercent(d.Name, cpuTime, int(vcpus))

	s.enableStatsPeriod(conn, d)

	if used, total, ok := s.memory(conn, d); ok {
		vm.MemUsedKiB = used
		vm.MemKnown = true
		if total > 0 {
			vm.MemTotalKiB = total
		}
	}

	// Rates and capacity are host-side numbers: they work even when the
	// guest has no agent installed at all.
	now := time.Now()
	for i := range vm.Disks {
		s.fillDiskLive(conn, d, &vm.Disks[i], now)
	}
	for i := range vm.Nics {
		s.fillNicLive(conn, d, &vm.Nics[i], now)
	}

	// Read the channel state from the XML before the agent call. A VM
	// without qemu-guest-agent shows state='disconnected'. If the poll
	// skips such a VM here, the poll costs nothing. An agent call costs the
	// full agent timeout on every VM without an agent.
	switch agentChannelState(&dx) {
	case "":
		vm.Agent = model.AgentAbsent
	case "connected":
		s.setPhase(d.Name, phaseAgent)
		s.fillFromAgent(conn, d, &vm)
		joinNicGuestNames(&vm)
	default:
		vm.Agent = model.AgentDisconnected
	}

	if hadAgentEvent {
		s.log.Debug("agent channel event confirmed by poll", "domain", d.Name,
			"agent_state", vm.Agent, "event_at", eventAt)
	}
	s.logAgentTransition(d.Name, vm.Agent)
	return vm
}

// fillDiskLive asks libvirt for everything a running disk can report: its
// capacity, and read/write throughput across the last two polls. On any
// failure the disk keeps its shape and shows no numbers.
func (s *Source) fillDiskLive(conn *libvirt.Libvirt, d libvirt.Domain, disk *model.Disk, now time.Time) {
	_, capacity, _, err := conn.DomainGetBlockInfo(d, disk.Dev, 0)
	s.noteRead(d.Name, "block info "+disk.Dev, err)
	if err == nil {
		disk.CapacityBytes = capacity
	}

	key := d.Name + "\x00" + disk.Dev
	_, rd, _, wr, _, err := conn.DomainBlockStats(d, disk.Dev)
	s.noteRead(d.Name, "block stats "+disk.Dev, err)
	if err != nil {
		return
	}
	s.mu.Lock()
	prev, had := s.prevBlock[key]
	s.prevBlock[key] = blockSample{rdBytes: uint64(rd), wrBytes: uint64(wr), at: now}
	s.mu.Unlock()

	if rd < 0 || wr < 0 {
		// libvirt hands back -1 for counters it cannot fill; forget any
		// previous sample so the next good poll starts fresh rather than
		// dividing against nonsense.
		s.mu.Lock()
		delete(s.prevBlock, key)
		s.mu.Unlock()
		return
	}
	if !had {
		return // first poll for this disk: nothing to difference against
	}
	elapsed := now.Sub(prev.at)
	var okRd, okWr bool
	disk.RdBytesPS, okRd = bytesPerSecond(prev.rdBytes, uint64(rd), elapsed)
	disk.WrBytesPS, okWr = bytesPerSecond(prev.wrBytes, uint64(wr), elapsed)
	disk.RatesKnown = okRd && okWr
}

// fillNicLive does for the network what fillDiskLive does for disks:
// receive/send throughput for one tap device across the last two polls.
func (s *Source) fillNicLive(conn *libvirt.Libvirt, d libvirt.Domain, nic *model.Nic, now time.Time) {
	if nic.Device == "" {
		// No tap device in the XML, so libvirt has no counter for it.
		return
	}
	key := d.Name + "\x00" + nic.Device
	rx, _, _, _, tx, _, _, _, err := conn.DomainInterfaceStats(d, nic.Device)
	s.noteRead(d.Name, "interface stats "+nic.Device, err)
	if err != nil {
		return
	}
	s.mu.Lock()
	prev, had := s.prevNet[key]
	s.prevNet[key] = netSample{rxBytes: uint64(rx), txBytes: uint64(tx), at: now}
	s.mu.Unlock()

	if rx < 0 || tx < 0 {
		s.mu.Lock()
		delete(s.prevNet, key)
		s.mu.Unlock()
		return
	}
	if !had {
		return
	}
	elapsed := now.Sub(prev.at)
	var okRx, okTx bool
	nic.RxBytesPS, okRx = bytesPerSecond(prev.rxBytes, uint64(rx), elapsed)
	nic.TxBytesPS, okTx = bytesPerSecond(prev.txBytes, uint64(tx), elapsed)
	nic.RatesKnown = okRx && okTx
}

// bytesPerSecond calculates the rate from two samples of a total byte
// counter. ok=false when the counter went down. Then the VM restarted,
// and the old sample belongs to the previous QEMU process. cpuPercent
// uses the same rule.
func bytesPerSecond(prev, nowv uint64, elapsed time.Duration) (uint64, bool) {
	if elapsed <= 0 || nowv < prev {
		return 0, false
	}
	return uint64(float64(nowv-prev) / elapsed.Seconds()), true
}

// forgetDomainSamples drops one domain's rate history. Counters are
// cumulative per QEMU instance, so a stopped or restarted VM's old
// samples belong to the previous QEMU process.
func (s *Source) forgetDomainSamples(domain string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.prevBlock {
		if strings.HasPrefix(k, domain+"\x00") {
			delete(s.prevBlock, k)
		}
	}
	for k := range s.prevNet {
		if strings.HasPrefix(k, domain+"\x00") {
			delete(s.prevNet, k)
		}
	}
}

// fillFromAgent runs the guest agent queries. Each one is best-effort: a
// guest that answers guest-get-osinfo but not guest-get-fsinfo should still
// show its OS.
func (s *Source) fillFromAgent(conn *libvirt.Libvirt, d libvirt.Domain, vm *model.VM) {
	call := s.agentCaller(conn, d)

	if err := agent.Ping(call); err != nil {
		vm.Agent = model.AgentError
		vm.AgentError = err.Error()
		return
	}
	vm.Agent = model.AgentOK

	host, err := agent.Hostname(call)
	s.noteRead(d.Name, "hostname", err)
	if err == nil {
		vm.Hostname = host
	}

	osName, kernel, err := agent.OSInfo(call)
	s.noteRead(d.Name, "osinfo", err)
	if err == nil {
		vm.OS, vm.Kernel = osName, kernel
	}

	ifaces, err := agent.Interfaces(call)
	s.noteRead(d.Name, "interfaces", err)
	if err == nil {
		vm.Interfaces = ifaces
	}

	fs, err := agent.Filesystems(call)
	s.noteRead(d.Name, "fsinfo", err)
	if err == nil {
		vm.Filesystems = fs
	}

	// The version line quickly answers "why does this VM not show X?".
	// The clock drift marks paused or restored VMs, whose guest clock is
	// late until NTP corrects it. The poller reads both if it can.
	version, commands, err := agent.Info(call)
	s.noteRead(d.Name, "agent info", err)
	if err == nil {
		vm.AgentVersion = version
		vm.AgentCommands = commands
	}

	// guest-get-users is new in QGA 2.10. An older agent does not have
	// it, so the poller asks only when the command list shows it.
	if vm.Supports("guest-get-users") {
		users, err := agent.Users(call)
		s.noteRead(d.Name, "guest users", err)
		if err == nil {
			vm.Users = users
		}
	}

	nsec, err := agent.Time(call)
	s.noteRead(d.Name, "guest time", err)
	if err == nil {
		vm.ClockDriftSeconds = time.Duration(nsec - time.Now().UnixNano()).Seconds()
		vm.ClockDriftKnown = true
	}
}

// noteRead logs a failed read at debug level when it starts to fail, or
// when its error changes. It logs again when the read works again. A
// read that fails in each poll thus writes one line, not one line for
// each poll. For example, an agent that does not have a command fails in
// the same way each time.
func (s *Source) noteRead(domain, what string, err error) {
	key := domain + "\x00" + what
	s.mu.Lock()
	prev, failed := s.readErrs[key]
	if err == nil {
		delete(s.readErrs, key)
	} else {
		s.readErrs[key] = err.Error()
	}
	s.mu.Unlock()
	switch {
	case err != nil && (!failed || prev != err.Error()):
		s.log.Debug("read failed; logged again only if the error changes",
			"domain", domain, "read", what, "err", err)
	case err == nil && failed:
		s.log.Debug("read works again", "domain", domain, "read", what)
	}
}

// forgetReadErrs drops the read errors of a domain that stopped. The
// next boot logs its failures again.
func (s *Source) forgetReadErrs(domain string) {
	s.mu.Lock()
	for key := range s.readErrs {
		if d, _, _ := strings.Cut(key, "\x00"); d == domain {
			delete(s.readErrs, key)
		}
	}
	s.mu.Unlock()
}

// secondsInt32 converts a duration to the whole seconds libvirt's agent and
// stats APIs take. main rejects sub-second values at startup, so this only
// ever sees whole seconds.
func secondsInt32(d time.Duration) int32 {
	return int32(d / time.Second)
}

// agentCaller adapts libvirt's agent RPC to the agent package's Caller.
func (s *Source) agentCaller(conn *libvirt.Libvirt, d libvirt.Domain) agent.Caller {
	return func(cmd string) (string, error) {
		res, err := conn.QEMUDomainAgentCommand(d, cmd, secondsInt32(s.cfg.AgentTimeout), 0)
		if err != nil {
			return "", err
		}
		if len(res) == 0 {
			return "", fmt.Errorf("empty agent reply")
		}
		return res[0], nil
	}
}

// memory reads guest memory from the virtio balloon.
//
// The function computes used as total minus MemAvailable where the guest
// reports it, which is what `free` calls used. The fallback to total minus
// MemFree counts the page cache as used and makes every healthy Linux box
// look full.
func (s *Source) memory(conn *libvirt.Libvirt, d libvirt.Domain) (used, total uint64, ok bool) {
	stats, err := conn.DomainMemoryStats(d, 16, 0)
	s.noteRead(d.Name, "memory stats", err)
	if err != nil {
		return 0, 0, false
	}

	used, total, ok, stale := balloonMemory(stats, time.Now())
	s.logMemoryStale(d.Name, stale)
	return used, total, ok
}

// balloonMemory turns raw balloon stats into used and total KiB. ok=false
// means that the guest gave no usable data. The caller then shows the VM
// as "allocated", and does not make up a used value. stale is a special
// case of !ok: the stats are an old snapshot from a guest whose balloon
// driver stopped. They are not a live reading.
//
// QEMU marks the stats with the host clock when the guest driver answers,
// so the guest clock does not matter.
func balloonMemory(stats []libvirt.DomainMemoryStat, now time.Time) (used, total uint64, ok, stale bool) {
	var available, unused, usable uint64
	var haveAvailable, haveUnused, haveUsable bool
	var lastUpdate int64
	var haveLastUpdate bool
	for _, st := range stats {
		switch st.Tag {
		case memStatAvailable:
			available, haveAvailable = st.Val, true
		case memStatUnused:
			unused, haveUnused = st.Val, true
		case memStatUsable:
			usable, haveUsable = st.Val, true
		case memStatLastUpdate:
			lastUpdate, haveLastUpdate = int64(st.Val), true
		}
	}
	if !haveAvailable {
		return 0, 0, false, false
	}

	if haveLastUpdate && lastUpdate > 0 && now.Sub(time.Unix(lastUpdate, 0)) > clocks.BalloonStaleAfter {
		return 0, 0, false, true
	}

	switch {
	case haveUsable && usable <= available:
		return available - usable, available, true, false
	case haveUnused && unused <= available:
		return available - unused, available, true, false
	default:
		return 0, 0, false, false
	}
}

// cpuPercent turns libvirt's cumulative CPU nanoseconds into a percentage of
// the VM's allocated cores. It returns ok=false on the first poll for a
// domain, when there is nothing to compare against yet.
func (s *Source) cpuPercent(domain string, cpuTime uint64, vcpus int) (float64, bool) {
	now := time.Now()

	s.mu.Lock()
	prev, had := s.prevCPU[domain]
	s.prevCPU[domain] = cpuSample{cpuTime: cpuTime, at: now}
	s.mu.Unlock()

	if !had || vcpus <= 0 {
		return 0, false
	}
	elapsed := now.Sub(prev.at).Nanoseconds()
	if elapsed <= 0 || cpuTime < prev.cpuTime {
		// Counter went backwards, so the VM restarted. Skip this sample.
		return 0, false
	}

	pct := float64(cpuTime-prev.cpuTime) / float64(elapsed) * 100 / float64(vcpus)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

func (s *Source) forgetCPU(domain string) {
	s.mu.Lock()
	delete(s.prevCPU, domain)
	s.mu.Unlock()
}

// enableStatsPeriod starts QEMU's internal balloon stats polling for a
// running VM, once per boot of that VM.
//
// QEMU collects balloon stats again only while its poll timer runs. That
// timer exists only if the domain XML sets <memballoon><stats period> or
// a caller makes this call. TrueNAS never sets one. Without it, every
// query returns the one snapshot that the guest sent at boot, from
// Pademelon, virsh or any other tool. The memory column then shows the
// numbers from the boot time for all time.
//
// This is the one exception to "only read APIs", and it is on purpose.
// It sets no memory, adds no devices and enters no guest. It turns on a
// poll timer inside QEMU, so that the guest's balloon driver answers
// stats requests. It needs privilege, but it does no harm, like the
// guest agent queries of this tool. The CI grep allows this call name
// and nothing else. documentation/access.md, "The libvirt socket",
// gives the details.
func (s *Source) enableStatsPeriod(conn *libvirt.Libvirt, d libvirt.Domain) {
	if s.cfg.StatsPeriod <= 0 {
		return
	}

	s.mu.Lock()
	done := s.statsPeriodSet[d.Name]
	s.statsPeriodSet[d.Name] = true
	s.mu.Unlock()
	if done {
		return
	}

	if err := conn.DomainSetMemoryStatsPeriod(d, secondsInt32(s.cfg.StatsPeriod), 0); err != nil {
		// One transient failure should not disable the feature for the
		// process's lifetime; try again on the next poll.
		s.mu.Lock()
		delete(s.statsPeriodSet, d.Name)
		s.mu.Unlock()
		s.noteRead(d.Name, "stats period", err)
		return
	}
	s.log.Debug("balloon stats polling enabled", "domain", d.Name, "stats_period", s.cfg.StatsPeriod)
}

// forgetStatsPeriod drops the per-boot marker. A VM restart makes a fresh
// QEMU with the poll timer off again, so the next boot must re-apply it.
func (s *Source) forgetStatsPeriod(domain string) {
	s.mu.Lock()
	delete(s.statsPeriodSet, domain)
	s.mu.Unlock()
}

// logAgentTransition logs only when a VM's agent state changes, so a box
// without the agent installed does not write a line every single poll.
func (s *Source) logAgentTransition(domain string, now model.AgentState) {
	s.mu.Lock()
	prev, had := s.lastAgent[domain]
	s.lastAgent[domain] = now
	s.mu.Unlock()

	if had && prev == now {
		return
	}
	switch {
	case now == model.AgentOK && had:
		s.log.Info("guest agent back", "domain", domain, "was", prev)
	case now == model.AgentOK:
		s.log.Info("guest agent responding", "domain", domain)
	case now == model.AgentDisconnected:
		s.log.Warn("guest agent not running in guest", "domain", domain,
			"hint", "install the QEMU guest agent (qemu-guest-agent on Linux, virtio-win guest tools on Windows)")
	case now == model.AgentError:
		s.log.Warn("guest agent channel open but not answering", "domain", domain)
	}
}

// logMemoryStale warns once per transition when a VM's balloon stats go
// stale. Without it, a guest whose virtio_balloon driver stopped answering
// would either log a warning every poll or stay silent while the dashboard
// shows days-old numbers.
func (s *Source) logMemoryStale(domain string, stale bool) {
	s.mu.Lock()
	prev := s.lastMemStale[domain]
	s.lastMemStale[domain] = stale
	s.mu.Unlock()

	if prev == stale {
		return
	}
	if stale {
		s.log.Warn("guest memory stats stale, hiding RAM usage", "domain", domain,
			"hint", "the balloon driver in the guest stopped reporting; restarting the VM usually unsticks it")
		return
	}
	if prev {
		s.log.Info("guest memory stats fresh again", "domain", domain)
	}
}

// domainXML is the slice of a domain's XML that this package uses.
type domainXML struct {
	XMLName xml.Name `xml:"domain"`
	UUID    string   `xml:"uuid"`
	Title   string   `xml:"title"` // the VM name on TrueNAS 27
	Devices struct {
		Disks []struct {
			Device string `xml:"device,attr"` // disk, cdrom, floppy, lun
			Driver struct {
				Type    string `xml:"type,attr"`    // raw, qcow2, ...
				Discard string `xml:"discard,attr"` // unmap, ignore or empty
			} `xml:"driver"`
			Source struct {
				Dev  string `xml:"dev,attr"`  // block source (zvol)
				File string `xml:"file,attr"` // file source (qcow2, ISO)
			} `xml:"source"`
			Target struct {
				Dev string `xml:"dev,attr"` // vda
				Bus string `xml:"bus,attr"` // virtio
			} `xml:"target"`
		} `xml:"disk"`
		Interfaces []struct {
			Type string `xml:"type,attr"` // bridge, network, direct, ...
			MAC  struct {
				Address string `xml:"address,attr"`
			} `xml:"mac"`
			Source struct {
				Bridge string `xml:"bridge,attr"`
			} `xml:"source"`
			Target struct {
				Dev string `xml:"dev,attr"` // the host-side tap device
			} `xml:"target"`
		} `xml:"interface"`
		Channels []struct {
			Target struct {
				Type  string `xml:"type,attr"`
				Name  string `xml:"name,attr"`
				State string `xml:"state,attr"`
			} `xml:"target"`
		} `xml:"channel"`
		Graphics []struct {
			Type   string `xml:"type,attr"`   // vnc, spice, sdl
			Port   string `xml:"port,attr"`   // "5900"; "-1" means picked at start
			Listen string `xml:"listen,attr"` // the bind address, usually 0.0.0.0
			Passwd string `xml:"passwd,attr"` // present when TrueNAS set one
		} `xml:"graphics"`
	} `xml:"devices"`
}

// parseDomainXML pulls everything this package needs out of a domain's XML.
// A parse failure returns a zero value, which the caller treats as "this VM
// exists but reports nothing" rather than dropping the row.
func parseDomainXML(raw string) (dx domainXML) {
	_ = xml.Unmarshal([]byte(raw), &dx)
	return dx
}

// agentChannelState reads the guest agent channel's state out of the parsed
// XML. Empty means the VM has no guest agent channel at all.
func agentChannelState(dx *domainXML) string {
	for _, ch := range dx.Devices.Channels {
		if ch.Target.Name == guestAgentChannel {
			return ch.Target.State
		}
	}
	return ""
}

// diskShapes turns the XML disk list into model.Disks. It drops each entry
// that is not real storage. CD-ROMs and floppies are in the same list and
// would fill the disk table. Squashfs mounts do the same to the storage
// column and hide the real filesystems.
func diskShapes(dx *domainXML) []model.Disk {
	out := make([]model.Disk, 0, len(dx.Devices.Disks))
	for _, xd := range dx.Devices.Disks {
		if xd.Device != "disk" || xd.Target.Dev == "" {
			continue // installation media, or a disk too shapeless to show
		}
		source := xd.Source.Dev
		if source == "" {
			source = xd.Source.File
		}
		out = append(out, model.Disk{
			Dev:     xd.Target.Dev,
			Source:  source,
			Format:  xd.Driver.Type,
			Bus:     xd.Target.Bus,
			Discard: xd.Driver.Discard,
		})
	}
	return out
}

// nicShapes turns the XML interface list into model.Nics. Only the
// interface types that back a real guest NIC are kept.
func nicShapes(dx *domainXML) []model.Nic {
	out := make([]model.Nic, 0, len(dx.Devices.Interfaces))
	for _, xi := range dx.Devices.Interfaces {
		switch xi.Type {
		case "bridge", "network", "direct", "ethernet":
		default:
			continue // user-mode slirp and friends aren't the guest's NIC
		}
		out = append(out, model.Nic{
			Device: xi.Target.Dev,
			MAC:    strings.ToLower(xi.MAC.Address),
			Bridge: xi.Source.Bridge,
		})
	}
	return out
}

// displayShape turns the XML graphics list into the console device that
// the VNC dialog shows first. A TrueNAS VM can have more than one display,
// for example VNC and SPICE. The function picks the first VNC device,
// because the browser console uses only VNC. With no VNC device, it picks
// the first SPICE device. It skips types that are not remote consoles,
// for example sdl. An empty list gives nil, because the dialog must be
// able to show "no console".
func displayShape(dx *domainXML) *model.Display {
	var spice *model.Display
	for _, xg := range dx.Devices.Graphics {
		if xg.Type != "vnc" && xg.Type != "spice" {
			continue
		}
		d := &model.Display{
			Protocol: xg.Type,
			Port:     xg.Port,
			Listen:   xg.Listen,
			Password: xg.Passwd,
		}
		if xg.Type == "vnc" {
			return d
		}
		if spice == nil {
			spice = d
		}
	}
	return spice
}

// joinNicGuestNames labels each NIC with the guest's own interface name by
// matching MACs against the agent's interface list. The tap device is what
// the host calls it; "eth0" is what the guest calls it, and the guest's
// name is the one humans recognise.
func joinNicGuestNames(vm *model.VM) {
	for i := range vm.Nics {
		for _, iface := range vm.Interfaces {
			if iface.MAC != "" && strings.EqualFold(iface.MAC, vm.Nics[i].MAC) {
				vm.Nics[i].GuestName = iface.Name
				break
			}
		}
	}
}

func stateName(state uint8) string {
	switch libvirt.DomainState(state) {
	case libvirt.DomainRunning:
		return "running"
	case libvirt.DomainBlocked:
		return "blocked"
	case libvirt.DomainPaused:
		return "paused"
	case libvirt.DomainShutdown:
		return "shutting down"
	case libvirt.DomainShutoff:
		return stateStopped
	case libvirt.DomainCrashed:
		return stateCrashed
	case libvirt.DomainPmsuspended:
		return "suspended"
	default:
		return "unknown"
	}
}
