# Architecture

This page tells how Pademelon works inside, and why it is built this way. For the rules that CI checks, refer to [development.md](development.md).

## The parts

Pademelon is one Go binary in a `scratch` container. It uses no cgo and no libvirt C library. It has three direct dependencies: `go-libvirt` (the libvirt protocol in pure Go), `coder/websocket` (the TrueNAS websocket), and `ulikunitz/xz` (xz decompression).

| Package | What it does |
|---|---|
| `cmd/pademelon` | Flags, logs, the poll loop, the HTTP server. |
| `internal/libvirtsrc` | Connects to libvirt, reconnects, listens for agent events, and makes the snapshot of all VMs. Read-only. |
| `internal/agent` | The JSON protocol of the QEMU guest agent. |
| `internal/model` | The VM data and the cache that the web layer reads. |
| `internal/web` | The HTTP routes, the page (`index.html`), the console (`console.html`) and the translations. |
| `internal/actions` | All writes: the job store, power actions, snapshots, restores, create, edit, moves, guest jobs. |
| `internal/truenas` | The client for the TrueNAS middleware: JSON-RPC 2.0 over `wss`. |
| `internal/snapshots` | Gets the snapshot lists from TrueNAS when something asks. |
| `internal/schedule` | Reads the cron fields of TrueNAS tasks and the snapshot names that they make. |
| `internal/scheduler` | Runs the snapshot tasks that need a guest freeze. |
| `internal/trimloop` | Runs the trim schedule. |
| `internal/imagefetch` | Downloads images from a URL into the image location. |
| `internal/clocks` | Each timer of Pademelon. Refer to [configuration.md](configuration.md#timers). |

## The poll loop

One poller reads libvirt on a timer (30 seconds by default) and writes a snapshot of all VMs into a cache. The HTTP handlers only read the cache. Thus a request never starts a libvirt call, and a slow guest agent cannot make a slow page.

- Before it calls the agent of a VM, the poller reads the state of the agent channel from the VM definition. A VM without a connected agent is skipped, so it costs no timeout.
- libvirt sends an event when an agent connects or disconnects. The event asks the poll loop for an early poll. The same request path serves the refresh button and finished jobs. A request within 5 seconds of the last poll is ignored. The loop decides when to poll, not the request.
- The poller is the only writer of the cache, and the only source of truth about the state of a VM.

The snapshot list is the one exception: Pademelon gets it from TrueNAS when something asks, not on the timer. The TrueNAS query is too slow for a timer. Refer to [snapshots.md](snapshots.md#the-snapshot-list).

## Jobs

Each write is a job in `internal/actions`. The request that submits a job returns at once. The job runs in the background with a time limit, and it asks for an early poll when it ends. The page shows "requested", never "done". The next poll shows the real state.

This is necessary, not a style choice. On a real Windows guest, the agent-mode shutdown of libvirt blocked for about 58 seconds.

A job with more than one phase reports each step. The page shows the steps as a row of pills in a progress dialog, and a strip in the VM panel shows the same steps, so a closed dialog loses nothing. Examples of steps: **shut down → confirm off → roll back** for a staged restore, **prepare guest → take snapshot → resume guest** for a snapshot.

The job list is in memory only. A finished job stays for one hour. Pademelon has no database: TrueNAS stores the tasks, the trim schedule and the snapshots, and the browser stores the settings.

## The TrueNAS connection

With the address of TrueNAS and an API key, Pademelon opens a second connection: JSON-RPC 2.0 over `wss://<host>/api/current`. It logs in with `auth.login_ex` and the `API_KEY_PLAIN` mechanism. TrueNAS removed its REST API, so this is the only supported API.

- A background loop pings TrueNAS every 60 seconds, so the status in the footer stays true. After a failure, it connects again with a pause.
- Pademelon reads the roles of the key after the login. It stays locked until the key has `FULL_ADMIN`. One check in `internal/web/gate.go` covers each API route. Refer to [access.md](access.md#the-truenas-api-key).
- There are two credentials with two jobs. The login token controls who uses Pademelon. The API key gives Pademelon access to the NAS. You can revoke each one alone. If Pademelon is compromised, the attacker has full control of the NAS until you revoke the key.

What goes where:

| Work | Path | Why |
|---|---|---|
| Guest data, power actions | libvirt | Fast, and continues to work during a TrueNAS outage. |
| Start | TrueNAS `vm.start` | TrueNAS writes the VM definition from its device list before the start. |
| Create, edit, devices, delete | TrueNAS | TrueNAS writes each VM definition again at each start, so a libvirt change would be lost. |
| Snapshots, zvols, tasks, images | TrueNAS | These are storage, which TrueNAS owns. |

## Design decisions

- **No `guest-exec`.** Refer to [guest-agent.md](guest-agent.md#why-there-is-no-guest-exec).
- **No uptime.** It needs `guest-exec`.
- **No database.** TrueNAS already stores tasks, jobs and snapshots. A second store would copy it and could disagree with it.
- **No libvirt snapshots.** Pademelon uses ZFS zvol snapshots, which TrueNAS shows and manages.
- **Reboot never forces a VM off.** If the guest does not stop, the job ends with a timeout and leaves the VM as it is.
- **The login is for a LAN.** It is one shared token, not user accounts. Refer to [access.md](access.md).

## How other hypervisors do it

In September 2026, the source code of Proxmox, Cockpit and XCP-ng was read to check the design of Pademelon. All of them use one poller, cheap host-side data first, a cache that readers only read, hard timeouts on guest calls, and events where events exist. They are different in where they put the line between polls and events.

| | Who polls | Cadence | Agent state | Agent data | A stuck guest costs |
|---|---|---|---|---|---|
| Proxmox | `pvestatd`, on the server | 10s; the agent is never polled | the config flag; a 3s ping on request | on request, over QMP | the QMP channel of one VM, up to its timeout |
| Pademelon | the poll loop, on the server | 30s, plus early polls | the channel state in the XML, then a 5s ping | in each poll, after a ping | one agent timeout per poll |
| Cockpit | the browser | events for state; usage every 10s for a visible tab and 20 VMs or fewer | not tracked | on request; the agent is one of three sources | one call in the browser |
| XCP-ng | nobody | the guest pushes about every 60s | the writes of the agent | pushed by the guest | nothing |

What Pademelon took: the agent lifecycle event of libvirt, so a new agent shows in about 5 seconds.

What Pademelon did not take:

- **Agent data on request**, as Cockpit does. It would put libvirt calls on request paths and break the rule that the poller is the only source of truth.
- **A diff before each cache write**, as XCP-ng does. The cache is small and written once every 30 seconds.
- **Polls only while a page is open**, as Cockpit does. A server cannot see browser tabs, and the cost at home-NAS scale is low.

Cockpit also starts the balloon statistics timer of QEMU in each VM, the same as the `-stats-period` setting of Pademelon.
