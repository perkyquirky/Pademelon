# Changelog

This file lists the changes in each release of Pademelon. The layout follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). The version numbers follow [Semantic Versioning](https://semver.org/).

To make a release, refer to [documentation/releases.md](documentation/releases.md). The CI uses the section of a version as the notes of its GitHub release. If a version has no section, the notes are the list of commits since the last release.

## [Unreleased]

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
