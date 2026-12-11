# Tasks: scheduled snapshots and trim

The **tasks** dialog shows the jobs that run on a schedule for your VMs: the snapshot tasks that cover VM disks, the replication tasks that send them, and the trim schedule. The **scheduled snapshots** block in a VM panel shows the tasks that cover the disks of that VM. The tasks dialog needs tier 3, and changes need actions on. Refer to [access.md](access.md#tiers).

## Where the tasks live

Pademelon has no database. Each snapshot task is a TrueNAS periodic snapshot task. A task that you make in Pademelon shows in TrueNAS (**Data Protection → Periodic Snapshot Tasks**), and a task that you make in TrueNAS shows in Pademelon. The trim schedule is a TrueNAS cron job.

The dialog lists only the tasks that cover a VM disk. It counts the other tasks, and you change those in TrueNAS.

## Snapshot tasks

### The two kinds of task

| Kind | Who runs it | Guest freeze | Shown in TrueNAS as |
|---|---|---|---|
| truenas | TrueNAS | no | enabled |
| pademelon · freeze | Pademelon | yes | disabled, with a naming schema that starts with `pademelon-` |

TrueNAS cannot run a command before or after a periodic snapshot, so it cannot freeze a guest. Thus a freeze task is stored disabled in TrueNAS, and TrueNAS never takes an unfrozen snapshot for it. Pademelon reads the schedule of the task and runs it: freeze the guest filesystems, take the snapshot, thaw the guest. This is the same sequence as a manual snapshot. Refer to [snapshots.md](snapshots.md#take-a-snapshot).

CAUTION: Do not enable a freeze task in TrueNAS. If you do, TrueNAS also takes unfrozen snapshots for it.

A freeze task covers one zvol. For a VM with two disks, make one task for each disk with the same schedule. Pademelon then takes both snapshots under one freeze.

### Make or change a task

1. Click **tasks**, then **new snapshot task**. Or click **add schedule** in a VM panel.
2. Choose the dataset or zvol.
3. Choose **freeze the guest** for a Pademelon task, or leave it off for a TrueNAS task.
4. Set the schedule. Refer to [The schedule editor](#the-schedule-editor).
5. Set how long each snapshot stays.
6. Optional: set the naming schema. The default is `pademelon-auto-%Y-%m-%d_%H-%M` with a freeze, and `auto-%Y-%m-%d_%H-%M` without.
7. Click **save**.

**run now** runs a task once. For a freeze task, Pademelon takes a snapshot with a freeze. For a TrueNAS task, TrueNAS runs it. The last-run line of the task shows the result.

### What you must know about freeze tasks

- Pademelon must run for a freeze task to start. Pademelon does not run the times that it missed, for example while the container restarts. The last-run line shows a gap.
- Pademelon removes the old snapshots of a freeze task, by the keep time of the task. It deletes only snapshots whose names the naming schema of the task made, and only after a run that worked. It never deletes manual snapshots or `auto-` snapshots.
- The schedule uses the clock of the container. Set `TZ` in the compose file to the time zone of the NAS, for example `TZ=Europe/London`.
- If another snapshot of the VM runs at the same time, Pademelon skips that run and shows "SKIPPED".

### Delete a task

When you delete a task, the dialog asks what to do with the snapshots that the task made:

- By default, the snapshots keep their planned removal date and expire.
- With **keep its snapshots until I remove them by hand**, they stay.

## Replication tasks

The dialog shows the TrueNAS replication tasks that send the snapshots of VM disks, with their schedule and their last run. Change them in TrueNAS.

## The trim schedule

The trim schedule trims each running VM whose agent supports `guest-fstrim`, one VM at a time, so the pool gets one burst of disk IO at a time. Refer to [guest-agent.md](guest-agent.md#trim) for what a trim does. It needs actions on.

The schedule comes from one of two places:

1. **The page.** Click the trim schedule in the **tasks** dialog and save a schedule. TrueNAS keeps it as a disabled cron job, so TrueNAS never runs it. Pademelon runs the trims on the clock of the container. Saving needs tier 3.
2. **`PADAMELON_TRIM_SCHEDULE`**, for example `0 3 * * 0`. It applies only if TrueNAS has no trim schedule.

TrueNAS keeps the schedule as a cron job with the description `Pademelon VM trim schedule (on)` or `(off)`. The job stays disabled, and its command does nothing.

CAUTION: Do not enable the cron job in TrueNAS. Pademelon runs the trims. Change the schedule in the tasks dialog.

To go back to `PADAMELON_TRIM_SCHEDULE`, delete the cron job in TrueNAS (**System → Advanced → Cron Jobs**).

Pademelon reads the schedule from TrueNAS at start and again every 5 minutes, so a change in TrueNAS also applies. **off** keeps the schedule, but no trim runs. A trim runs at most one time each hour.

## The schedule editor

The snapshot task form and the trim form share one schedule editor:

- **preset**: every hour, day, week or month. A change in a field makes the schedule custom.
- **minutes**, **hours** and **days of month**: the cron fields, for example `*/15` or `9-17`.
- **months** and **days of week**: a box for each month and each day.
- **window** (snapshot tasks only): the time of day in which the task runs.
- A calendar shows the days on which the schedule runs. Click a day to see its run times.
- **the next runs** lists the next times, in the time zone of the container.
