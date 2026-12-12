# Pademelon documentation

Each page covers one subject. The [project README](../README.md) lists the features. These pages tell how they work.

## Start here

- [setup.md](setup.md): install the guest agent, run the container, and check that it works.
- [configuration.md](configuration.md): each setting, flag and timer.
- [access.md](access.md): the three tiers, the login token, actions, and the permissions of the container.
- [truenas-service-account.md](truenas-service-account.md): make the TrueNAS API key for tier 2 or tier 3.

## Features

- [guest-agent.md](guest-agent.md): what the QEMU guest agent shows and does, and why there is no `guest-exec`.
- [vm-creation.md](vm-creation.md): the create wizard, VMs from a disk image, clone and delete.
- [vm-management.md](vm-management.md): power actions, the edit dialog, devices, zvol moves and the raw XML.
- [images.md](images.md): ISO and disk image upload and download, compression and the SHA-256 check.
- [snapshots.md](snapshots.md): snapshots with a guest freeze, restore and delete.
- [tasks.md](tasks.md): scheduled snapshot tasks, replication tasks and the trim schedule.
- [console.md](console.md): the browser console and typing text into a VM.
- [interface.md](interface.md): settings, languages, accessibility, themes and the mobile layout.

## Background

- [architecture.md](architecture.md): how Pademelon works inside, and how it compares with other hypervisors.
- [development.md](development.md): build, test, the CI rules and ideas for later.
- [troubleshooting.md](troubleshooting.md): common problems, and shell commands for the NAS.
- [releases.md](releases.md): the nightly and stable channels, the image tags, and how to make a release.
- [ai-use.md](ai-use.md): how this project uses AI.
