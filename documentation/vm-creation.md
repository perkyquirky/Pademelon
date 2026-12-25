# VM creation

The **create** and **clone** buttons in the header make new VMs through the TrueNAS middleware. The new VM is a normal TrueNAS VM, and it shows in the TrueNAS UI too. These features need actions on. Refer to [access.md](access.md#actions).

## Before you start

Choose two locations in the **settings** dialog. The browser keeps them:

- **image dataset location**: the dataset with the ISOs and disk images. Refer to [images.md](images.md#the-image-location).
- **zvol parent dataset**: the dataset that gets the disks of new VMs.

For a network card, the TrueNAS host needs a bridge interface (**Network → Interfaces** in TrueNAS). The wizard tells you if it finds no bridge.

## The create wizard

The wizard has the same options as the TrueNAS wizard, in groups that you can open and close. Each field has a ⓘ button with a short help text.

| Group | Options |
|---|---|
| Name | Name, description, autostart. |
| CPU and memory | vCPUs, cores per vCPU, threads, CPU mode and model, CPU pinning, NUMA nodes, memory, minimum memory (balloon). |
| Boot and firmware | Bootloader, OVMF firmware file, Secure Boot, TPM. |
| Storage | Installer ISO, guest OS, zvol location and name, the start of the disk (empty or a disk image), disk size, disk bus. |
| Disk tuning | I/O backend, logical and physical sector size. |
| Network | Bridge, NIC type, MAC address, trust guest receive filters. |
| Console | VNC or SPICE, video card (TrueNAS 27), listen address, port, password, web access, screen size, wait for a client. |
| Advanced | Guest clock (UTC or local), shutdown timeout, hide the hypervisor, Hyper-V enlightenments, machine type, extra hypervisor arguments, suspend during snapshot. |

The wizard checks the values before it sends them. The server checks them again. TrueNAS 25.10 requires a console password.

### Install from an ISO

Choose an ISO from the image location. The job attaches it as a CD-ROM, first in the boot order, so the VM boots the installer before the disk. After the install, remove the CD-ROM in the edit dialog. Refer to [vm-management.md](vm-management.md#edit-a-vm).

### The guest OS, the guest clock and Hyper-V

Set **guest os** to the operating system on the ISO. The wizard uses it to set the guest clock and the Hyper-V enlightenments in the advanced group. Each choice sets both values, so a change from Windows to Linux also clears the Windows values. The page does not send the guest OS to TrueNAS.

| Guest OS | Guest clock | Hyper-V enlightenments |
|---|---|---|
| Linux (the default) | UTC | Off |
| BSD | UTC | Off |
| Windows | LOCAL (the host time zone) | On |
| other | No change | No change |

The guest clock sets the time of the virtual hardware clock when the VM starts. Linux and BSD read the hardware clock as UTC. Windows reads it as local time. With the wrong setting, the guest starts with a clock that is wrong by the offset of the host time zone. NTP corrects the clock later, but the logs of the boot show the wrong time. To change the setting of a VM that exists, refer to [troubleshooting.md](troubleshooting.md#the-guest-clock-is-wrong-after-a-start).

### The video card

TrueNAS 27 lets you choose the video card of each VM. Set **video card** in the console group. Older releases have no choice, and the field does not show: they always use QXL.

| Video card | Use it when |
|---|---|
| default (VGA) | You are not sure. VGA works with every guest. TrueNAS 27 uses it for new VMs. |
| QXL | You use a SPICE console, or you want the card of TrueNAS 25. A guest needs the QXL driver for high resolutions. |
| VirtIO | The guest has a virtio-gpu driver. Linux has it. Windows gets it from the virtio-win guest tools. |

VMs that you made before the upgrade to TrueNAS 27 keep QXL if they have a console. A clone keeps the video card of its source. You can change the card in the edit dialog.

### From a disk image

A disk image holds an installed system, for example a cloud image or the Home Assistant OS image. Set **disk — start from** to an image from the image location. The job makes the new zvol, then writes the image into it with the TrueNAS `vm.device.convert` job.

- When you choose an image, the wizard asks TrueNAS for the disk size of the image (`qemu-img info`), and sets the disk size to at least that value. A qcow2 file is often much smaller than its disk, so the file size is not the disk size.
- TrueNAS refuses a disk that is smaller than the image. A larger disk gives the guest free space to grow into.
- The image must be for x86_64. TrueNAS has no ARM emulation, so an ARM image, for example a Raspberry Pi image, does not start.

To add a disk from an image to a VM that exists, refer to [vm-management.md](vm-management.md#devices).

### Job steps

The create job is a sequence of middleware calls. The job tracker shows each step as it ends:

1. **create VM**: TrueNAS makes the VM.
2. **attach iso**: if you chose an ISO.
3. **attach disk**: TrueNAS makes the zvol and attaches it.
4. **import disk image**: if you chose a disk image.
5. **attach nic**: if you chose a bridge.
6. **attach console**: if you chose a console.
7. **autostart**: if you chose autostart.

If a step fails, the job deletes the incomplete VM. It keeps the zvols, and the error message names them. Delete them in TrueNAS, or attach them to a new VM. This is the same as the TrueNAS wizard.

One create job can take up to 120 seconds. A job past that limit continues in the background, and the poller shows the result.

## Clone a VM

**clone** copies the configuration, the devices and the disks of a VM under a new name.

1. Click **clone**.
2. Choose the VM to copy.
3. Give the new VM a name.
4. Give each new disk a name. The default is the TrueNAS name, `<source zvol>_<clone name>`, and it follows the clone name until you edit it.
5. Click **clone**.

The new disk stays in the dataset of its source disk. To put it in another dataset, use **move** after the clone. Refer to [vm-management.md](vm-management.md#move-a-disks-zvol).

If you change a disk name, the job first makes sure that no dataset has that name. After the clone, it renames each zvol and points the disk of the new VM at it. If the clone works but a rename fails, the job fails with a message that names the zvol, and the new VM keeps the TrueNAS name. A ZFS clone depends on a snapshot of the source zvol. The rename does not change that.

## Delete a VM

**delete** removes a VM from TrueNAS. You cannot undo this.

CAUTION: The option "also destroy the disks and their snapshots" deletes the zvols and all their snapshots. Without it, the zvols stay on the pool.

1. Shut down the VM. The list shows stopped VMs only.
2. Click **delete**.
3. Choose the VM.
4. Type the VM name to confirm.
5. Click **delete**.

When the disks are destroyed, the job also names the snapshot tasks that still point at them, so that you can delete those tasks.
