# Configuration

This page lists each setting of Pademelon and each timer that it runs on. The source of truth is `cmd/pademelon/main.go` for the settings and `internal/clocks/clocks.go` for the timers. If you change a default there, change this page too.

## Settings

Most settings are command-line flags. Some flags also read an environment variable, so that you can set them in the `environment` block of a compose file. A flag wins over its variable. For the token and the API key, a `_FILE` variable gives the path to a Docker secret, so the value stays out of the compose file and out of `docker inspect`.

| Flag | Variable | Default | What it sets |
|---|---|---|---|
| `-listen` | `PADAMELON_LISTEN` | `:8088` | The address that the dashboard listens on, for example `:9000`. Use the variable, so that the healthcheck probes the same port. |
| `-socket` | — | `/run/truenas_libvirt/libvirt-sock` | The path to the libvirt socket. |
| `-interval` | — | `30s` | How often Pademelon polls libvirt. Refer to [Timers](#timers). |
| `-agent-timeout` | — | `5s` | The longest time for one guest agent command. |
| `-stats-period` | — | `10s` | How often QEMU collects the memory statistics in each guest. `0s` shows the allocated RAM only. |
| `-concurrency` | — | `0` | How many VMs a poll queries at the same time. `0` gives one worker to each VM. A positive value sets a limit, for many VMs or slow storage. |
| `-theme` | — | `indigo-night` | The default colour theme. Refer to [interface.md](interface.md#themes). |
| `-auth-token` | `PADAMELON_TOKEN`, `PADAMELON_TOKEN_FILE` | none, necessary | The login token. Refer to [access.md](access.md#the-login-token). |
| `-allow-actions` | `PADAMELON_ALLOW_ACTIONS` | `false` | Turns on the routes that change VMs. |
| `-truenas-host` | `TRUENAS_HOST` | none, necessary | The address of the TrueNAS middleware, for example `192.168.1.100`. |
| `-truenas-user` | `TRUENAS_USER` | `pademelon` | The TrueNAS account that owns the API key. |
| `-truenas-api-key` | `TRUENAS_API_KEY`, `TRUENAS_API_KEY_FILE` | none, necessary | The TrueNAS API key, with `FULL_ADMIN`. Refer to [truenas-service-account.md](truenas-service-account.md). |
| `-truenas-ca-file` | — | empty (no check) | A CA bundle to check the certificate of TrueNAS. Without it, Pademelon does not check the certificate and logs a warning. |
| `-trim-schedule` | `PADAMELON_TRIM_SCHEDULE` | empty (off) | A cron line for the trim of all VMs, for example `0 3 * * 0`. A schedule that you set in the page wins. Refer to [tasks.md](tasks.md#the-trim-schedule). |
| `-image-url-allow-lan` | `PADAMELON_IMAGE_URL_ALLOW_LAN` | `false` | Lets image downloads connect to private LAN addresses. Refer to [images.md](images.md#download-from-a-url). |
| `-snapshot-auto-refresh` | `PADAMELON_SNAPSHOT_AUTO_REFRESH` | `0s` (off) | How often an open VM panel gets its snapshot list again. The minimum is `30s`. Refer to [snapshots.md](snapshots.md#the-snapshot-list). |
| `-log-level` | `PADAMELON_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. Upper case also works. Refer to [Logs](#logs). |
| `-log-format` | `PADAMELON_LOG_FORMAT` | `text` | `text` or `json`. |
| `-version` | — | — | Shows the version, then stops. |
| `-healthcheck` | — | — | Probes a running Pademelon and stops with 0 or 1. The Dockerfile uses it. |

Give a flag to the container in the `command` block of the compose file:

```yaml
    command:
      - "-theme=dracula"
      - "-log-level=debug"
```

Rules for the values:

- `-interval`, `-agent-timeout` and `-stats-period` are Go durations with a unit: write `5s`, not `5`. A value below one second is refused, because libvirt takes whole seconds. `-stats-period=0s` is the one exception.
- A boolean variable takes `true`, `false`, `1` or `0`. Other values stop the start with an error.
- To change the port in the container, set `PADAMELON_LISTEN`. The healthcheck reads it too. The healthcheck does not see the `-listen` flag, so with the flag Docker probes the old port. After you change the port, change the right side of the `ports` line too.

Without a login token, a TrueNAS address or an API key, Pademelon starts in setup mode. Refer to [access.md](access.md#the-truenas-api-key).

Pademelon refuses to start for these settings. The log line tells the problem:

- A token shorter than 16 characters, or the example value `change-me-to-your-generated-token`.
- `-snapshot-auto-refresh` between `0s` and `30s`.
- A theme name that does not exist.
- A cron line that is not valid.

The container time zone comes from `TZ`, for example `TZ=Europe/London`. Set it to the time zone of the NAS. Without it, Pademelon uses UTC. Freeze tasks and the trim schedule run on this clock, and snapshot names use it.

## Logs

Logs go to stdout, so TrueNAS and Dockge show them. A problem that repeats in each poll logs one line when it starts and one line when it stops, not one line for each poll.

| Level | What it shows |
|---|---|
| `error` | Failures that stop a feature, for example a poll that cannot reach libvirt. |
| `warn` | Problems to look at: a VM that does not respond, a slow poll (5s or more), a guest agent that stops, a failed login. |
| `info` | The start, connections, each submitted action and its result, scheduled runs, and changes in the number of VMs. A normal poll writes no line. |
| `debug` | All of the above, and: each poll with its slowest VM, each step of a job, each TrueNAS middleware call with its time and error, each read from libvirt or the guest agent that fails, and each HTTP request that fails or changes something. |

Use `debug` to find a problem, then set the level back to `info`. The debug log does not contain the token, the API key, guest passwords or the parameters of a TrueNAS call. A successful HTTP read, for example the refresh of the page every 1.5s, writes no line.

To turn on debug logs, add this line to the `environment` block of the compose file, then restart the container:

```yaml
      - PADAMELON_LOG_LEVEL=debug
```

## Timers

The settings above control how fresh the data is. The other timers stop one bad thing from stopping the process. They are constants, not flags, on purpose.

### Freshness

| Timer | Default | What it does |
|---|---|---|
| Poll interval | 30s (`-interval`) | How often the poller queries libvirt. CPU usage is the difference between two polls, so the CPU column shows "measuring" until the second poll. |
| Page refresh | 1.5s | How often the page reads `/api/vms`. It reads the cache, so a fast refresh costs libvirt nothing. `REFRESH_MS` in `index.html` sets it, and a test makes sure that it agrees with `clocks.UIRefresh`. |
| Balloon statistics | 10s (`-stats-period`) | Starts the collection timer of QEMU in each guest, so the memory values change. |
| Balloon age limit | 5 min | Pademelon ignores memory values older than this and shows the allocated RAM. A start warning shows if `-stats-period` is too near this limit. |
| Agent command | 5s (`-agent-timeout`) | The longest time for one agent command, so one stuck VM cannot stop a poll. |
| Poll request limit | 5s | The refresh button, finished jobs and agent events ask for an early poll. A request within 5s of the last poll is ignored, so they cannot flood libvirt. |

The cache has no expiry. If a poll fails, the page shows the last data, marked as old, until a poll works.

### Failure limits

| Timer | Default | What it does |
|---|---|---|
| Docker healthcheck | every 30s, 5s timeout, 10s start time, 3 tries | Container health. A test makes sure that the timeout is longer than the probe timeout. |
| Probe timeout | 3s | The `-healthcheck` probe stops before Docker stops it. |
| HTTP header read | 10s | Protects the server from slow clients. |
| Server stop | 5s | How long a stop waits for open requests. |
| Login cookie | 30 days | How long a browser stays logged in. |
| Login delay | 0.5s to 30s, doubled each time | The delay after each wrong token, for each address. A correct login resets it. |
| Action | 10s | The longest time for one power action. |
| Force off | 60s | The longest time for one force off. libvirt sends SIGKILL after 10s, and stops its wait after 40s, plus 2s for each passthrough device. |
| Abandoned call | 10 min | After a job reaches its time limit, its libvirt call can continue. Until the call returns, Pademelon refuses new actions on that VM. After this time it accepts them again. |
| Slow poll | 5s | A poll or one VM that takes this long logs a warning. |
| VM poll budget | 20s | How long one poll waits for the libvirt calls of one VM. After this time, the VM shows "not responding", and the other VMs get new data. |
| Job history | 1h | How long a finished job stays in the job list. |
| Reboot wait | 3 min | How long a reboot or a staged restore waits for the guest to stop. |
| Shutdown repeat | 20s | How often a waiting job sends the shutdown again. Some guests ignore the first one. |
| Middleware request | 10s | The longest time for one TrueNAS request. |
| Middleware keepalive | 60s | How often Pademelon pings TrueNAS, so the status stays true. |
| Middleware reconnect | 30s | The pause between two connection tries after a failure. |
| Middleware retry minimum | 5s | The shortest pause before a reconnect after a connection closes. |
| Snapshot list budget | 30s | The longest time to get the snapshot list of one VM. |
| Snapshot list minimum gap | 5s | The shortest time between two snapshot list requests for the same VM. |
| Snapshot connection wait | 3s | How long a snapshot list request waits for a new TrueNAS connection. |
| Snapshot auto-refresh minimum | 30s | The smallest `-snapshot-auto-refresh` value. |
| Snapshot job | 90s | The longest time for one snapshot job. The thaw always runs. |
| Freeze limit | 60s | The longest time that a guest can stay frozen. After this, Pademelon thaws it. |
| VM create | 120s | The longest time for one create or clone job. A job past the limit continues in the background, and the poller shows the result. |
| VM start | 60s | The longest time for a VM start through the middleware. |
| Zvol move | 24h | The longest time for a zvol move, which can copy a full disk. |
| Trim | 10 min | The longest time for the trim of one VM. |
| Image upload | 1h | The longest time for one upload from the browser. |
| Image download | 6h | The longest time for one download from a URL. |
