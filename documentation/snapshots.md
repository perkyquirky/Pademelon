# Snapshots

Pademelon shows the ZFS snapshots of the disks of each VM. It can take a snapshot with a guest freeze, restore a snapshot, and delete one. The snapshots are normal TrueNAS zvol snapshots, so they show in the TrueNAS UI too. For snapshots on a schedule, refer to [tasks.md](tasks.md).

The snapshot list needs tier 2. Snapshot, restore and delete also need actions on. Refer to [access.md](access.md#tiers).

## Take a snapshot

Click **snapshot** in a VM panel. The dialog has an optional field for the name of the snapshot. Type a name, or leave the field empty. Then click **take snapshot**. The job has three steps:

1. **prepare guest**: the guest agent flushes and freezes the guest filesystems (`guest-fsfreeze-freeze`). If the agent cannot freeze, for example an old agent or a VM without an agent, Pademelon pauses the VM. A VM that is paused or stopped skips this step.
2. **take snapshot**: TrueNAS takes one snapshot of each disk zvol of the VM.
3. **resume guest**: the agent thaws the filesystems, or Pademelon resumes the VM.

A snapshot without a freeze holds the disk as after a power cut. Most filesystems recover from that, but a database can lose recent writes. With a freeze, the snapshot holds a clean state of the disk. Proxmox does the same for its backups with the agent on.

The resume step always runs, also if a snapshot fails. Two more protections stop a guest from staying frozen:

- If a guest stays frozen for more than 60 seconds, a sweep thaws it.
- At start, Pademelon thaws each guest that is still frozen, for example after a crash of the container.

With an empty name field, the snapshot name has the form `pademelon-<vm>-<date>_<time>`. A name that you choose is used as it is, without the `pademelon-` prefix. It can contain the letters A to Z, digits, and `. _ : -`. It starts with a letter or a digit and has a maximum of 100 characters.

Each disk zvol of the VM gets a snapshot with the same name. If a disk already has a snapshot with that name, the job fails for that disk.

A snapshot stays until something deletes it. CAUTION: If your name matches the naming schema of a [scheduled task](tasks.md), the task can delete the snapshot when it is older than the lifetime of the task.

## Restore a snapshot

Click **restore** on a snapshot. The dialog shows what the restore changes before you confirm.

| Mode | What it does |
|---|---|
| Staged (the default) | Shuts the VM down, waits until libvirt reports it off, rolls the disk back, and can start the VM again. |
| Direct | Rolls the disk back at once, also while the VM runs. |

CAUTION: A restore destroys each snapshot of that disk that is newer than the restored snapshot. The dialog shows how many it destroys. Read the number before you confirm.

- The job tracker shows the steps of a staged restore: **shut down**, **confirm off**, **roll back**, and **start again** if you chose it.
- **confirm off** shows as done only when libvirt reports the VM off. A VM that was stopped already shows **shut down** as "skipped".
- If the VM does not stop, the job ends with a timeout, and the disk does not change. Use force off, then restore again.
- A direct restore of a running VM shows a second warning, because a rollback under a running guest can corrupt the disk. The staged mode is the safe one.

## Delete a snapshot

Click **delete** on a snapshot and confirm. A snapshot that is gone already shows "already gone", not an error.

## The snapshot list

The TrueNAS query for snapshots is slow. It runs once for each disk, and each answer holds all snapshots of the disk, which can be hundreds. Thus Pademelon does not get the list on a timer. It gets the list when:

- you open the panel of a VM;
- you click **refresh** in the header, which gets the list of each VM, one VM at a time;
- an open panel has a list older than `-snapshot-auto-refresh`, if you set it (off by default, minimum 30s);
- a restore or a delete must check the snapshot name against TrueNAS.

TrueNAS answers for one VM at a time. A second request for the same VM within 5 seconds gets the list that Pademelon holds. The page does not wait: it shows the list that Pademelon has, and "fetching" until the new list arrives. If TrueNAS is down, the old list stays, marked as old, with the reason of the connection failure.

The server checks each restore and delete against a new answer from TrueNAS. The snapshot must belong to a disk of that VM.
