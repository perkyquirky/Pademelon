# Set up Pademelon

This guide takes a working TrueNAS Scale host to a running Pademelon dashboard. Do the steps in order, and do the check at the end of each step.

| Step | What it gives you | Needed? |
|---|---|---|
| 1. Guest agent | Guest data: IP addresses, disk usage, OS version | Yes, for each VM that you want guest data for |
| 2. Container | The dashboard | Yes |
| 3. Token and actions | Power buttons, trim, clock sync | Optional |
| 4. TrueNAS API key | Snapshots (tier 2), or create, edit, images and tasks (tier 3) | Optional |
| 5. Checks | A test that all of it works | Yes |

## Before you start

- A supported version of TrueNAS Scale:

  | Version | Support |
  |---|---|
  | 27.x | Made from the source code of TrueNAS 27.0.1. Not tested on a TrueNAS 27 system. It needs a build of Pademelon after 1.1.1. Refer to [access.md](access.md#truenas-27). |
  | 25.10.x | Tested. Pademelon is built against this version. |
  | 25.04.2 and later 25.04 releases | Supported. |
  | 25.04.0 and 25.04.1 | Not supported. These releases run VMs on Incus, not libvirt, so Pademelon sees no VMs. |
  | 24.10 and older | These releases use libvirt and can work. They are not tested. |

- The container must run on the TrueNAS host. It reads a unix socket that is only on that host.
- A way to reach the NAS: SSH, or a compose UI such as Dockge.
- You do not change a setting in TrueNAS for steps 1 to 3.

## Step 1 — Install the QEMU guest agent in each VM

The guest agent is a small program inside each VM. It answers the questions of Pademelon: IP addresses, disk usage, OS version and more. TrueNAS puts the agent channel into each VM that it creates, and has no setting for it. You install only the agent inside the guest. [guest-agent.md](guest-agent.md) tells what the agent gives you.

### Linux VMs

Open a shell in the VM and run these commands:

```bash
sudo apt update
sudo apt install qemu-guest-agent
sudo systemctl enable --now qemu-guest-agent
```

Make sure that the agent runs:

```bash
systemctl status qemu-guest-agent
```

The output must show `active (running)`. Other distributions use their own package manager. The package name is `qemu-guest-agent` on most of them.

### Windows VMs

Windows gets the agent from the virtio-win guest tools:

1. In TrueNAS, add the **virtio-win ISO** to the VM as a CD-ROM device.
2. In Windows, open the CD drive and run `virtio-win-guest-tools.exe`. Accept the defaults.
3. Restart the VM. The agent shows as the **QEMU Guest Agent** service.

For the memory column, Windows also needs the balloon driver. Refer to [troubleshooting.md](troubleshooting.md#windows-ram-not-reporting).

### Check the agent

The dashboard shows the IP addresses and OS of a VM with the agent within 30 seconds. A VM without the agent shows "agent not installed".

To check from the NAS, open a shell on the NAS and run this command. Replace `<vm-name>` with the libvirt name of the VM, for example `1_alpha`:

```bash
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' dumpxml <vm-name> | grep -A2 guest_agent
```

The output must show `state='connected'`.

## Step 2 — Run the container

Use this compose file. Deploy it with `docker compose up -d`, as a TrueNAS custom app, or as a stack in Dockge:

```yaml
services:
  pademelon:
    # latest is the newest stable release. Use :nightly for the newest build. Refer to documentation/releases.md.
    image: ghcr.io/perkyquirky/pademelon:latest
    container_name: pademelon
    restart: unless-stopped
    ports:
      - "8088:8088"
    volumes:
      - /run/truenas_libvirt:/run/truenas_libvirt
    user: "0:0"
```

Three lines are more important than they look:

- **`volumes`** gives the container the libvirt socket. TrueNAS puts the socket in `/run/truenas_libvirt`, not in the usual `/var/run/libvirt`. Mount the directory, not the socket file. libvirtd deletes and makes the socket again when it restarts, and a mounted file then points at nothing.
- **`user: "0:0"`** lets the container open the socket. Without this line, the header stays red. [access.md](access.md#the-libvirt-socket) tells why Pademelon needs this access.
- **`ports`** publishes the dashboard on port 8088.

The repository has two more compose files. [docker-compose.yaml](../docker-compose.yaml) runs tier 2 with actions on: the result of steps 2 to 4. [docker-compose-examples.yaml](../docker-compose-examples.yaml) shows each option. [configuration.md](configuration.md) lists all settings.

**Check:** open `http://<nas-address>:8088`. A list of all your VMs, running and stopped, shows within about 30 seconds.

## Step 3 — Optional: token and actions

Without this step, the dashboard is read-only. To get the power buttons, trim and clock sync, give the container a login token and turn on the actions.

Make a token with `openssl rand -hex 32`. The token must have 16 characters or more. Give it to the container in one of two ways. Both work.

**A secret file.** `docker inspect` does not show the value. [docker-compose.yaml](../docker-compose.yaml) uses this way. Put the token in `pademelon_token.txt`, next to the compose file. The file holds one line. Then add these lines to the compose file:

```yaml
    environment:
      - PADAMELON_TOKEN_FILE=/run/secrets/pademelon_token
      - PADAMELON_ALLOW_ACTIONS=true
    secrets:
      - pademelon_token

secrets:
  pademelon_token:
    file: ./pademelon_token.txt
```

In the TrueNAS custom app screen, give the full path of the file, for example `/mnt/tank/apps/pademelon/pademelon_token.txt`.

**The value in the compose file.** This way is simpler, but `docker inspect` shows the value. Add these lines to the compose file. Replace the example value with your token. Pademelon does not start with the example value:

```yaml
    environment:
      - PADAMELON_TOKEN=change-me-to-your-generated-token
      - PADAMELON_ALLOW_ACTIONS=true
```

Deploy the compose file again. Then click **log in** in the page header and give the token. [access.md](access.md) tells how the token and the actions work.

## Step 4 — Optional: TrueNAS API key

A TrueNAS API key gives the snapshot features (tier 2), or all features (tier 3). Follow [truenas-service-account.md](truenas-service-account.md). Then add the host and the key to the compose file:

```yaml
    environment:
      - TRUENAS_HOST=<nas-address>
      - TRUENAS_API_KEY_FILE=/run/secrets/truenas_api_key
    secrets:
      - truenas_api_key

secrets:
  truenas_api_key:
    file: ./truenas_api_key.txt
```

Put the API key in `truenas_api_key.txt`, next to the compose file. The file holds one line. Add the two lines in `environment` to the lines from step 3. If step 3 also uses a secret file, put both secrets in each `secrets` block. In the TrueNAS custom app screen, give the full path of the file, for example `/mnt/tank/apps/pademelon/truenas_api_key.txt`.

For tier 3, choose the image location and the zvol location in the **settings** dialog. The create wizard and the images dialog use them.

## Step 5 — Check it works

Open `http://<nas-address>:8088` and do these checks:

| Check | Expected result |
|---|---|
| VM list | Each VM shows, also the stopped VMs. |
| Agent data | The VMs from step 1 show IP addresses and an OS. Other VMs show "agent not installed". |
| CPU column | Shows "measuring" for about 30 seconds, then the usage. |
| Footer | Shows "actions enabled" after step 3, and "TrueNAS connected" after step 4. If the key allows more than you get, the footer tells why. |
| Snapshot block | Shows in a VM panel only after step 4. |
| Action buttons | Show only after step 3. |

If a check fails, refer to [troubleshooting.md](troubleshooting.md).

## Dashboard icons

To add Pademelon to a dashboard, use an icon from [`images/icons/`](../images/icons/). Each icon has a transparent background.

| File | Colours |
|---|---|
| `pademelon.svg`, `pademelon.png` | The colours of the mascot in the browser tab. |
| `pademelon_dark.svg`, `pademelon_dark.png` | Black and white only. |

The PNG files are 512 × 512 pixels.
