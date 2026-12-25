# VM management

This page covers what you can do with a VM that exists: the power actions, the edit dialog, devices, zvol moves and the raw XML. To make or delete a VM, refer to [vm-creation.md](vm-creation.md).

## The VM list

The page shows one box for each VM, running and stopped. Click a box to open its panel with the details, the power menu and the snapshots. The page reads new data every 1.5 seconds. The poller gets new data from libvirt every 30 seconds. Refer to [configuration.md](configuration.md#timers).

The **refresh** button asks for a poll now. It also gets the snapshot list of each VM again, one VM at a time.

## Power actions

The power actions need actions on. Refer to [access.md](access.md#actions).

| Action | What it does |
|---|---|
| Start | Starts a stopped VM. The start goes through TrueNAS. Refer to [access.md](access.md#pademelon-and-truenas-together). |
| Shut down | Asks the guest to shut down: through the agent first, then with the ACPI power button. |
| Reboot | Shuts the VM down, waits until libvirt reports it off, then starts it again. Device changes apply. |
| Restart guest OS | Restarts the guest OS, and QEMU continues to run. Device changes do not apply. Refer to [guest-agent.md](guest-agent.md#restart-guest-os). |
| Force off | Stops the VM at once, as a power cut. |
| Pause | Stops the vCPUs. The VM keeps its RAM. |
| Resume | Starts the vCPUs again and syncs the guest clock. On a suspended VM, it wakes the guest from sleep. |

Each action is a job. The page shows "requested", and the next poll shows the real state.

- The power menu does not hide actions by state. If an action is not possible, the server refuses it and tells why.
- A reboot waits up to 3 minutes for the guest to stop, and sends the shutdown again every 20 seconds. Some guests ignore the first request. If the guest does not stop, the job ends with a timeout and does not touch the VM.
- Force off asks two times, because the guest cannot save its data. A database or a file that is being written can lose recent changes. Use it only for a VM that does not answer.
- Force off works in each state except "stopped". Use it to recover a VM that shows "shutting down", "crashed", "blocked", "unknown" or "not responding". After the force off, use start.
- Force off can take up to a minute. If it does not stop the VM, refer to [troubleshooting.md](troubleshooting.md#a-vm-does-not-stop).
- A VM shows "suspended" when the guest OS put itself to sleep (ACPI S3). This is not "paused". Only resume and force off work on a suspended VM. Refer to [troubleshooting.md](troubleshooting.md#a-vm-shows-suspended).
- A VM can show "shutting down" for a long time. libvirt asked the guest to shut down, and the guest did not finish. Windows can take about two minutes. If the guest stops its agent and then does not power off, use force off.

### Shut down all

**shut down all** sends a clean shutdown to each running VM with a connected agent, one second apart. It does not touch VMs without an agent or paused VMs. The dialog lists the VMs that it asks and the VMs that it skips, and the users that are logged in. Use it, for example, before you stop the NAS on UPS power.

## Edit a VM

Click **edit** in a VM panel. The edit dialog needs actions on. It has the settings and the devices of the TrueNAS edit page in one place.

- **Settings**: description, autostart, CPU, memory, video card (TrueNAS 27, refer to [vm-creation.md](vm-creation.md#the-video-card)), and the advanced settings. The name cannot change. The firmware and Secure Boot show, but TrueNAS sets them only when it makes the VM.
- **Devices**: the list of CD-ROMs, disks, NICs and consoles, with **edit** and **remove** for each one.

TrueNAS applies device changes when the VM starts the next time. A running VM needs a stop and a start, or a **reboot**. **restart guest OS** is not sufficient.

### Devices

To add a device, choose its type in **add a device**:

| Type | Options |
|---|---|
| CD-ROM | An ISO from the image location. |
| Disk (new zvol) | Zvol location, name, size, bus, I/O backend, sector sizes. **disk — start from** writes a disk image into the new zvol. Refer to [vm-creation.md](vm-creation.md#from-a-disk-image). |
| NIC | Bridge, type, MAC address. |
| Console | VNC or SPICE, with its port, password and web access. |

A disk from an image needs a stopped VM, because TrueNAS does not write into a disk of a running VM. If the import fails, the empty disk stays attached. Remove it, or start the import again.

To change the path of a disk, remove the disk and add a new one. When you remove a disk, you can also destroy its zvol.

CAUTION: "also destroy its zvol" deletes all data on the disk.

## Move a disk's zvol

**move** on a disk in the device list moves its zvol to another dataset or pool, with its snapshots and snapshot tasks. It needs actions on.

1. Stop the VM. A disk in use cannot move.
2. Click **move** on the disk.
3. Choose the target dataset and the zvol name.
4. Click **move** and confirm.

Inside one pool, the move is a rename. It takes seconds, and the snapshots move with the zvol.

To another pool, the move is a local TrueNAS replication. It copies the zvol and all its snapshots, so it can take a long time and needs free space for the full disk. The old zvol stays. The limit is 24 hours.

After the copy, the job:

1. Points the disk of the VM at the new zvol.
2. Moves the snapshot tasks of the old zvol to the new zvol.
3. Names the tasks that covered the old zvol through a parent dataset and do not cover the new zvol. Check these tasks yourself.

The job does not change replication tasks. Check them in TrueNAS.

CAUTION: The next step deletes data. Start the VM from the new disk and make sure that it works before you continue.

After a move to another pool, click **destroy old zvol** to delete the old zvol and its snapshots.

If a step fails, the job stops and deletes nothing. For a move inside one pool, it renames the zvol back if it could not point the VM at the new name.

## Raw XML

The **raw xml** button in a VM panel shows the libvirt definition of the VM, as the last poll read it. It is read-only. TrueNAS writes the definition again at each start, so a change in libvirt would not stay.
