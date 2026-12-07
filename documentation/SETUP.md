# Setting up Pademelon

This guide takes a working TrueNAS Scale box to a running Pademelon dashboard. Follow the steps in order, and run the check after each step.

| Step | What it gives you | Needed? |
|---|---|---|
| 1. Guest agent | Guest details: IP addresses, disk usage, OS version | Yes, for each VM you want details for |
| 2. Service account | Live snapshot lists, snapshot now, restore, delete | Only for snapshot features |
| 3. Container | The dashboard itself | Yes |
| 4. Token and actions | Power buttons, snapshot buttons | Optional |
| 5. Checks | Confirm it all works | Yes |

## Before you start

- A supported version of TrueNAS Scale:

  | Version | Support |
  |---|---|
  | 25.10.x | Tested — this is what Pademelon is built against |
  | 25.04.2 and newer point releases | Supported |
  | 25.04.0 / 25.04.1 | Not supported — those releases ran VMs on Incus, not libvirt, so Pademelon sees no VMs |
  | 24.10 and older | Used libvirt and should work, but untested |

- Your VMs already created.
- A way to reach the NAS: SSH, or a compose UI such as Dockge.
- Nothing on the TrueNAS host needs changing. Pademelon needs no new TrueNAS settings.

## Step 1 — Install the QEMU guest agent in each VM

The guest agent is a small program inside each VM. It answers Pademelon's questions: IP addresses, disk usage, OS version, and more. TrueNAS already puts the agent channel into every VM it creates — there is no setting to turn on. You only install the agent inside the guest.

### Linux VMs

SSH into the VM and run:

```bash
sudo apt update
sudo apt install qemu-guest-agent
sudo systemctl enable --now qemu-guest-agent
```

Check it runs:

```bash
systemctl status qemu-guest-agent
```

You want to see `active (running)`.

### Windows VMs

Windows gets the agent through the virtio-win guest tools:

1. In TrueNAS, add the **virtio-win ISO** to the VM as a CD-ROM device.
2. Inside Windows, open the mounted CD drive and run `virtio-win-guest-tools.exe`. Accept the defaults.
3. Reboot the VM. The agent shows up as the **QEMU Guest Agent** service.

Note: the memory column shows allocated RAM only for Windows guests. Its driver does not report guest memory stats — see [WINDOWS.md](WINDOWS.md).

### Check the agent

The fastest check is Step 5: a VM with the agent shows IP addresses and OS details on the dashboard within 30 seconds of the agent running. A VM without the agent still appears, labelled "agent not installed".

To check from the NAS side instead, SSH in and run (replace the VM name):

```bash
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' dumpxml <vm-name> | grep -A2 guest_agent
```

You want to see `state='connected'`.

## Step 2 — Create the TrueNAS service account (optional)

Pademelon can make and restore snapshots through the TrueNAS middleware. For that it needs a dedicated TrueNAS account with an API key. The account gets snapshot privileges only — reads, creates, rollbacks, deletes. It gets no pool-wide powers.

The recipe in [truenas-service-account.md](truenas-service-account.md) walks through it with copy-paste commands: create a group, attach the three snapshot roles, create the user, mint the API key. Note the key down when it prints — you use it in Step 4.

Skip this step if you want the dashboard read-only without snapshot features. Everything else works without it.

## Step 3 — Run the container

Use this compose file. Deploy it with `docker compose up -d`, or paste it into Dockge as a new stack:

```yaml
services:
  pademelon:
    image: ghcr.io/perkyquirky/pademelon:latest
    container_name: pademelon
    restart: unless-stopped
    ports:
      - "8088:8088"
    volumes:
      - /run/truenas_libvirt:/run/truenas_libvirt
    user: "0:0"
```

Three lines matter more than they look:

- **`volumes`** — gives the container the libvirt socket. Mount the directory (`/run/truenas_libvirt`), never the socket file inside it. libvirtd deletes and recreates the socket when it restarts, and a mounted file goes dead.
- **`user: "0:0"`** — the container reads the socket as root. Without this line, the header stays red.
- **`ports`** — the dashboard listens on port 8088.

**Check:** open `http://<your-nas-ip>:8088`. A table with all your VMs — running and stopped — appears within about 30 seconds. Stopped VMs show in the list; they do not vanish.

If the page does not load, check the container is running and read its logs.

## Step 4 — Optional: token, actions, snapshots

Out of the box, the dashboard is read-only. To turn on the power buttons and the snapshot buttons, add these lines to the compose file and redeploy:

```yaml
    environment:
      # Generate with: openssl rand -hex 32 — or use a password of your choice.
      - PADAMELON_TOKEN=change-me-to-your-generated-token
      # Unlocks the power actions. Requires the token above.
      - PADAMELON_ALLOW_ACTIONS=true
      # Unlocks the snapshot features. From Step 2.
      - TRUENAS_HOST=<your-nas-ip>
      - TRUENAS_API_KEY=<the-api-key-from-step-2>
```

Notes:

- The container refuses to start with actions on and no token. Buttons that stop VMs never exist unauthenticated.
- Enter the token once in the page header's "log in" button. You stay logged in for 30 days.
- The auth is for your local network. It is not designed to face the internet.
- The API key value stays visible in `docker inspect`. A secret file hides it; the full options, plus every adjustable parameter, live in the compose reference section of [README.md](README.md).

## Step 5 — Check it works

Open `http://<your-nas-ip>:8088` and go down the list:

| Check | Expected result |
|---|---|
| VM list | Every VM appears, including stopped ones. A stopped VM stays listed. |
| Agent details | VMs from Step 1 show IP addresses and OS version. Others say "agent not installed". |
| CPU column | Says "measuring…" for the first ~30 seconds, then shows usage. |
| Snapshot section | Present only if you did Step 2 and 4. Open a VM panel to see the list. |
| Action buttons | Present only with `PADAMELON_ALLOW_ACTIONS=true` and a token. |
| Logs | Roughly two lines a minute at the `info` level. |

## If something goes wrong

- **Page does not load** — check the container runs, then read its logs.
- **Header says "libvirt disconnected"** — the `user: "0:0"` line is missing from the compose file. Add it and redeploy.
- **Every VM says "agent not installed"** — go back to Step 1 and check the agent inside one VM. Give the dashboard up to 30 seconds after the agent starts.
- **Snapshot buttons missing** — the middleware integration is not configured, or the service account was skipped. Redo Step 2 and 4.
- **Container keeps restarting** — a startup refusal is a config error. The log line names the problem; the refusal rules in the compose reference section of [README.md](README.md) list every case.

More detail lives in [TROUBLESHOOTING.md](TROUBLESHOOTING.md).

## Related documents

- [../README.md](../README.md) — the project overview and feature list.
- [../docker-compose.yaml](../docker-compose.yaml) and [../docker-compose-examples.yaml](../docker-compose-examples.yaml) — compose files to copy.
- [truenas-service-account.md](truenas-service-account.md) — the service account recipe for Step 2.
- [README.md](README.md) — how Pademelon works, including the full compose parameter reference.
- [TROUBLESHOOTING.md](TROUBLESHOOTING.md) — fixes for common problems.
- [WINDOWS.md](WINDOWS.md) — notes for Windows guests.
