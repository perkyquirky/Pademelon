# The TrueNAS API key

Pademelon talks to the TrueNAS middleware over its websocket API (JSON-RPC 2.0 over `wss`) with an API key. This page tells how to make the key for tier 2 or tier 3, and how to give it to the container. [access.md](access.md#tiers) tells what each tier gives.

Without a key, Pademelon stays at tier 1. Leave `TRUENAS_HOST` empty for that. It is a valid setup.

## Tier 3 — an administrator key

Tier 3 uses `FULL_ADMIN`, because its features touch many parts of TrueNAS: VMs, datasets, files, snapshot tasks, cron jobs and replication. A list of roles for each part would be long, and it changes between TrueNAS releases.

CAUTION: A tier 3 key can change all of your NAS through the API. Keep it as secret as the TrueNAS admin password. Do not commit it, and do not paste it into a chat.

1. Open the TrueNAS web UI.
2. Go to **Credentials → API Keys**.
3. Click **Add**.
4. Give the key the name `pademelon`. Choose an administrator account as the user, for example `truenas_admin`.
5. Click **Save**. The UI shows the key one time only.
6. Copy the key into a Docker secret file now.
7. Set `TRUENAS_USER` to the account that owns the key.

Tier 3 also needs a login token. Refer to [access.md](access.md#the-login-token).

## Tier 2 — a scoped snapshot account

A tier 2 account can only read, make, roll back and delete snapshots. It has the roles `SNAPSHOT_READ`, `SNAPSHOT_WRITE` and `SNAPSHOT_DELETE`, and no other roles.

On TrueNAS 27, also add the role `VM_READ`. It lets Pademelon read the VM list, which TrueNAS 27 does not give through libvirt. It cannot change a VM. Refer to [access.md](access.md#truenas-27). Add `"VM_READ"` to the `roles` list in step 3.

Do not add `POOL_WRITE`. Rollback works with `SNAPSHOT_WRITE` only, and `POOL_WRITE` also allows `pool.export`, `pool.detach`, `pool.remove` and `pool.replace`.

Run these commands as an administrator in the NAS shell. Keep each command on one line. Each step prints a number that the next step needs.

1. Make the group. The command prints the group **id**, for example `112`:

   ```
   midclt call group.create '{"name": "pademelon", "smb": false}'
   ```

2. Read the **gid** of the group. The privilege needs the gid, and the user needs the id:

   ```
   midclt call group.query '[["name", "=", "pademelon"]]' '{"get": true}'
   ```

3. Attach the three roles to the group. Replace `3003` with your gid:

   ```
   midclt call privilege.create '{"name": "Pademelon snapshots", "local_groups": [3003], "roles": ["SNAPSHOT_READ", "SNAPSHOT_WRITE", "SNAPSHOT_DELETE"], "web_shell": false}'
   ```

4. Make the user. Replace `112` with your group id. The account uses only the API key, so it does not need the password that the command prints:

   ```
   midclt call user.create '{"username": "pademelon", "full_name": "Pademelon service account", "random_password": true, "smb": false, "group": 112}'
   ```

5. Make the API key. The key shows one time only. Save it now:

   ```
   midclt call api_key.create '{"name": "pademelon", "username": "pademelon"}'
   ```

6. Make sure that the privilege lists the group with the three roles, and that the group lists the user:

   ```
   midclt call privilege.query
   midclt call group.query '[["name", "=", "pademelon"]]' '{"get": true}'
   ```

The default of `TRUENAS_USER` is `pademelon`, so you do not have to set it for this account.

### If a step fails

- **"Object with this name already exists"** (privilege): the privilege exists from an earlier try. Attach it to the group. Replace `4` with the privilege id and `3003` with the gid:

  ```
  midclt call privilege.update 4 '{"local_groups": [3003]}'
  ```

- **"User lacks privilege role membership"** (`api_key.create`): the privilege is not attached to the group of the user. Do the `privilege.update` above, then try again.
- **"Input should be a valid dictionary"**: the quotes are broken. Keep each command on one line.
- **"Input should be a valid list"**: give the filters and the options as two quoted arguments, not as one.

### Remove the account

Find the ids, then delete in this order: the key, the user, the privilege, the group.

```
midclt call api_key.query
midclt call api_key.delete <key id>
midclt call user.delete <user id>
midclt call privilege.delete <privilege id>
midclt call group.delete <group id>
```

### What the scoped key can call

The middleware filters `core.get_methods` by the roles of the key. On TrueNAS 25.10.5, the scoped key sees 49 methods. An administrator key sees 769. The 49 methods are the snapshot methods below, and session and metadata methods that each logged-in session can call.

| Method | Role (one of) |
|---|---|
| `pool.snapshot.query`, `pool.snapshot.get_instance` | `SNAPSHOT_READ` |
| `pool.snapshot.create`, `.rollback`, `.clone`, `.update`, `.rename`, `.hold`, `.release` | `SNAPSHOT_WRITE` |
| `pool.dataset.destroy_snapshots` | `SNAPSHOT_WRITE` |
| `pool.snapshot.delete` | `SNAPSHOT_DELETE` |

Pademelon uses `query`, `create`, `rollback` and `delete`.

## Give the key to the container

| Variable | Meaning |
|---|---|
| `TRUENAS_HOST` | The NAS address, for example `192.168.1.100`. Empty turns the TrueNAS connection off. |
| `TRUENAS_USER` | The account that owns the key. The default is `pademelon`. |
| `TRUENAS_API_KEY_FILE` | The path to a Docker secret with the key. Use this when you can. |
| `TRUENAS_API_KEY` | The key itself. The value shows in `docker inspect`. |

Compose example for tier 3:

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

This is [docker-compose.yaml](../docker-compose.yaml) with the `TRUENAS_USER` line added. For tier 2, remove the `TRUENAS_USER` line.

Pademelon refuses to start with `TRUENAS_HOST` and no key.

### The certificate

TrueNAS revokes an API key that it gets over plain HTTP, so Pademelon always uses `wss`. TrueNAS ships a self-signed certificate, so by default Pademelon does not check the certificate, and it logs a warning at start. To check it, give the CA bundle of the TrueNAS certificate with the `-truenas-ca-file` flag. Then a device on the network cannot read the key.

## Check the setup

1. Start the container.
2. Make sure that the log shows `TrueNAS middleware integration enabled`.
3. Make sure that the footer of the page shows "TrueNAS connected".
4. For tier 2: open a VM panel. The snapshot list loads.
5. For tier 3: open the **settings** dialog. The dataset pickers list your datasets.

When TrueNAS refuses a call, Pademelon shows the message of TrueNAS as it is, also for a missing privilege. Fix the account in TrueNAS: give it the role that the message names, or use an administrator key.
