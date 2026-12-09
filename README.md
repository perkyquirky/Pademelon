# Pademelon

## What is Pademelon?

I am developing Pademelon to enhance the functionality of Truenas Scales libvirt/kvm virtual machine experience. Currently the Truenas functionality leaves a lot to be desired.

As someone who just wants to run no more than 5 VM's I like the simplicity of just using what is there, rather than virtualising Truenas in something like Proxmox. But that doesn't mean the Truenas virtualisation experience needs to be bad, especially when we can take advantage of QEMU guest agents.

![Pademelon](https://github.com/perkyquirky/Pademelon/blob/main/images/Screenshot.png?raw=true)

## What is a Pademelon?

A Pademelon is similar to a Kangaroo or Wallaby. It is a marsupial, native to Australia. They are generally small in size, similar to a Quokka, though Pademelons are a group of macropods, where as a Quokka is a sole member of it's genus. 

## Why the name Pademelon?

Marsupials carry their young in a pouch, which makes me think of a hypervisor with a VM running inside. 

Also they are adorable.

## Currently supported:

Windows and Linux (tested Windows Server 2022 & Ubuntu Server 24.04.4 LTS)

- QEMU guest agent detection
- Hostname
- CPU configuration & current usage
- Memory usage
- IP address & NIC ID
- Host OS - kernel (Linux) / OS build (Windows)
- Drive partitions & usage
- Disk & network throughput
- Agent version & clock drift per VM, with a button that sets the guest clock (the clock is also set after a resume)
- Logged-in guest users, with a warning in the shutdown, reboot, force off and restore dialogs
- A "disk full" note when a guest filesystem is 90% full or more
- Disk trim through the guest agent (`guest-fstrim`), from a button or on a schedule: set it in the tasks dialog (TrueNAS keeps it), or with `PADAMELON_TRIM_SCHEDULE`
- Tasks dialog: the automatic trim and the snapshot tasks that cover VM disks, with a schedule editor that shows a calendar and the next runs
- "Restart guest OS": an in-place restart through the guest agent, with an ACPI fallback
- Guest password reset and SSH key add through the guest agent (tier 3)
- VM raw XML viewer
- Manual refresh button
- ZFS snapshot list per VM
- Snapshotting improvements over standard Truenas where QEMU is utilised to freeze the filesystem, perform the snapshot and then unfreeze the filesystem
- Automatted rolling back of VM's to previous snapshot - Stop VM, revert to snapshot, start VM
- VM power actions - status, start, shutdown, reboot, force off, pause, resume, and a bulk "shut down all"
- VM create, clone and delete (a clone lets you name each new disk; delete asks you to type the VM name, and can also destroy the disks)
- VM edit - settings, and add, change or remove devices (CD-ROM, new zvol disk, NIC, VNC or SPICE console)
- Scheduled snapshot tasks - see, make and change TrueNAS periodic snapshot tasks, and run them with a guest freeze ([details](documentation/SNAPSHOT-TASKS.md))
- Zvol moves - move a VM disk to another dataset or pool, with its snapshots and tasks
- In-browser VNC integration with noVNC, through Pademelon (no TrueNAS web access needed), with paste into the guest as key presses
- Images dialog: upload ISOs and disk images (.iso, .img, .raw, .qcow2, .vmdk, .vhdx, .vdi) from your computer, or download them from a URL into the image location, with a progress bar and an optional SHA-256 check for both
- Themeing

## Integration tiers

| Tier | TrueNAS access | What you get |
|---|---|---|
| 1 — view | none | VM data from libvirt and the guest agent, power actions, trim and clock sync |
| 2 — snapshots | scoped account with the `SNAPSHOT_*` roles | tier 1, plus manual snapshots with the guest freeze, rollback and delete |
| 3 — full | `FULL_ADMIN` API key and a login token | tier 2, plus create, clone, edit, delete, devices, VNC console, image upload and download, scheduled snapshot tasks, zvol moves, guest password reset and SSH keys |

Details and setup: [documentation/truenas-service-account.md](documentation/truenas-service-account.md).

## How to use?

For a step-by-step set-up guide — guest agent install, service account, container deploy — see [documentation/SETUP.md](documentation/SETUP.md).

To set up the TrueNAS API key — what each privilege tier unlocks, and the compose settings that carry it — see [documentation/truenas-service-account.md](documentation/truenas-service-account.md).

Pademelon requires that you have the QEMU Guest Agent installed in your VM's. 

You do not have to change any settings in Truenas to enable the guest agent functionality. Just install the agent in your VM's and you are good to go.

The [Proxmox documentation](https://pve.proxmox.com/wiki/Qemu-guest-agent) has the easiest to understand guide on how to install the guest agent.


## Docker Compose

There is a compose file in the root directory of this repository for you to copy.

[Compose File](https://github.com/perkyquirky/Pademelon/blob/main/docker-compose.yaml)

More example configurations, including auth: [Compose Examples](https://github.com/perkyquirky/Pademelon/blob/main/docker-compose-examples.yaml)

## Optional authentication

By default the dashboard is open to anyone who can reach it on the local network.

Users can view live stats without authenticating. 

Controlling VM states (start, shutdown, reboot, force off, pause, resume, bulk
"shut down all") needs **both** a token and the `-allow-actions` switch. Set
`PADAMELON_ALLOW_ACTIONS=true` and the token together, or Pademelon refuses to
start with action routes on and no token — buttons that stop VMs never exist
unauthenticated. Without the flag, the dashboard stays fully read-only. The
auth system is NOT intended AT ALL for internet facing.

You can use a password of your choosing or generate a random string with:

```bash
openssl rand -hex 32
```

Then pass that value to the container as the `PADAMELON_TOKEN` environment variable, or via a Docker secret file with `PADAMELON_TOKEN_FILE`. A "log in" button appears in the page header; enter the token once per browser and you stay logged in for 30 days, with a "log out" button to clear the session.

## Use via compose example: auth

```yaml
services:
  pademelon:
    image: ghcr.io/perkyquirky/pademelon:latest
    container_name: pademelon
    restart: unless-stopped
    ports:
      - "8088:8088"
    environment:
      # Generate with: openssl rand -hex 32 or use a password of your choice. 
      - PADAMELON_TOKEN=change-me-to-your-generated-token
      # Uncomment to unlock the VM power actions (requires the token above):
      # - PADAMELON_ALLOW_ACTIONS=true
    volumes:
      - /run/truenas_libvirt:/run/truenas_libvirt
    user: "0:0"
```

Prefer not to have the token in your compose file? Use the Docker-secrets convention instead: `PADAMELON_TOKEN_FILE=/run/secrets/pademelon_token` with the secret mounted at that path.

