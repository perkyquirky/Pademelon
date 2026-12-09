# Scheduled snapshots and zvol moves

These features need tier 3: a TrueNAS API key with `FULL_ADMIN`. Refer to
[truenas-service-account.md](truenas-service-account.md).

## Where the tasks live

All snapshot tasks live in TrueNAS, as periodic snapshot tasks. Pademelon
has no task database. A task that you make in Pademelon shows in the
TrueNAS UI (Data Protection → Periodic Snapshot Tasks), and a task that
you make in TrueNAS shows in Pademelon.

The **tasks** button in the top bar shows every task and every
replication task. The **scheduled snapshots** block in a VM panel shows
the tasks that cover that VM's disks.

## The two kinds of task

| Kind | Who runs it | Guest freeze | Shown in TrueNAS as |
|---|---|---|---|
| TrueNAS | TrueNAS | no | enabled |
| Pademelon (freeze) | Pademelon | yes | disabled, naming schema that starts with `pademelon-` |

TrueNAS cannot run a command before or after a periodic snapshot, so it
cannot freeze a guest. A freeze task is stored disabled in TrueNAS, so
TrueNAS never takes an unfrozen snapshot for it. Pademelon reads the
task's schedule and runs it: freeze the guest's filesystems, take the
snapshot, thaw the guest. This is the same sequence as a manual snapshot.

The marker for a freeze task is: disabled, and the naming schema starts
with `pademelon-`. Do not enable a freeze task in TrueNAS. If you do,
TrueNAS also takes unfrozen snapshots for it.

A freeze task covers one zvol. For a VM with two disks, make one task
for each disk with the same schedule. Pademelon then takes both
snapshots under one freeze.

## What you must know about freeze tasks

- Pademelon must run for a freeze task to fire. Runs that Pademelon
  misses (for example, while the container restarts) are not replayed.
  The tasks dialog shows the last run, so a gap is visible.
- Pademelon removes the old snapshots of a freeze task. It deletes only
  snapshots whose names the task's naming schema made, and only after a
  run that worked. It never deletes manual snapshots or `auto-`
  snapshots.
- The schedule uses the container's clock. Set `TZ` in the compose file
  to the NAS's time zone, for example `TZ=Europe/London`.
- If another snapshot of the VM runs at the same time, Pademelon skips
  that run and shows "SKIPPED".

## Delete a task

When you delete a task, TrueNAS asks what to do with the snapshots that
the task made:

- Default: the snapshots keep their planned removal date and expire.
- "Keep its snapshots until I remove them by hand": they stay.

## Move a disk's zvol

Open **edit** on a VM, open **devices**, then click **move** on a disk.

1. Stop the VM. A disk in use cannot move.
2. Pick the target dataset and the zvol name.
3. Click **move** and confirm.

Inside one pool, the move is a rename. It is done in seconds, and the
snapshots move with the zvol.

To another pool, the move is a TrueNAS local replication. It copies the
zvol and all its snapshots. It can take a long time and needs free space
for the whole disk. The old zvol stays.

After the copy, Pademelon:

1. Points the VM's disk at the new zvol.
2. Moves the snapshot tasks of the old zvol to the new zvol.
3. Names the tasks that covered the old zvol through a parent dataset
   and do not cover the new one. Check those tasks yourself.

Replication tasks are not changed. Check them in TrueNAS.

CAUTION: The next step deletes data. Start the VM from the new disk and
make sure that it works before you continue.

After a move to another pool, click **destroy old zvol** to delete the
old zvol and its snapshots.

If a step fails, Pademelon stops and deletes nothing. For a same-pool
move, it renames the zvol back if the VM could not be pointed at the new
name.
