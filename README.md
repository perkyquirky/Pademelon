<p align="center">
  <b>English</b> ·
  <a href="documentation/readme/README.zh-Hans.md">简体中文</a> ·
  <a href="documentation/readme/README.ja.md">日本語</a> ·
  <a href="documentation/readme/README.ko.md">한국어</a> ·
  <a href="documentation/readme/README.hi.md">हिन्दी</a> ·
  <a href="documentation/readme/README.fr.md">Français</a> ·
  <a href="documentation/readme/README.de.md">Deutsch</a> ·
  <a href="documentation/readme/README.es.md">Español</a> ·
  <a href="documentation/readme/README.it.md">Italiano</a> ·
  <a href="documentation/readme/README.ru.md">Русский</a> ·
  <a href="documentation/readme/README.pt-BR.md">Português (Brasil)</a> ·
  <a href="documentation/readme/README.pl.md">Polski</a> ·
  <a href="documentation/readme/README.ar.md">العربية</a>
</p>

# Pademelon

[Website](https://perkyquirky.github.io/Pademelon/) · [Demo with sample data](https://perkyquirky.github.io/Pademelon/demo/)

## What is Pademelon?

I am developing Pademelon to enhance the functionality of Truenas Scales libvirt/kvm virtual machine experience. Currently the Truenas functionality leaves a lot to be desired.

As someone who just wants to run no more than 5 VM's I like the simplicity of just using what is there, rather than virtualising Truenas in something like Proxmox. But that doesn't mean the Truenas virtualisation experience needs to be bad, especially when we can take advantage of QEMU guest agents.

![Pademelon](https://github.com/perkyquirky/Pademelon/blob/main/images/Screenshot.png?raw=true)

## What is a Pademelon?

A Pademelon is similar to a Kangaroo or Wallaby. It is a marsupial, native to Australia. They are generally small in size, similar to a Quokka, though Pademelons are a group of macropods, where as a Quokka is a sole member of it's genus. 

## Why the name Pademelon?

Marsupials carry their young in a pouch, which makes me think of a hypervisor with a VM running inside. 

Also they are adorable.

## Features

Tested with Windows Server 2022 and Ubuntu Server 24.04 guests on TrueNAS Scale 25.10.

### Monitoring
- VM list with running and stopped VMs, refreshed live
- Hostname, OS and kernel (Linux) or OS build (Windows)
- CPU configuration and usage
- Memory usage
- IP addresses and NIC names
- Drive partitions and usage, with a "disk full" note at 90%
- Disk and network throughput
- Guest agent detection and agent version
- Clock drift, with a clock sync button
- Logged-in guest users, with warnings before shutdown, reboot, force off and restore
- Raw XML viewer
- Manual refresh button

### Power
- Start, shut down, reboot, force off, pause and resume
- Restart guest OS (in place)
- Shut down all VMs

### VM creation and editing
- Create wizard with all TrueNAS VM options
- Create a VM from an ISO or from a disk image
- Clone, with a name for each new disk
- Delete, optionally with its disks
- Edit settings and devices: CD-ROM, disk, NIC, VNC or SPICE console
- Add a disk from a disk image to a VM
- Move a disk's zvol to another dataset or pool, with its snapshots and tasks

### Images
- Upload from your computer and download from a URL
- Formats: `.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- Automatic decompression of `.xz` and `.gz` downloads
- Optional SHA-256 check

### Snapshots and tasks
- ZFS snapshot list for each VM
- Snapshots with a guest filesystem freeze
- Restore and delete
- Scheduled snapshot tasks, with or without a guest freeze
- Replication task overview
- Schedule editor with a calendar and the next runs

### Guest tools
- Guest password reset
- SSH key add
- Disk trim, on demand or on a schedule

### Console
- In-browser VNC console (noVNC), no TrueNAS web access needed
- Quality setting for busy VMs, automatic reconnect after a drop
- Paste text into the VM as key presses, with 23 keyboard layouts

### Interface
- 13 languages: English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- Accessibility: keyboard use, screen reader labels, high contrast and reduced motion support
- 15 colour themes, light and dark
- Mobile layout
- Login token

## What you need

- A TrueNAS API key with `FULL_ADMIN`
- A login token that you choose

Without them, Pademelon only tells you what to set. Details: [documentation/access.md](documentation/access.md).

## Get started

Pademelon needs the QEMU guest agent in your VMs. You do not need to change any TrueNAS settings.

1. Install the guest agent in each VM.
2. Copy the [compose file](docker-compose.yaml) and deploy it on the NAS. Give it your API key and your login token. All options: [docker-compose-examples.yaml](docker-compose-examples.yaml).
3. Open `http://<your-nas>:8088`.

Step-by-step guide: [documentation/setup.md](documentation/setup.md).

Pademelon is for a home LAN. Do not expose it to the internet.

## Documentation

All pages: [documentation/README.md](documentation/README.md).

- [Setup](documentation/setup.md) · [Configuration](documentation/configuration.md) · [Access and login](documentation/access.md) · [TrueNAS API key](documentation/truenas-service-account.md)
- [QEMU guest agent](documentation/guest-agent.md) · [VM creation](documentation/vm-creation.md) · [VM management](documentation/vm-management.md) · [Images](documentation/images.md)
- [Snapshots](documentation/snapshots.md) · [Tasks](documentation/tasks.md) · [Console](documentation/console.md) · [Interface](documentation/interface.md)
- [Architecture](documentation/architecture.md) · [Development](documentation/development.md) · [Troubleshooting](documentation/troubleshooting.md) · [Releases](documentation/releases.md) · [AI use](documentation/ai-use.md)
