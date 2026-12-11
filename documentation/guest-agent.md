# QEMU guest agent: tools and benefits

The QEMU guest agent is a small program inside a VM. It answers questions from the host over a virtio channel, and it does some jobs in the guest on request. TrueNAS adds the agent channel to each VM, but the TrueNAS UI does not use it. Pademelon uses it to show the inside of each guest and to do guest-aware jobs. [setup.md](setup.md#step-1--install-the-qemu-guest-agent-in-each-vm) tells how to install it.

## What the agent shows

Pademelon polls each VM every 30 seconds. Some data comes from libvirt on the host, and the rest comes from the agent.

| Data | Source | Agent command |
|---|---|---|
| Each VM, also the stopped VMs; state, vCPUs, allocated RAM | libvirt | — |
| CPU usage | libvirt, on the host | — |
| RAM that the guest uses | the virtio balloon driver | — |
| Disk and network throughput | libvirt, on the host | — |
| Hostname | agent | `guest-get-host-name` |
| OS name, kernel (Linux) or OS build (Windows) | agent | `guest-get-osinfo` |
| IP addresses and NIC names | agent | `guest-network-get-interfaces` |
| Filesystems and their usage | agent | `guest-get-fsinfo` |
| Agent version, and the commands that the agent supports | agent | `guest-info` |
| Clock drift between the guest and the host | agent | `guest-get-time` |
| Logged-in users | agent | `guest-get-users` |

A VM without the agent still shows, with its state and the data from libvirt. It shows "agent not installed".

Some notes on the data:

- The filesystem list shows only real storage. Snap mounts, tmpfs and other pseudo filesystems do not show. On Windows, mounted ISOs and volumes without a drive letter (for example "System Reserved") do not show.
- A filesystem that is 90% full or more gets a "disk full" note.
- A clock drift of less than 2 seconds shows as "in sync". A larger drift shows the difference, with a **sync** button.
- Pademelon reads the agent channel state from the VM definition before it calls the agent. A VM without a connected agent costs no timeout.
- libvirt sends an event when an agent connects or disconnects. Pademelon then polls early, so a new agent shows in about 5 seconds.

### Memory

QEMU collects the balloon memory values only while its collection timer runs. TrueNAS does not start that timer, so without Pademelon each value is a copy from the time that the guest started. Pademelon starts the timer in each guest (`-stats-period`, default 10s). It ignores values older than 5 minutes and shows the allocated RAM.

Windows needs the balloon driver from the virtio-win package. Without it, the memory column shows the allocated RAM only. Refer to [troubleshooting.md](troubleshooting.md#windows-ram-not-reporting).

### Why there is no uptime

The agent has no uptime command. The only way to get the uptime is `guest-exec`, and Pademelon does not use it. Refer to [Why there is no guest-exec](#why-there-is-no-guest-exec).

## What the agent does

These jobs need actions on. Refer to [access.md](access.md#actions). The button for a job shows only when the agent of the VM supports the command.

| Job | Agent command | Tier |
|---|---|---|
| Shutdown and reboot | `guest-shutdown`, with an ACPI fallback | 1 |
| Restart guest OS | `guest-shutdown` in reboot mode, with an ACPI reboot fallback | 1 |
| Clock sync | `guest-set-time` | 1 |
| Trim | `guest-fstrim` | 1 |
| Snapshot with a freeze | `guest-fsfreeze-freeze`, `guest-fsfreeze-thaw` | 2 |
| Guest password | `guest-set-user-password` | 3 |
| SSH keys | `guest-ssh-get-authorized-keys`, `guest-ssh-add-authorized-keys` | 3 |

### Shutdown and reboot

A shutdown asks the agent first, because that is the cleanest path. If the agent does not answer, Pademelon sends an ACPI power button event. `guest-shutdown` gives no reply when it works, because the agent stops first. Thus an empty reply, or the error "guest agent disappeared", means that the shutdown started. The next poll shows when the VM is off.

### Restart guest OS

**restart guest OS** restarts the guest OS, and QEMU continues to run. It is faster than a full reboot, but the VM keeps the devices of its last start. Device changes apply only after a full stop and start.

### Clock sync

The **sync** button sets the guest clock from the host clock. The clock of a paused guest stops, so Pademelon also sets the clock after each resume. A failed sync after a resume does not fail the resume.

### Trim

A trim tells the guest to discard the unused blocks of its filesystems. The zvol then gets the free space back. Without a trim, a file that the guest deletes still uses space in the pool. A trim causes a burst of disk IO and can take some minutes.

Click **trim** in a VM panel to trim one VM. To trim all running VMs on a schedule, refer to [tasks.md](tasks.md#the-trim-schedule).

### Snapshots with a freeze

Before a snapshot, the agent flushes and freezes the guest filesystems. The snapshot then holds a clean state of the disk, not the state of a power cut. Refer to [snapshots.md](snapshots.md).

### Guest password and SSH keys

The **password** button sets the password of a user in the guest. The user must exist. Pademelon does not keep or log the password.

The **ssh keys** button shows the authorized keys of a user, and adds keys. It does not remove keys.

CAUTION: These two jobs give root access to the guests. Thus they need tier 3 and the login. Keep the token as secret as a root password.

### Logged-in users

The shutdown, reboot, restart guest OS, force off and restore dialogs show a warning when users are logged in to the guest, as the last poll saw them. **shut down all** shows the users of each VM.

## Why there is no guest-exec

`guest-exec` runs any program in the guest, with any arguments. It is remote code execution into each VM, by design.

Other hypervisors have the same function, for example `qm guest exec` in Proxmox, Guest Operations in VMware, and PowerShell Direct in Hyper-V. But each of them puts it behind a real login, and VMware and Hyper-V also need guest credentials for each call. Pademelon is a LAN dashboard with one shared token. A `guest-exec` route would give each holder of the token a passwordless shell in each VM.

The only data that `guest-exec` adds is the uptime, which does not justify that risk. For jobs in the guest, use SSH. Thus `guest-exec` is not in Pademelon, and CI fails the build if the string `"guest-exec` is in the code.

## Windows guests

Windows guests work the same, with these differences:

- The OS line shows the build number, for example "OS Build: 20348", not a kernel.
- The memory column needs the balloon driver.
- A Windows shutdown can take minutes. Windows can stay in "shutting down" for about two minutes before it powers off. This is normal.
