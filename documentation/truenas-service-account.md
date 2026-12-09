# The TrueNAS service account and API key

Pademelon talks to TrueNAS through the middleware websocket with an API
key. This page explains what the key needs, how to make one, and which
compose settings carry it.

## Integration tiers

Pademelon has three tiers. Each tier adds features and needs more access
on TrueNAS. Pick the lowest tier that gives you the features you want.

| Tier | TrueNAS API key | Features |
|---|---|---|
| 1 — view | none | VM list, guest-agent data (hostname, CPU, memory, IP addresses, disks, OS), power state, raw XML viewer, theming. With `-allow-actions`: power actions (start, shutdown, reboot, restart guest OS, force off, pause, resume, shut down all), disk trim and clock sync. |
| 2 — snapshots | a scoped service account with `SNAPSHOT_READ`, `SNAPSHOT_WRITE` and `SNAPSHOT_DELETE` | Everything in tier 1, plus the ZFS snapshot list per VM, manual snapshots with the guest freeze, rollback and delete. |
| 3 — full | an API key of an account with `FULL_ADMIN`, and a Pademelon login token | Everything in tier 2, plus VM create, clone, edit and delete, device add, change and remove, the VNC dialog and browser console, image upload and download from a URL, the settings pickers, scheduled snapshot tasks, zvol moves, and the guest password reset and SSH key add. |

Tier 1 needs no key: leave `TRUENAS_HOST` empty. Tier 2 setup is in
[truenas-scoped-account-setup.md](truenas-scoped-account-setup.md). The
list of the methods that account can call is in
[truenas-scoped-commands.md](truenas-scoped-commands.md). For tier 3,
make the key as described below, from an account with `FULL_ADMIN`.

Tier 3 uses `FULL_ADMIN` because its features touch many areas of
TrueNAS: VMs, datasets, files, snapshot tasks and replication. A role
list for each area is long and changes between TrueNAS releases.

CAUTION: A tier 3 key can change everything on your NAS through the API.
Keep it as secret as the TrueNAS admin password.

CAUTION: At tier 3, the login token can set the password of any user in
any guest that has the agent, and can add SSH keys. Thus the token gives
root access to these guests. Keep it as secret as a root password.
Pademelon sends the password over the same connection as the token. Use
HTTPS (for example a reverse proxy) if you do not trust the network.

Tier 3 needs a Pademelon login token (`PADAMELON_TOKEN`). Without one,
Pademelon stays at tier 2 and the footer tells you why: every device on
your network could otherwise use the tier 3 features. The token must be
at least 16 characters, and Pademelon refuses the example value from the
compose files. Generate one with `openssl rand -hex 32`.

The API key travels in the login to TrueNAS. Set `-truenas-ca-file` to
the TrueNAS certificate, so that Pademelon checks it and the key cannot
be read on the network. Without it, Pademelon logs a warning at start.

Browser login: when a token is set, every route that changes something
or shows a secret (a console password) needs the login. Actions also
need `-allow-actions`.

## Create the API key

1. Open the TrueNAS web UI.
2. Go to **Credentials → API Keys**.
3. Click **Add**.
4. Name the key `pademelon`.
5. Save. The UI shows the key value exactly once.
6. Copy the key into your compose file or your Docker secret now.

For the full feature set, create the key while signed in as an
administrator, or create it under an administrator's account. Note which
account owns the key — the `TRUENAS_USER` setting below must name that
same account.

CAUTION: An administrator's API key grants full control of the NAS. Do
not commit it, do not paste it into chat, and do not expose Pademelon to
the internet. The auth layer is for a home LAN, not for the open web.

## Docker compose settings

| Variable | Meaning |
|---|---|
| `TRUENAS_HOST` | The NAS address, e.g. `192.168.1.100`. Empty turns the middleware integration off. |
| `TRUENAS_USER` | The account that owns the API key. Default `pademelon`; use `root` for an administrator's key. |
| `TRUENAS_API_KEY` | The key itself. |
| `TRUENAS_API_KEY_FILE` | Path to a Docker secret that holds the key. Use this instead of `TRUENAS_API_KEY` when you can. |
| `PADAMELON_TOKEN` | The browser login token. Required together with the next line for every write feature. |
| `PADAMELON_ALLOW_ACTIONS` | Set to `true` to unlock the write routes: power actions, snapshot changes, VM create and edit. |

The certificate check is a flag, not a variable: `-truenas-ca-file`
points at a CA bundle. Leave it out and the connection skips
verification, which is the default because TrueNAS ships a
self-signed certificate.

## Compose example — full feature set

```yaml
services:
  pademelon:
    image: ghcr.io/perkyquirky/pademelon:latest
    container_name: pademelon
    restart: unless-stopped
    ports:
      - "8088:8088"
    environment:
      - TRUENAS_HOST=192.168.1.100
      - TRUENAS_USER=root
      # Generate with: openssl rand -hex 32
      - PADAMELON_TOKEN=change-me-to-your-generated-token
      - PADAMELON_ALLOW_ACTIONS=true
    secrets:
      - source: pademelon_truenas_key
        target: truenas_key
    volumes:
      - /run/truenas_libvirt:/run/truenas_libvirt
    user: "0:0"

secrets:
  pademelon_truenas_key:
    file: ./pademelon-truenas-key.txt
```

For the secret variant, also set the file path variable:

```yaml
    environment:
      - TRUENAS_API_KEY_FILE=/run/secrets/truenas_key
```

If you prefer the key inline, replace the secrets block with:

```yaml
    environment:
      - TRUENAS_API_KEY=paste-your-api-key-here
```

## Verify the setup

1. Start the container.
2. Check the log for `TrueNAS middleware integration enabled`.
3. Open the dashboard's settings dialog. The image location and zvol
   location pickers list your datasets.
4. Open the create wizard. The clone list and the bridge list load.
5. Try the feature you care about.

When a call is refused, Pademelon shows the middleware's own message
verbatim — including privilege errors. The fix is on the TrueNAS
account, not in Pademelon: give the key's account the privilege the
message names, or move to an administrator's key.

## Without a key at all

Leave `TRUENAS_HOST` unset and Pademelon stays a read-only dashboard:
VM list, guest-agent stats, power state, raw XML. No snapshot list, no
settings pickers, no create or edit. That is a valid deployment.
