# Access and login

This page tells what Pademelon needs, how the login works, and why the container needs its permissions.

CAUTION: Pademelon is for a home LAN. Do not make port 8088 reachable from the internet. The login is not designed for that.

## The TrueNAS API key

Pademelon has one level of access. It needs these three things:

- the address of TrueNAS, in `TRUENAS_HOST`;
- a TrueNAS API key with `FULL_ADMIN`;
- a login token.

If one is missing, Pademelon starts in setup mode. The page and the log name the missing setting. Pademelon shows no VMs, and the container shows as not healthy.

[truenas-service-account.md](truenas-service-account.md) tells how to make the key.

CAUTION: The key can change all of your NAS through the API. The login token controls who uses Pademelon, and thus the key. The token can also set the password of a user in each guest that has the agent, and can add SSH keys. Keep the key and the token as secret as the TrueNAS admin password.

Pademelon asks TrueNAS for the roles of the key after each login. Until TrueNAS confirms `FULL_ADMIN`, Pademelon is locked:

- The page shows no VMs and no buttons. It shows the reason, and the error of TrueNAS when there is one.
- Each API route answers with an error. Only the routes for the login and for the reason answer.
- No scheduled snapshot or trim starts.

After TrueNAS confirmed the key, a lost connection does not lock Pademelon. The VM list and the power actions continue to work through libvirt. If TrueNAS refuses the key at a later login, Pademelon locks again. A restart of the container during a TrueNAS outage keeps it locked until the connection comes back.

## The login token

The token is necessary. These need the login:

- each change to a VM or to the NAS;
- the console and the edit dialog, because they show the console password;
- the lists of datasets, ISOs, disk images and snapshot tasks.

The VM list, the guest data, the raw XML and the snapshots of each VM stay open without a login, by design. The raw XML and the disk list show the zvol paths of the VM.

1. Make a token with `openssl rand -hex 32`, or use a password that you choose. It must have 16 characters or more.
2. Give the token to the container. Use one of these, in this order of priority:
   - the `-auth-token` flag;
   - the `PADAMELON_TOKEN` variable;
   - the `PADAMELON_TOKEN_FILE` variable, with the path to a Docker secret.
3. Click **log in** in the page header and give the token. A password manager can keep it.

The start log tells where the token came from, never the value.

How the login works:

- The browser sends the token one time, as an `Authorization: Bearer` header.
- The server answers with the `pademelon_session` cookie. The cookie is `HttpOnly` and `SameSite=Lax`, and it stays for 30 days. It is `Secure` when the request came over HTTPS.
- The server keeps no sessions. The cookie value is the token. When you change the token and restart the container, each cookie stops working.
- **log out** deletes the cookie in that browser only. To log out each browser, change the token.
- After a wrong token, the server waits longer for each new try from the same address: from 0.5s up to 30s. A correct login resets the delay.
- Each route that changes something also needs the `X-Requested-With` header. A script on another site cannot send that header without a CORS check, which Pademelon never answers.

The token travels in clear text on plain HTTP. If you do not trust the network, put Pademelon behind a reverse proxy with HTTPS.

## Actions

Set `PADAMELON_ALLOW_ACTIONS=true` (or `-allow-actions`) to turn on the routes that change VMs. Without it, the dashboard is read-only: it has no power buttons and no edit buttons.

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

- **Power actions** go to libvirt directly. **Start** goes through TrueNAS (`vm.start`). TrueNAS then writes the VM definition from its device list and checks the free memory before the start.
- **Start during a TrueNAS outage** goes to libvirt. A start through libvirt does not run the start steps of TrueNAS. TrueNAS does not check the memory, and a change that you made in TrueNAS since its last start is not in this boot.
- **Configuration** (create, edit, devices, delete) goes through TrueNAS only. TrueNAS writes each VM definition again from its own database at each start, so a change made in libvirt would be lost.
- **Storage** (snapshots, restore, zvols, tasks) goes through TrueNAS only.
- **Reboot** does not force a VM off. The TrueNAS restart forces the VM off if it does not stop in time. Pademelon ends the job with a timeout message instead, and does not touch the VM. You then choose to force it off or wait.

## TrueNAS 27

TrueNAS 27 changed how it uses libvirt:

- The name of a libvirt domain is the UUID of the VM. Before TrueNAS 27, the name was `<vm_id>_<vm_name>`.
- TrueNAS defines a domain only when the VM starts. libvirt does not have a VM that did not start since TrueNAS defined it last.
- The domain of a stopped VM shows the configuration of its last start.

Pademelon gets the missing data from the VM list of TrueNAS (`vm.query`). While the connection is down, Pademelon uses the last list that it read. A start during an outage works only for a VM that libvirt has.
