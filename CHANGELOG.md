# Changelog

This file lists the changes in each release of Pademelon. The layout follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). The version numbers follow [Semantic Versioning](https://semver.org/).

To make a release, refer to [documentation/releases.md](documentation/releases.md). The CI uses the section of a version as the notes of its GitHub release. If a version has no section, the notes are the list of commits since the last release.

## [Unreleased]

## [2.1.0]

### Added

- The `PADAMELON_LISTEN` variable changes the port in the container, for example `PADAMELON_LISTEN=:9000`. Change the right side of the `ports` line to match, for example `"9000:9000"`. The default is still 8088, so an existing setup needs no change.
- The Docker healthcheck reads `PADAMELON_LISTEN` too, so it probes the correct port. It does not see the `-listen` flag. The flag still works, and it wins over the variable.

### Changed

- The compose files and the setup guide show `PADAMELON_LISTEN`, and tell why `TZ` must be the time zone of the NAS. Without `TZ`, Pademelon uses UTC, and the schedules run at the wrong local time.

## [2.0.0]

### Breaking change: read this before you upgrade from 1.x

> [!WARNING]
> Pademelon now needs a TrueNAS API key with `FULL_ADMIN` and a login token. A 1.x setup without them stops working after the upgrade.

Pademelon 2.0 needs all three of these:

| Setting | Value |
|---|---|
| `TRUENAS_HOST` | The address of your NAS. |
| `TRUENAS_API_KEY_FILE` or `TRUENAS_API_KEY` | A TrueNAS API key with `FULL_ADMIN`. Set `TRUENAS_USER` to the account of the key. |
| `PADAMELON_TOKEN_FILE` or `PADAMELON_TOKEN` | A login token of 16 characters or more. |

These 1.x setups need a change:

- a setup without a TrueNAS API key;
- a setup with the scoped `SNAPSHOT_*` key;
- a setup without a login token.

To upgrade:

1. Make an administrator API key. Refer to [how to make the key](https://github.com/perkyquirky/Pademelon/blob/v2.0.0/documentation/truenas-service-account.md).
2. Set the three settings in your compose file, and set `TRUENAS_USER`. Refer to [the compose file](https://github.com/perkyquirky/Pademelon/blob/v2.0.0/docker-compose.yaml).
3. Pull the new image, then start the container again.

If a setting is missing, the page and the container log name it. Pademelon shows no VMs until you set it.

To stay on 1.x for now, use the image tag `1.1`.

### Added

- After the upgrade, the page shows a notice one time in each browser. The container log gives the same notice at each start.
- Without a necessary setting, Pademelon starts in setup mode. The page tells what to set.
- The snapshot dialog has an optional field for the name of a manual snapshot.
- On TrueNAS 27, the create wizard and the edit dialog have a **video card** setting: VGA, QXL or VirtIO.
- Support for TrueNAS Scale 27, made from its source code. It is not tested on a TrueNAS 27 system. Refer to [the TrueNAS 27 notes](https://github.com/perkyquirky/Pademelon/blob/v2.0.0/documentation/access.md#truenas-27).
- A security policy, a guide for contributors and an accessibility page.

### Changed

- The three integration tiers are gone. Pademelon has one level of access. It stays locked until TrueNAS confirms that the API key has `FULL_ADMIN`, and the page shows the reason.
- The lists of datasets, ISOs, disk images and snapshot tasks need the login. Before, each device on the network could read them.
- The header buttons wrap to a second line when they do not fit.
- A stopped VM box shows a different background, not faded text.
- Muted text in the bento and dracula themes has more contrast. Accent text and the focus outline in 5 themes also have more contrast.
- The guest OS picker has a text in all languages. These translations are machine drafts.
- The CI uses versions of the GitHub Actions that run on Node.js 24.

### Fixed

- On TrueNAS 27, the snapshot list shows the dates and the sizes.
- On TrueNAS 27, the network list shows the interfaces, not "BRIDGE" and "MACVLAN".
- A MAC address with hyphens or with no separator goes to TrueNAS with colons. TrueNAS 27 refuses the other forms.
- The name of a field with a ⓘ hint belongs to the field again. A click on the name does not open the hint, and a screen reader reads the name.
- A slow reply cannot fill the edit dialog or the console dialog with the data of another VM.
- The restore dialog starts on the staged mode each time. It shows an error inside the dialog, and one click sends one request.
- The "not responding" badge and the status dots stay correct after a poll.
- A text selection in the VM panel stays during a poll. The scheduled snapshots stay after a panel update.
- Without a login, a click on a VM does not count as a failed login.
- Old finished jobs do not show again in the status line.
- The copy buttons also work over plain HTTP.
- The create button waits for the wizard lists.
- The login token does not stay in the login dialog.
- On a phone, the task rows, a long file name and the power menu have room.
- Arabic pages show names, sizes and addresses in the correct order.
- The console toolbar does not cover the VM screen on a narrow window.

## [1.1.1]

This release changes only the documentation and the compose files. The image has the same code as 1.1.0.

### Changed

- `docker-compose.yaml` runs tier 2 with actions on. It reads the token and the TrueNAS API key from Docker secret files.
- `docker-compose-examples.yaml` shows each option with its default, and lists the current themes.
- The setup guide shows the two ways to give the token: a secret file or the value in the compose file.

### Fixed

- The API key examples in the setup guide and the service account guide use the same secret name as the compose files, `truenas_api_key`. The setup guide example did not define its secret.

## [1.1.0]

### Added

- The create wizard has a guest OS picker. It sets the guest clock and the Hyper-V enlightenments. Linux and BSD get UTC and no Hyper-V enlightenments. Windows gets LOCAL and the Hyper-V enlightenments.

### Changed

- The default guest clock in the create wizard is UTC, not LOCAL.

## [1.0.0]

The first release with version numbers. Before 1.0.0, each push to `main` updated the `latest` image.

### Added

- Monitoring: a live VM list, guest agent data, CPU, memory, disks, network, clock drift and logged-in users.
- Power actions: start, shut down, reboot, restart guest OS, force off, pause and resume.
- VM creation, clone, edit and delete, with a device editor and zvol moves.
- ISO and disk image upload and download, with the SHA-256 check and automatic decompression.
- Snapshots with a guest freeze, restore, delete and scheduled snapshot tasks.
- Guest tools: trim, clock sync, guest passwords and SSH keys.
- The browser console (noVNC), with the paste feature, keyboard layouts and a compression setting.
- 13 languages, accessibility coverage, themes and a mobile layout.
- Release channels: the `nightly` image from `main`, and version images from tags on `stable`.

### Fixed

- A VM in the "suspended" state (guest sleep, ACPI S3) can now resume. Resume sends a PM wakeup.
- Force off now works in each state except "stopped": "suspended", "shutting down", "crashed", "blocked", "unknown" and "not responding".
