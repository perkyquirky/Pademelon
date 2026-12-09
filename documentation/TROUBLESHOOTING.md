# TrueNAS Shell Commands

My list of probes for poking at VMs from the TrueNAS shell. 

## The connection string

TrueNAS puts the libvirt socket somewhere non-standard, so every `virsh` call needs the full connection string. The single quotes are required - the URI contains `?` and `=`, and the shell mangles it without them:

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock'
```

Everything below is that prefix plus a subcommand. Guest agent commands need the full socket: the read-only one that also sits in that directory (`libvirt-sock-ro`) answers most queries but refuses agent commands with `operation forbidden: read only prevents virDomainQemuGuestAgentCommand`.

## First things to run

What VMs exist:

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' list --all
```

Is the agent channel up? `state='connected'`; `disconnected` means the agent isn't running inside the guest.

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' dumpxml 12_test | grep -A2 guest_agent
```

## Is the agent alive?

`guest-ping` - a healthy agent answers with an empty object. `--timeout 5` makes a wedged agent error out after 5 seconds instead of hanging the shell forever:

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-ping"}'
```

```shell
{"return":{}}
```

`guest-info` lists every command this guest's agent supports. Note: older agents and Windows builds differ:

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-info"}'
```

### File system

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-fsinfo"}'
```

```shell
{"return":[{"name":"\\\\?\\Volume{e22d3098-a70b-11f1-abc2-806e6f6e6963}\\","total-bytes":877373440,"mountpoint":"E:\\","disk":[{"bus-type":"sata","bus":0,"unit":0,"pci-controller":{"bus":-1,"slot":-1,"domain":-1,"function":-1},"dev":"\\\\?\\Volume{e22d3098-a70b-11f1-abc2-806e6f6e6963}","target":0}],"used-bytes":877373440,"type":"CDFS"},{"name":"\\\\?\\Volume{e22d3097-a70b-11f1-abc2-806e6f6e6963}\\","total-bytes":6559221760,"mountpoint":"D:\\","disk":[{"bus-type":"sata","bus":0,"unit":0,"pci-controller":{"bus":-1,"slot":-1,"domain":-1,"function":-1},"dev":"\\\\?\\Volume{e22d3097-a70b-11f1-abc2-806e6f6e6963}","target":0}],"used-bytes":6559221760,"type":"UDF"},{"name":"\\\\?\\Volume{279e790b-c8f7-433a-88f2-3f375b5536a1}\\","total-bytes":100663296,"mountpoint":"System Reserved","disk":[{"serial":"zqKZeDEF","bus-type":"scsi","bus":0,"unit":0,"pci-controller":{"bus":4,"slot":0,"domain":0,"function":0},"dev":"\\\\.\\PhysicalDrive0","target":0}],"used-bytes":31732736,"type":"FAT32"},{"name":"\\\\?\\Volume{ab0b9835-9214-4fce-b7ce-7697a78d8cc4}\\","total-bytes":870313984,"mountpoint":"System Reserved","disk":[{"serial":"zqKZeDEF","bus-type":"scsi","bus":0,"unit":0,"pci-controller":{"bus":4,"slot":0,"domain":0,"function":0},"dev":"\\\\.\\PhysicalDrive0","target":0}],"used-bytes":750354432,"type":"NTFS"},{"name":"\\\\?\\Volume{e3f499ea-ed8f-4391-9ec7-d0a08fced49}\\","total-bytes":52691988480,"mountpoint":"C:\\","disk":[{"serial":"zqKZeDEF","bus-type":"scsi","bus":0,"unit":0,"pci-controller":{"bus":4,"slot":0,"domain":0,"function":0},"dev":"\\\\.\\PhysicalDrive0","target":0}],"used-bytes":14206033920,"type":"NTFS"}]}
```

### OS Info

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-osinfo"}'
```

```shell
{"return":{"name":"Microsoft Windows","kernel-release":"20348","version":"Microsoft Windows Server 2022","variant":"server","pretty-name":"Windows Server 2022 Standard","version-id":"2022","variant-id":"server","kernel-version":"10.0","machine":"x86_64","id":"mswindows"}}
```

### Network info

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-network-get-interfaces"}'
```

```shell
{"return":[{"name":"Ethernet","ip-addresses":[{"ip-address-type":"ipv6","ip-address":"fe80::3a11:dfb6:9b8f:8241%6","prefix":64},{"ip-address-type":"ipv4","ip-address":"192.168.1.81","prefix":24}],"statistics":{"tx-packets":7859,"tx-errs":0,"rx-bytes":18569388,"rx-dropped":2862,"rx-packets":15630,"rx-errs":0,"tx-bytes":1919654,"tx-dropped":0},"hardware-address":"00:a0:98:63:a7:d1"},{"name":"Loopback Pseudo-Interface 1","ip-addresses":[{"ip-address-type":"ipv6","ip-address":"::1","prefix":128},{"ip-address-type":"ipv4","ip-address":"127.0.0.1","prefix":8}],"statistics":{"tx-packets":0,"tx-errs":0,"rx-bytes":0,"rx-dropped":0,"rx-packets":0,"rx-errs":0,"tx-bytes":0,"tx-dropped":0}}]}
```

### More agent commands

All the same shape - swap the command in the JSON:

```shell
# hostname the guest reports
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-host-name"}'
# guest clock — suspect this when timestamps or TLS look insane in the guest
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-time"}'
# timezone
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-timezone"}'
# vCPU count as the guest sees it
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-vcpus"}'
# who is logged in
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-users"}'
# disks/block devices the guest sees (no filesystems — pair with get-fsinfo)
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-disks"}'
# PCI devices and which driver the guest loaded on each (virtio debugging on Windows)
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-devices"}'
# memory banks / DIMM layout as the guest sees it
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-memory-blocks"}'
```

## One-shot aggregators

Collect lots of data:

```shell
# everything the agent has reported, in one dump
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' guestinfo 13_wintest --pretty
# hostname, via the agent
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' domhostname 13_wintest
# IP addresses, via the agent — same data as guest-network-get-interfaces, less JSON
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' domifaddr 13_wintest --source agent
```

`domifaddr --source lease` reads DHCP leases from the libvirt network instead - useful when the agent is dead but the VM sits on the default NAT network.

### Trim, clock, users, passwords and SSH keys

Pademelon shows a button only when the agent lists its command. To see
the list, run:

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-info"}' | python3 -m json.tool
```

Look for these names in `supported_commands`:

| Feature | Command | Note |
|---|---|---|
| trim | `guest-fstrim` | Windows does not report the trimmed amount. |
| clock sync | `guest-set-time` | |
| logged-in users | `guest-get-users` | QGA 2.10 or later. |
| password reset | `guest-set-user-password` | The user must exist in the guest. |
| SSH keys | `guest-ssh-get-authorized-keys`, `guest-ssh-add-authorized-keys` | Older agents do not have them. |

If a command is in the list but `"enabled": false`, the agent
configuration blocks it. On Linux, look at the `block-rpcs` or
`allow-rpcs` line in `/etc/qemu/qemu-ga.conf`, or the `BLACKLIST_RPC` or
`FILTER_RPC_ARGS` line in `/etc/sysconfig/qemu-ga`.

#### The trim frees no space on the zvol

The guest trim reaches the zvol only if the disk driver passes the
discards through. The XML must show `discard='unmap'` on the disk
`<driver>` line:

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' dumpxml 13_wintest | grep '<driver'
```

TrueNAS sets `discard='unmap'` on zvol disks. If the line does not have
it, the trim job says so in its result. ZFS frees the blocks in the
background, so the `used` value of the zvol can take a minute to fall.

#### The trim schedule

The **tasks** dialog shows the automatic trim. At tier 3, **edit** opens
the schedule editor. TrueNAS keeps the schedule as a cron job with the
description `Pademelon VM trim schedule (on)` or `(off)`. The job stays
disabled, and its command does nothing, so TrueNAS never runs it.
Pademelon reads the job at startup and every 5 minutes, and runs the
trims on the clock of the container.

CAUTION: Do not enable the cron job in TrueNAS. Pademelon runs the trims.
Change the schedule in the tasks dialog.

The job in TrueNAS wins over `PADAMELON_TRIM_SCHEDULE`. To go back to
the variable, delete the job in **System > Advanced > Cron Jobs**. The
minute must be one number, so a trim runs at most one time each hour.

Pademelon uses the calls `cronjob.query`, `cronjob.create` and
`cronjob.update`, and `system.general.config` for the time zone of the
NAS. To see their arguments on your release, run this command on the NAS:

```shell
midclt call core.get_methods | jq '{create: ."cronjob.create".accepts, update: ."cronjob.update".accepts}'
```

## Host side (no agent needed)

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' dominfo 13_wintest
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' domstate 13_wintest
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' domstats 13_wintest
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' domblklist 13_wintest
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' domiflist 13_wintest
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' cpu-stats 13_wintest
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' nodememstats
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' version --daemon
```

`domstats` is the everything-at-once one — one line per subsystem (CPU, vCPU, balloon, block, net). Narrow it with flags: `--cpu-total`, `--balloon`, `--vcpu`, `--block`, `--net`.

### Memory

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' dommemstat 13_wintest
```

```shell
actual 12582912
last_update 1788317348
rss 12675976
```

Is the balloon stats poll timer set? Without `<stats period='...'/>` QEMU collects one snapshot per boot and the numbers never move.

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' dumpxml 13_wintest | grep -iA2 memballoon
```

```shell
    <memballoon model='virtio'>
      <stats period='10'/>
      <alias name='balloon0'/>
--
    </memballoon>
  </devices>
  <seclabel type='dynamic' model='apparmor' relabel='yes'>

```

## QEMU monitor

The QEMU monitor can also start, stop and mangle VMs, so stick to these exact lines and nothing else:

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-monitor-command 13_wintest --hmp 'info balloon'
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-monitor-command 13_wintest --hmp 'info block'
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-monitor-command 13_wintest --hmp 'info status'
```

## Probe every VM at once

Ping every running VM's agent — prints `ok`/`FAIL` per VM. This is the fastest way to find the one wedged guest agent stalling Pademelon's poll:

```shell
for d in $(virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' list --state-running --name); do virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command "$d" --timeout 5 '{"execute":"guest-ping"}' >/dev/null 2>&1 && echo "$d ok" || echo "$d FAIL"; done
```

Agent channel state for every VM, including stopped ones:

```shell
for d in $(virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' list --all --name); do printf '%s: ' "$d"; virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' dumpxml "$d" | grep -A2 guest_agent | grep -oE "state='[a-z]+'" || echo "no channel"; done
```

## TrueNAS side

```shell
# both sockets and their permissions (libvirt-sock vs libvirt-sock-ro)
ls -la /run/truenas_libvirt/
# the live QEMU processes, with their full command lines (vCPUs, RAM, disks)
ps aux | grep qemu-system
# what TrueNAS middleware thinks the VMs are — output shape varies by version
midclt call vm.query | python3 -m json.tool
# find the libvirt service name, then read its last 100 log lines
systemctl list-units | grep -i virt
journalctl -u libvirtd -n 100 --no-pager
# libvirt + QEMU versions — check before assuming an agent command exists
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' version --daemon
# what Pademelon itself sees, when the container is running
curl -s http://localhost:8088/api/vms | python3 -m json.tool
```

### VM display devices

A VM can have more than one display device, for example one VNC and one SPICE. The browser console uses the VNC device only.

TrueNAS 25.10 does not give web access to VNC devices. It refuses `"web": true` on them. Pademelon does not need it: the browser opens a websocket to Pademelon (`/api/vm/<domain>/vnc`), and Pademelon connects to the VNC port over TCP. So Pademelon must reach `<truenas-host>:<vnc port>`, and the display device must bind to an address Pademelon can reach, for example `0.0.0.0`.

Replace `<id>` with the VM id (the number before the underscore in the domain name):

```shell
midclt call vm.device.query '[["vm","=",<id>]]' | jq '.[] | select(.attributes.dtype=="DISPLAY") | .attributes'
# which ports have a listener, and on which address
ss -ltnp | grep <port>
```

If the browser console does not connect, look in the Pademelon log for `vnc proxy: dial failed`. That line names the address that Pademelon tried.

TrueNAS writes the display devices into the libvirt domain when it starts the VM. A new VM that did not start yet, or a display device added after the last start, is in the TrueNAS configuration but not in the domain XML. The console dialog then shows the device from the TrueNAS configuration and tells you to start the VM. Start the VM, then open the console again.

At tier 3, Pademelon starts a VM through TrueNAS (`vm.start`), so TrueNAS writes the domain from its device list first. At tier 1 and tier 2, Pademelon starts the VM through libvirt, which boots the domain as it was at the last TrueNAS start. If a VM boots without its disk, NIC or display, start it once from the TrueNAS UI, or use a tier 3 key.

An empty listen address in the create wizard becomes `0.0.0.0`. To change the listen address later, open **edit**, open the display device, and set **listen address**. The change takes effect after the VM stops and starts.

### Paste in the browser console

TrueNAS gives the VNC console no clipboard path to the guest. The **paste** button of the browser console types the text as key presses. It sends the physical keys, and the guest keymap turns them into characters. Thus the page must know the keyboard layout of the guest, not the layout of your computer.

If symbols come out wrong, open **paste** and set **guest keyboard layout** to the layout that the guest uses. The browser keeps the choice for each VM. The page can type only the characters on the keys of that layout. It tells you which characters it skipped. A paste can have at most 4000 characters. Use SSH for longer text.

The layout tables come from xkeyboard-config, the source of the Linux desktop keymaps. The Linux text console keymaps follow it, but some of them do not have all the AltGr characters. Thus the page types a character with a plain or Shift key when the layout has one, and uses AltGr only when it must. A dead key, for example `^` on a German keyboard, gets a Space after it, so the guest prints the character alone. If one character comes out wrong in a text console, but the layout is correct, report the character and the layout.

To add a layout, add it to the `LAYOUTS` list in `scripts/gen-console-layouts.py`, then run the script. The script needs Python 3 and libxkbcommon.

The console cannot copy text out of the VM. Use SSH for that.

### Middleware schemas for the VM calls

Pademelon builds its create and edit forms from these schemas. Save a new copy after each TrueNAS upgrade, then compare it with the files in `internal/truenas/testdata/`.

```shell
# the create calls
midclt call core.get_methods | jq '{
  "vm.create": .["vm.create"].accepts,
  "vm.device.create": .["vm.device.create"].accepts
}' > /tmp/vm-create-schema.json
# the edit calls, and the shape of what the middleware sends back
midclt call core.get_methods | jq '{
  "vm.update": .["vm.update"].accepts,
  "vm.device.update": .["vm.device.update"].accepts,
  "vm.device.delete": .["vm.device.delete"].accepts,
  "vm.get_instance": .["vm.get_instance"].returns,
  "vm.device.query": .["vm.device.query"].returns
}' > /tmp/vm-edit-schema.json
# snapshot tasks, replication, dataset rename, and the key's own roles
midclt call core.get_methods | jq '{
  "pool.snapshottask.query":  .["pool.snapshottask.query"].returns,
  "pool.snapshottask.create": .["pool.snapshottask.create"].accepts,
  "pool.snapshottask.update": .["pool.snapshottask.update"].accepts,
  "pool.snapshottask.delete": .["pool.snapshottask.delete"].accepts,
  "pool.snapshottask.run":    .["pool.snapshottask.run"].accepts,
  "replication.query":        .["replication.query"].returns,
  "replication.run_onetime":  .["replication.run_onetime"].accepts,
  "pool.dataset.rename":      .["pool.dataset.rename"].accepts,
  "pool.dataset.query":       .["pool.dataset.query"].returns,
  "auth.me":                  .["auth.me"].returns
}' > /tmp/pademelon-tasks-schema.json
```

A method that does not exist on your release shows as `null` in the file.

TrueNAS has `python3` so `python3 -m json.tool` is good for pretty-printing any of the JSON above:

```shell
virsh -c 'qemu+unix:///system?socket=/run/truenas_libvirt/libvirt-sock' qemu-agent-command 13_wintest --timeout 5 '{"execute":"guest-get-fsinfo"}' | python3 -m json.tool
```

### Image upload and download

The **images** button opens the images dialog. It needs tier 3. The dialog keeps ISO installers and disk images (`.iso`, `.img`, `.raw`, `.qcow2`, `.vmdk`, `.vhdx` and `.vdi`) in the image location. The create wizard lists only the ISOs.

**From this computer.** The browser sends the file through Pademelon to the `/_upload` endpoint of TrueNAS. At 100%, the browser sent all bytes, and the bar shows "TrueNAS writes the file" until the write ends. Keep the page open until the upload ends. The time limit is one hour.

**From a URL.** Pademelon downloads the URL and streams the bytes into the same upload. The file name comes from the last part of the URL path. The **download** button stays off until that name ends in one of the image types. The container keeps no copy. The download runs in the background, so you can close the dialog. Open the dialog again to see the progress. The time limit is six hours. This source needs a login token (`PADAMELON_TOKEN`), also on a deployment that is open without one.

A download makes Pademelon connect to an address that a user gives. Pademelon thus checks each address that it connects to, after the DNS lookup and after each redirect:

- It refuses loopback, link-local (for example `169.254.169.254`), multicast and reserved addresses always.
- It refuses private LAN addresses (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10` and `fc00::/7`) unless `PADAMELON_IMAGE_URL_ALLOW_LAN=true`. The compose files set it to `false`.
- It follows at most 5 redirects, and only to `http` or `https`.
- It does not use a proxy (`HTTPS_PROXY`), because the check must see the address of the server.

CAUTION: `PADAMELON_IMAGE_URL_ALLOW_LAN=true` lets each user with the token make Pademelon fetch a URL from any host on your LAN, the TrueNAS host included. Set it only if you download from a mirror on your LAN.

If a download fails with "the address is not allowed", the message names the address and the reason. If it fails to connect at all, make sure that the container can reach the internet.

The image trusts the public certificate authorities of the Alpine `ca-certificates` package of its build. If a download fails with `x509: certificate signed by unknown authority`, the server uses a private CA, or the image is older than the CA bundle. Use a current image.

The **SHA-256** field applies to both sources. It is optional. Pademelon computes the hash while the bytes stream to TrueNAS, and compares it at the end. The browser does not compute the hash, because a browser can hash only a file that is fully in memory. If the hash does not match, the upload or the download fails. TrueNAS can keep the file that it received. A canceled transfer can also leave a part of the file. Delete such a file in the TrueNAS UI or shell. The job message names the file.

### Clone disk names

TrueNAS names each disk of a clone `<source zvol>_<clone name>`. The clone dialog shows one box for each disk of the source VM, with that name in it. The name follows the clone name until you edit the box. The new disk stays in the dataset of the source disk. To put it in another dataset, use **move** after the clone.

If you change a name, the clone job first makes sure that no dataset has that name. Then it clones the VM, renames the new zvol, and points the disk of the new VM at it. If the clone works but a rename fails, the job fails with a message that names the zvol. The new VM then keeps the name that TrueNAS gave. A ZFS clone depends on a snapshot of the source zvol. The rename does not change that.

