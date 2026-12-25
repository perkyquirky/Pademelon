# Access, tiers and login

This page tells what each level of access gives, how the login works, and why the container needs its permissions.

CAUTION: Pademelon is for a home LAN. Do not make port 8088 reachable from the internet. The login is not designed for that.

## Tiers

Pademelon has three tiers. The TrueNAS API key sets the tier. Use the lowest tier that gives you the features that you want.

| Tier | You need | You get |
|---|---|---|
| 1 — view | No TrueNAS key | The VM list, the guest data, the raw XML and the refresh button. With actions on: power actions, trim and clock sync. |
| 2 — snapshots | A TrueNAS key with the three `SNAPSHOT_*` roles | Tier 1, and the snapshot list of each VM. With actions on: snapshots with the guest freeze, restore and delete. |
| 3 — full | A TrueNAS key with `FULL_ADMIN`, and a login token | Tier 2, and the console, the images dialog, the settings pickers and the tasks dialog. With actions on: VM create, clone, edit and delete, devices, scheduled snapshot tasks, zvol moves, the trim schedule in the page, guest passwords and SSH keys. |

Some rules:

- "Actions on" means `PADAMELON_ALLOW_ACTIONS=true` and a token. Without it, no route that changes a VM exists.
- A `FULL_ADMIN` key without a token gives tier 2. Without a token, each device on the LAN could control the NAS. The footer tells you why the tier is lower.
- A key without `FULL_ADMIN` gives tier 2, also if it has more roles than the three snapshot roles.
- The server checks the tier on each route. A hidden button is not the only protection.

[truenas-service-account.md](truenas-service-account.md) tells how to make the key for each tier.

CAUTION: At tier 3, the login token can set the password of a user in each guest that has the agent, and can add SSH keys. Thus the token gives root access to these guests. Keep the token as secret as a root password.

## The login token

Without a token, the dashboard is open to each device on the LAN, and it is read-only. With a token, the routes that change a VM or show a secret need the login. The VM list stays open without a login, by design.

1. Make a token with `openssl rand -hex 32`, or use a password that you choose. It must have 16 characters or more.
2. Give the token to the container. Use one of these, in this order of priority:
   - the `-auth-token` flag;
   - the `PADAMELON_TOKEN` variable;
   - the `PADAMELON_TOKEN_FILE` variable, with the path to a Docker secret.
3. Click **log in** in the page header and give the token. A password manager can keep it.

The start log tells where the token came from, never the value. If no token is set, the start log shows a warning.

How the login works:

- The browser sends the token one time, as an `Authorization: Bearer` header.
- The server answers with the `pademelon_session` cookie. The cookie is `HttpOnly` and `SameSite=Lax`, and it stays for 30 days. It is `Secure` when the request came over HTTPS.
- The server keeps no sessions. The cookie value is the token. When you change the token and restart the container, each cookie stops working.
- **log out** deletes the cookie in that browser only. To log out each browser, change the token.
- After a wrong token, the server waits longer for each new try from the same address: from 0.5s up to 30s. A correct login resets the delay.
- Each route that changes something also needs the `X-Requested-With` header. A script on another site cannot send that header without a CORS check, which Pademelon never answers.

The token travels in clear text on plain HTTP. If you do not trust the network, put Pademelon behind a reverse proxy with HTTPS.

## Actions

Set `PADAMELON_ALLOW_ACTIONS=true` (or `-allow-actions`) to turn on the routes that change VMs. Pademelon refuses to start with actions on and no token, so buttons that stop VMs never exist without a login.

An action is a job. The request returns at once, and the job runs in the background with a time limit. The page shows "requested", and the next poll shows the real state of the VM. The job list in the page shows the steps of each job. Refer to [architecture.md](architecture.md#jobs).

## The libvirt socket

The container runs as root and has a read-write libvirt connection. Thus it can control your VMs.

libvirt classes each guest agent command as a write. TrueNAS also has a read-only socket, `libvirt-sock-ro`, but it refuses agent commands with `operation forbidden: read only prevents virDomainQemuGuestAgentCommand`. Without agent commands, Pademelon cannot get IP addresses, disk usage or the OS version. Thus the read-only socket is not an option.

This is the same type of trust as a `docker.sock` mount for Portainer, which is a usual TrueNAS setup.

The code limits what the connection does:

- Only `internal/actions` calls libvirt verbs that change a VM, and only seven reviewed verbs. Only `internal/actions` sends agent commands that change a guest. CI fails the build if a change breaks these rules. Refer to [development.md](development.md#rules-that-ci-checks).
- `guest-exec` is not in Pademelon and must never be added. Refer to [guest-agent.md](guest-agent.md#why-there-is-no-guest-exec).

## Pademelon and TrueNAS together

Pademelon and the TrueNAS UI can run at the same time. TrueNAS watches the libvirt events, so a VM that Pademelon starts or stops shows the new state in the TrueNAS UI too.

Who does what:

- **Power actions** go to libvirt directly. **Start** goes through TrueNAS (`vm.start`) when TrueNAS is connected with a `FULL_ADMIN` key. TrueNAS then writes the VM definition from its device list and checks the free memory before the start. Without such a key, a start goes to libvirt, and TrueNAS does not check the memory. If your VMs are near the RAM limit of the host, check the free memory before you start a large VM.
- **Configuration** (create, edit, devices, delete) goes through TrueNAS only. TrueNAS writes each VM definition again from its own database at each start, so a change made in libvirt would be lost.
- **Storage** (snapshots, restore, zvols, tasks) goes through TrueNAS only.
- **Reboot** does not force a VM off. The TrueNAS restart forces the VM off if it does not stop in time. Pademelon ends the job with a timeout message instead, and does not touch the VM. You then choose to force it off or wait.

## TrueNAS 27

TrueNAS 27 changed how it uses libvirt:

- The name of a libvirt domain is the UUID of the VM. Before TrueNAS 27, the name was `<vm_id>_<vm_name>`.
- TrueNAS defines a domain only when the VM starts. libvirt does not have a VM that did not start since TrueNAS defined it last.
- The domain of a stopped VM shows the configuration of its last start.

Pademelon gets the missing data from the VM list of TrueNAS (`vm.query`). This needs an API key with `FULL_ADMIN`, or a scoped key with `VM_READ`.

| Connection to TrueNAS | VM list on TrueNAS 27 | Start of a VM |
|---|---|---|
| `FULL_ADMIN` key | All VMs | Through TrueNAS |
| Scoped key with `VM_READ` | All VMs | Through libvirt, only for a VM that libvirt has |
| No key, or a scoped key without `VM_READ` | Only the VMs that libvirt has, with no TrueNAS id | Through libvirt |

Without the VM list, a snapshot of a stopped VM uses the disks of its last start. A disk that you added or moved after that start is not in the snapshot. Give a scoped key the `VM_READ` role.

A start through libvirt does not run the start steps of TrueNAS. Use it only when you cannot use a `FULL_ADMIN` key.
