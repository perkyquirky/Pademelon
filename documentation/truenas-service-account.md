# The TrueNAS API key

Pademelon talks to the TrueNAS middleware over its websocket API (JSON-RPC 2.0 over `wss`) with an API key. The key must have `FULL_ADMIN`. This page tells how to make the key, and how to give it to the container.

Pademelon does not start without a key. With a key that does not have `FULL_ADMIN`, it starts, but it is locked and shows the reason. [access.md](access.md#the-truenas-api-key) tells what that means.

## Make the key

Pademelon needs `FULL_ADMIN`, because it touches many parts of TrueNAS: VMs, datasets, files, snapshot tasks, cron jobs and replication. A list of roles for each part would be long, and it changes between TrueNAS releases.

CAUTION: This key can change all of your NAS through the API. Keep it as secret as the TrueNAS admin password. Do not commit it, and do not paste it into a chat.

1. Open the TrueNAS web UI.
2. Go to **Credentials → API Keys**.
3. Click **Add**.
4. Give the key the name `pademelon`. Choose an administrator account as the user, for example `truenas_admin`.
5. Click **Save**. The UI shows the key one time only.
6. Copy the key into a Docker secret file now.
7. Set `TRUENAS_USER` to the account that owns the key.

Pademelon also needs a login token. Refer to [access.md](access.md#the-login-token).

## Remove an old snapshot account

Pademelon 1.1 and older could use a `pademelon` account with the three `SNAPSHOT_*` roles only. Such a key does not work now. Make a key as above, then delete the old account.

Run these commands as an administrator in the NAS shell. Find the ids, then delete in this order: the key, the user, the privilege, the group.

```
midclt call api_key.query
midclt call api_key.delete <key id>
midclt call user.delete <user id>
midclt call privilege.delete <privilege id>
midclt call group.delete <group id>
```

## Give the key to the container

| Variable | Meaning |
|---|---|
| `TRUENAS_HOST` | The NAS address, for example `192.168.1.100`. Necessary. |
| `TRUENAS_USER` | The account that owns the key. The default is `pademelon`. |
| `TRUENAS_API_KEY_FILE` | The path to a Docker secret with the key. Use this when you can. |
| `TRUENAS_API_KEY` | The key itself. The value shows in `docker inspect`. |

Compose example:

```yaml
services:
  pademelon:
    # latest is the newest stable release. Use :nightly for the newest build. Refer to documentation/releases.md.
    image: ghcr.io/perkyquirky/pademelon:latest
    container_name: pademelon
    restart: unless-stopped
    ports:
      - "8088:8088"
    environment:
      - TZ=Europe/London
      - TRUENAS_HOST=192.168.1.100
      - TRUENAS_USER=truenas_admin
      - TRUENAS_API_KEY_FILE=/run/secrets/truenas_api_key
      # The login token, in pademelon_token.txt. Make one with: openssl rand -hex 32
      - PADAMELON_TOKEN_FILE=/run/secrets/pademelon_token
      - PADAMELON_ALLOW_ACTIONS=true
    secrets:
      - pademelon_token
      - truenas_api_key
    volumes:
      - /run/truenas_libvirt:/run/truenas_libvirt
    user: "0:0"

secrets:
  pademelon_token:
    file: ./pademelon_token.txt
  truenas_api_key:
    file: ./truenas_api_key.txt
```

This is [docker-compose.yaml](../docker-compose.yaml).

Pademelon refuses to start without `TRUENAS_HOST`, a key and a login token.

### The certificate

TrueNAS revokes an API key that it gets over plain HTTP, so Pademelon always uses `wss`. TrueNAS ships a self-signed certificate, so by default Pademelon does not check the certificate, and it logs a warning at start. To check it, give the CA bundle of the TrueNAS certificate with the `-truenas-ca-file` flag. Then a device on the network cannot read the key.

## Check the setup

1. Start the container.
2. Make sure that the log shows `TrueNAS middleware ready` with `full_admin=true`.
3. Make sure that the page shows your VMs, and that the footer shows "TrueNAS connected".
4. Open the **settings** dialog. The dataset pickers list your datasets.

If the page shows a reason in place of the VMs, do what the reason tells. When TrueNAS refuses a call, Pademelon shows the message of TrueNAS as it is.
