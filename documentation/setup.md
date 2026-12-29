# Set up Pademelon

This guide takes a working TrueNAS Scale host to a running Pademelon dashboard. Do the steps in order, and do the check at the end of each step.

| Step | What it gives you | Needed? |
|---|---|---|
| 1. Guest agent | Guest data: IP addresses, disk usage, OS version | Yes, for each VM that you want guest data for |
| 2. TrueNAS API key | The connection to TrueNAS | Yes |
| 3. Login token | The login of the dashboard | Yes |
| 4. Container | The dashboard | Yes |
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
- You need an administrator account on TrueNAS. You do not change a setting in TrueNAS.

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

## Step 2 — Make a TrueNAS API key

Pademelon needs an API key with `FULL_ADMIN`. Follow [truenas-service-account.md](truenas-service-account.md). Put the key in `truenas_api_key.txt`, in the folder of your compose file. The file holds one line.

## Step 3 — Make a login token

Make a token with `openssl rand -hex 32`. The token must have 16 characters or more. Put it in `pademelon_token.txt`, next to the key file. The file holds one line.

## Step 4 — Run the container

Use this compose file. Set `TZ`, `TRUENAS_HOST` and `TRUENAS_USER` for your NAS. Then deploy it with `docker compose up -d`, as a TrueNAS custom app, or as a stack in Dockge:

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
    environment:
      - TZ=Europe/London
      - PADAMELON_LISTEN=:8088
      - TRUENAS_HOST=192.168.1.100
      - TRUENAS_USER=truenas_admin
      - TRUENAS_API_KEY_FILE=/run/secrets/truenas_api_key
      - PADAMELON_TOKEN_FILE=/run/secrets/pademelon_token
      - PADAMELON_ALLOW_ACTIONS=true
    secrets:
      - pademelon_token
      - truenas_api_key

secrets:
  pademelon_token:
    file: ./pademelon_token.txt
  truenas_api_key:
    file: ./truenas_api_key.txt
```

In the TrueNAS custom app screen, give the full path of each secret file, for example `/mnt/tank/apps/pademelon/pademelon_token.txt`.

You can give the values in the compose file, with `PADAMELON_TOKEN` and `TRUENAS_API_KEY`. That way is simpler, but `docker inspect` shows the values. Pademelon does not start with the example token `change-me-to-your-generated-token`.

`PADAMELON_ALLOW_ACTIONS=true` turns on the buttons that change VMs. Remove the line for a read-only dashboard.

These lines are more important than they look:

- **`TZ`** is the clock for freeze tasks, trims and snapshot names. Set it to the time zone of the NAS. Without it, Pademelon uses UTC, and the schedules run at the wrong local time.
- **`volumes`** gives the container the libvirt socket. TrueNAS puts the socket in `/run/truenas_libvirt`, not in the usual `/var/run/libvirt`. Mount the directory, not the socket file. libvirtd deletes and makes the socket again when it restarts, and a mounted file then points at nothing.
- **`user: "0:0"`** lets the container open the socket. Without this line, the header stays red. [access.md](access.md#the-libvirt-socket) tells why Pademelon needs this access.
- **`ports`** publishes the dashboard on port 8088. To use a different port on the NAS, change only the left side, for example `"9000:8088"`.
- **`PADAMELON_LISTEN`** sets the port in the container. Most setups do not need a change. If you change it, change the right side of the `ports` line to match, for example `PADAMELON_LISTEN=:9000` and `"9000:9000"`. The healthcheck follows the variable. Version 2.0 and older ignore it.

The repository has two compose files. [docker-compose.yaml](../docker-compose.yaml) is the file above. [docker-compose-examples.yaml](../docker-compose-examples.yaml) shows each option. [configuration.md](configuration.md) lists all settings.

**Check:** open `http://<nas-address>:8088`. A list of all your VMs, running and stopped, shows within about 30 seconds. Then click **log in** in the page header and give the token.

## Step 5 — Check it works

Do these checks:

| Check | Expected result |
|---|---|
| VM list | Each VM shows, also the stopped VMs. |
| Agent data | The VMs from step 1 show IP addresses and an OS. Other VMs show "agent not installed". |
| CPU column | Shows "measuring" for about 30 seconds, then the usage. |
| Footer | Shows "TrueNAS connected", and "actions enabled" if you turned on the actions. |
| Settings dialog | The dataset pickers list your datasets. Choose the image location and the zvol location. The create wizard and the images dialog use them. |

If the page shows a reason in place of the VMs, or a check fails, refer to [troubleshooting.md](troubleshooting.md).

## Dashboard icons

To add Pademelon to a dashboard, use an icon from [`images/icons/`](../images/icons/). Each icon has a transparent background.

| File | Colours |
|---|---|
| `pademelon.svg`, `pademelon.png` | The colours of the mascot in the browser tab. |
| `pademelon_dark.svg`, `pademelon_dark.png` | Black and white only. |

The PNG files are 512 × 512 pixels.
