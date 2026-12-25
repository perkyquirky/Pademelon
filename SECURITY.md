# Security

This page tells which versions get security fixes, how to report a vulnerability, and what is in scope.

## Supported versions

| Version | Fixes |
|---|---|
| The newest stable release (now 2.0.x) | Yes |
| `nightly` | Yes. A fix goes to `main` first. |
| Older releases | No |

[documentation/releases.md](documentation/releases.md) tells how the release channels work.

## Report a vulnerability

CAUTION: Do not open a public issue for a vulnerability. Send it by email.

Send an email to pademelon.6w9xk@simplelogin.com. Give this information:

1. The version. `pademelon -version` shows it.
2. The TrueNAS version. Also tell if actions are on.
3. The steps that show the problem.
4. What an attacker can do with it.

Pademelon is a project of one person, done in free time. I read each report and answer as soon as I can, but I cannot promise a time. I tell you when the fix is out. If you want, I name you in the changelog.

## In scope

Pademelon has safety rules. A report that breaks one of them is in scope. For example:

- A request that gets past the login token, or past the `X-Requested-With` check.
- An API route that answers while Pademelon is locked. The routes for the login and for the reason are open by design.
- A route that changes a VM when actions are off.
- A way to send `guest-exec` to a guest.
- A libvirt write verb or a guest agent write command outside `internal/actions`.
- A download from a URL that gets past the address guard in `internal/imagefetch`.
- The token or the TrueNAS API key in a log, in a page or in an API answer.

[documentation/access.md](documentation/access.md) tells about the API key, the login and the libvirt socket.

## Out of scope

These are known and documented:

- Pademelon on a port that is reachable from the internet. Pademelon is for a home LAN only.
- The token travels in clear text on plain HTTP. Use a reverse proxy with HTTPS if you do not trust the network.
- The VM list, the guest data, the raw XML and the snapshots of each VM are open without a login, by design.
- The container runs as root and has a read-write libvirt socket. Pademelon needs it for guest agent commands.

## Third-party code

`internal/web/novnc` is an unchanged copy of [noVNC](https://github.com/novnc/noVNC). Report a vulnerability in noVNC to the noVNC project. If Pademelon uses noVNC in a way that is not safe, report that here.
