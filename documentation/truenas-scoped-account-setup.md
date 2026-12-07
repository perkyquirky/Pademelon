# TrueNAS service account for Pademelon snapshots

One-time NAS setup so Pademelon can create and restore zvol snapshots.
Run on the NAS shell as an admin. Note the numbers each step prints —
the next command needs them.

## Setup

- Create the group (prints the group **id**, e.g. `112`):

  ```
  midclt call group.create '{"name": "pademelon", "smb": false}'
  ```

- Read back the group's **gid** (the privilege wants the gid; user
  membership wants the id — TrueNAS tracks both):

  ```
  midclt call group.query '[["name", "=", "pademelon"]]' '{"get": true}'
  ```

- Attach the snapshot roles to the group (replace `3003` with your gid).
  Exactly these three — note `POOL_WRITE` is deliberately absent: rollback
  accepts `SNAPSHOT_WRITE`, and POOL_WRITE would also unlock the entire
  pool-mutation surface (see documentation/truenas-scoped-commands.md):

  ```
  midclt call privilege.create '{"name": "Pademelon snapshots", "local_groups": [3003], "roles": ["SNAPSHOT_READ", "SNAPSHOT_WRITE", "SNAPSHOT_DELETE"], "web_shell": false}'
  ```

- Create the service user (replace `112` with your group id from step 1).
  The password it prints is unused — this account is API-key-only:

  ```
  midclt call user.create '{"username": "pademelon", "full_name": "Pademelon service account", "random_password": true, "smb": false, "group": 112}'
  ```

- Mint the API key — the key prints exactly once, save it immediately:

  ```
  midclt call api_key.create '{"name": "pademelon", "username": "pademelon"}'
  ```

- Verify the wiring (privilege lists the group with all four roles; group
  lists the user id):

  ```
  midclt call privilege.query
  midclt call group.query '[["name", "=", "pademelon"]]' '{"get": true}'
  ```

- Hand the key to Pademelon — env var or file, same pattern as the
  dashboard token (`TRUENAS_API_KEY` / `TRUENAS_API_KEY_FILE`; see the README's auth section).

## If a step fails

- **"Object with this name already exists"** (privilege) — it exists from
  an earlier attempt; attach it to the group instead of recreating
  (real numbers, brackets stay):

  ```
  midclt call privilege.update 4 '{"local_groups": [3003]}'
  ```

- **"User lacks privilege role membership"** (api_key.create) — the
  privilege is not attached to the user's group. Run the privilege.update
  above, verify, retry.

- **"Input should be a valid dictionary"** — quoting broke; keep each
  command on a single line.

- **"Input should be a valid list"** — filters and options are two
  separate quoted arguments, never one comma-joined string.

## Teardown

- Find ids, then delete in this order (key, user, privilege, group):

  ```
  midclt call api_key.query
  midclt call api_key.delete <key id>
  midclt call user.delete <user id>
  midclt call privilege.delete <privilege id>
  midclt call group.delete <group id>
  ```
