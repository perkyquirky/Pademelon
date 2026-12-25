# Troubleshooting

This page lists the usual problems and their fixes first. Then it gives the shell commands to examine VMs and the middleware on the NAS.

## Common problems

### The container does not start

Pademelon refuses some settings at start. The last log line tells the problem. [configuration.md](configuration.md#settings) lists each case.

### The page says "Pademelon is not set up"

A necessary setting is missing. The page and the log name it. Set it in the compose file, then start the container again. [access.md](access.md#the-truenas-api-key) lists the settings.

### The header is red, or says "libvirt disconnected"

libvirt refused the connection. Make sure that:

- the compose file has `user: "0:0"`;
- the compose file mounts the directory `/run/truenas_libvirt`, not the socket file. libvirtd makes a new socket when it restarts, and a mounted file then points at nothing.

The log line `connect to /run/truenas_libvirt/libvirt-sock: ... no such file` means that the mount is missing or that it points at an old socket file.

### Each VM says "agent not installed"

The agent is not installed or does not run in the guests.

1. In a Linux guest, run `systemctl status qemu-guest-agent`. In Windows, look for the "QEMU Guest Agent" service.
2. On the NAS, make sure that the channel shows `state='connected'`. Refer to [The first commands](#first-things-to-run).
3. Give the dashboard up to 30 seconds after the agent starts.

### Disk rows look wrong

Pademelon shows only real filesystems. Snap mounts, tmpfs and other pseudo filesystems do not show, because a snap shows as a squashfs at 100% full. On Windows, mounted ISOs and volumes without a drive letter do not show.

### The memory value does not change, or looks wrong

QEMU collects the balloon values only while its timer runs, and TrueNAS does not start it. Pademelon starts it (`-stats-period`). If that fails, Pademelon shows the allocated RAM, not old values. For Windows, refer to [Windows RAM not reporting](#windows-ram-not-reporting).

### A VM shows "shutting down" for a long time

libvirt asked the guest to shut down, and the guest did not finish. Often the guest stops its agent early in the shutdown and then does not power off. Windows can take about two minutes, which is normal. If the VM does not stop, use **force off**.

### A VM shows "suspended"

The guest OS put itself to sleep (ACPI S3). Many desktop Linux guests, for example Pop!_OS and Ubuntu, do this after some minutes without input. A suspended VM is not the same as a paused VM. The vCPUs do not run, and the guest does not answer shutdown requests.

1. Click **resume**. Pademelon sends a wakeup to the guest, and the guest continues from where it slept.
2. If the guest does not wake, use **force off**, then **start**.

To stop the guest sleep again, turn off the automatic suspend in the guest. On a GNOME desktop, set **Settings > Power > Automatic Suspend** to off. On any systemd guest, you can also run this command in the guest:

```shell
sudo systemctl mask sleep.target suspend.target hibernate.target hybrid-sleep.target
```

From the TrueNAS shell, `dompmwakeup` wakes the guest, and `destroy` stops it. Refer to [the connection string](#the-connection-string).

### The console is slow or freezes

QEMU encodes the screen of the VM in its own threads, on the CPU of the host. If the guest uses all of its vCPUs, these threads must wait for CPU time. QEMU then sends the screen late, and skips frames. The console lags or stops for some seconds.

1. In the console tab, set **compression** to `0`. This uses the least CPU on the host, but sends the most data. Refer to [console.md](console.md#compression).
2. Give the VM fewer vCPUs than the number of threads of the host. Then QEMU has CPU time for the display.
3. Set a lower screen resolution in the guest. A smaller screen is less data for each frame.
4. For long work in a busy guest, use SSH, or RDP for a Windows guest. Use the VNC console for installs and repairs.

The Pademelon log shows `bytes_out`, `bytes_in` and `duration` when a console closes. If the console connects again by itself, the log shows a `vnc proxy: closed` line and a new `vnc proxy: open` line.

### A VM does not stop

Force off stops a VM as a power cut. libvirt sends SIGTERM to the QEMU process, and SIGKILL 10s later. If the process is still there after 40s, libvirt stops its wait. Then the process is stuck in a call to the host kernel, and no signal can stop it. Pademelon cannot prevent this.

What you see in Pademelon:

- The force off job ends with "libvirt did not stop the VM in 60s".
- The VM shows "not responding". Its row keeps the last data. The other VMs continue to update.
- Pademelon refuses a second action on the VM until the first libvirt call returns. Then the job detail shows the result, for example "The call returned after 1m14s: ok". The log shows the same result as "action late finish".

The usual causes are a zvol that must write a large quantity of data first, for example after an OS install, or the reset of a passthrough device. To find the cause, run these commands in the TrueNAS shell:

1. Show the state of each QEMU process:

   ```shell
   ps -eo pid,stat,etime,wchan:32,args | grep '[q]emu'
   ```

   A `D` in the `STAT` column means that the process waits in the kernel. The `WCHAN` column shows the kernel function.

2. Show the kernel messages about blocked tasks:

   ```shell
   dmesg | grep -i -A 20 'blocked for more'
   ```

   A stack with `zfs`, `zvol` or `txg` means that the process waits for the pool. A stack with `vfio` means that it waits for a passthrough device.

3. Show if the pool still writes:

   ```shell
   zpool iostat -v 5
   ```

4. Wait. A process that waits for the pool stops when the writes are done.

CAUTION: A reboot of the NAS stops all VMs and services on it. Use it only if the process stays in state `D` for a long time. A reboot is the only way to clear a process that stays stuck.

### The page shows no VMs, only a reason

Pademelon is locked. It needs a connection to TrueNAS with a `FULL_ADMIN` key. The page shows the reason:

| Reason | What to do |
|---|---|
| Pademelon is not connected to TrueNAS | Read the error after the reason. Check `TRUENAS_HOST`, the key and `TRUENAS_USER`. `AUTH_ERR` means that TrueNAS refused the key or the user. |
| The TrueNAS API key does not have `FULL_ADMIN` | Make a key for an administrator account. Refer to [truenas-service-account.md](truenas-service-account.md). |
| Pademelon cannot read the roles of the TrueNAS API key | Read the log line `cannot read the roles of the API key`. It tells why. |

### The create, edit or snapshot buttons are missing

These buttons need actions on. Refer to [access.md](access.md#actions).

### The guest clock is wrong after a start

The clock of a Linux or BSD guest is wrong by the offset of the host time zone after each start from TrueNAS. A restart inside the guest does not show the problem. The cause is the guest clock setting LOCAL. Linux and BSD read the hardware clock as UTC. Refer to [vm-creation.md](vm-creation.md#the-guest-os-the-guest-clock-and-hyper-v).

In the guest, run `journalctl --list-boots`. A boot with a first entry that is later than its last entry shows the problem. To see the setting, run this command in the TrueNAS shell:

```sh
midclt call vm.query | jq '.[] | {id, name, time}'
```

To fix the setting:

1. Set **guest clock** to UTC in the edit dialog of the VM.
2. Stop the VM.
3. Start the VM. The setting applies only when the VM starts.

### Windows RAM not reporting

If the memory column shows the allocated RAM of a Windows VM, the balloon driver from the virtio-win package is not installed. The default install does not always install it fully, and without it the guest sends no memory values.

1. Run the virtio-win installer again.
2. For the Balloon driver, choose "Entire feature will be installed on local hard drive".
3. Restart the VM.

![Installing VirtIO Drivers](https://github.com/perkyquirky/Pademelon/blob/main/images/install-balloon.png?raw=true)

To make sure that the driver runs, look for the balloon service:

![Balloon Service Running](https://github.com/perkyquirky/Pademelon/blob/main/images/balloon-service-1.png?raw=true)

![Balloon Service in Services](https://github.com/perkyquirky/Pademelon/blob/main/images/balloon-service-2.png?raw=true)

![Balloon Service Process](https://github.com/perkyquirky/Pademelon/blob/main/images/balloon-process.png?raw=true)

## TrueNAS shell commands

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

On TrueNAS 27, the domain name is the UUID of the VM. Use `list --all --title` to see the VM names. Use the UUID in the place of `12_test` in the commands below. A VM that did not start is not in the list.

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

[tasks.md](tasks.md#the-trim-schedule) tells how the trim schedule works. To see the arguments of the cron job calls on your release, run this command on the NAS:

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

If a VM boots without its disk, NIC or display, Pademelon started it through libvirt during a TrueNAS outage. Refer to [access.md](access.md#pademelon-and-truenas-together). Stop the VM, then start it again while TrueNAS is connected.

An empty listen address in the create wizard becomes `0.0.0.0`. To change the listen address later, open **edit**, open the display device, and set **listen address**. The change takes effect after the VM stops and starts.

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

### Image downloads fail

[images.md](images.md) tells how uploads and downloads work.

- **"the address is not allowed"**: the message names the address and the reason. Refer to the rules in [images.md](images.md#download-from-a-url).
- **The download cannot connect**: make sure that the container can reach the internet.
- **`x509: certificate signed by unknown authority`**: the server uses a private CA, or the image is older than the CA bundle. The image trusts the public CAs of the Alpine `ca-certificates` package of its build. Use a current image.
- **A file stays after a failed or stopped transfer**: TrueNAS can keep the file that it got. Delete it in the TrueNAS UI or shell. The job message names the file.
