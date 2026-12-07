# The TrueNAS service account and API key

Pademelon talks to TrueNAS through the middleware websocket with an API
key. This page explains what the key needs, how to make one, and which
compose settings carry it.

## What each feature needs

| Feature | Browser login | `-allow-actions` | API key privileges |
|---|---|---|---|
| VM list, guest-agent stats, power state | no | no | none — no key at all |
| ZFS snapshot list, snapshot/restore/delete | no | yes | the snapshot roles alone are enough — see the scoped recipe below |
| Settings pickers (dataset list, ISO list) | no | no | dataset and file read — **the snapshot-only account is not enough** |
| VNC dialog (link, password) | yes, if a token is set | no | any middleware key; the noVNC tab button also needs the VM reads |
| VM create, clone, edit, device changes | yes, if a token is set | yes | **VM write privileges** |
| ISO upload into the image location | yes, if a token is set | no | **file write privileges** — the strongest tier |

The author's recommendation: use one key that covers the whole feature
set — an API key from an administrator account. One key, one setup, and
every feature on this page works. The trade-off is real: that key can
change your NAS through the API, so treat it like the TrueNAS admin
password.

If you only want the dashboard and snapshot features, a dedicated
service account with limited privileges is the safer choice. The
exact recipe — group, privilege, user, key, all through the NAS shell
— is [truenas-scoped-account-setup.md](truenas-scoped-account-setup.md),
and the full list of what that account may call is
[truenas-scoped-commands.md](truenas-scoped-commands.md).

Be aware of what that account does not cover: it may snapshot, and
nothing else. The settings pickers, the create wizard and the edit
dialog all answer "not authorized" — they need the dataset and VM
privileges of the wider tiers above.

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
