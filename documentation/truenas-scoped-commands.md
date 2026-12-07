# TrueNAS — methods callable by the Pademelon service account

Captured 2026-09-07 from a live TrueNAS 25.10.5 by calling `core.get_methods`
with the scoped service-account API key. The middleware privilege-filters
that call, so this list is exactly what the key may do — anything else
returns `[EACCES] Not authorized` (JSON-RPC `-32001`, data `error: 13`).

For comparison: an admin key sees 769 methods; this account sees 49.

## The privilege

Three roles, deliberately: `SNAPSHOT_READ`, `SNAPSHOT_WRITE`,
`SNAPSHOT_DELETE`. Attached to the `pademelon` group; the user and its API
key inherit them. Setup recipe: documentation/truenas-scoped-account-setup.md.
Key access and compose settings: documentation/truenas-service-account.md.

An earlier version of the privilege also carried `POOL_WRITE` (believed
needed for rollback). Enumerating the callable surface showed it unlocked
the entire pool-mutation family — `pool.export`, `pool.detach`,
`pool.remove`, `pool.scrub.*`, `pool.replace` — none of it snapshot work.
`pool.snapshot.rollback` accepts `SNAPSHOT_WRITE` on its own, so
`POOL_WRITE` was dropped: every snapshot method survived, and the callable
list shrank from 83 to 49 with all pool-destruction verbs gone. Verified
live: create/query/delete cycle green on the three-role account.

## The snapshot family — what Pademelon actually uses

| Method | Required role (any of) |
|---|---|
| `pool.snapshot.query` | `SNAPSHOT_READ` *(or READONLY/REPLICATION/SHARING admin)* |
| `pool.snapshot.get_instance` | `SNAPSHOT_READ` *(or the above)* |
| `pool.snapshot.create` | `SNAPSHOT_WRITE` *(or REPLICATION_ADMIN)* |
| `pool.snapshot.delete` | `SNAPSHOT_DELETE` |
| `pool.snapshot.rollback` | `SNAPSHOT_WRITE` *(or POOL_WRITE / REPLICATION_ADMIN)* |
| `pool.snapshot.clone` | `SNAPSHOT_WRITE` *(or REPLICATION_ADMIN)* |
| `pool.snapshot.update` | `SNAPSHOT_WRITE` *(or REPLICATION_ADMIN)* |
| `pool.snapshot.rename` | `SNAPSHOT_WRITE` *(or REPLICATION_ADMIN)* |
| `pool.snapshot.hold` | `SNAPSHOT_WRITE` *(or REPLICATION_ADMIN)* |
| `pool.snapshot.release` | `SNAPSHOT_WRITE` *(or REPLICATION_ADMIN)* |
| `pool.dataset.destroy_snapshots` | `SNAPSHOT_WRITE` *(or REPLICATION_ADMIN)* |

`pool.dataset.destroy_snapshots` rides in with `SNAPSHOT_WRITE` — it is the
bulk variant of the delete Pademelon already uses per-snapshot, so it is
accepted scope, not an accident. Nothing outside the snapshot surface is
callable.

## Full list by namespace (49)

### auth (10) — login/session plumbing, open to any authenticated session

- `auth.generate_token`
- `auth.login`
- `auth.login_ex`
- `auth.login_ex_continue`
- `auth.login_with_api_key`
- `auth.login_with_token`
- `auth.logout`
- `auth.me`
- `auth.mechanism_choices` *
- `auth.set_attribute`

### core (13) — session/job machinery, open to any authenticated session

- `core.bulk`
- `core.download`
- `core.get_jobs`
- `core.get_methods`
- `core.get_services`
- `core.job_abort`
- `core.job_download_logs`
- `core.job_wait`
- `core.ping`
- `core.resize_shell`
- `core.set_options`
- `core.subscribe`
- `core.unsubscribe`

`core.subscribe` matters: the login allowlist included
`SUBSCRIBE pool.snapshot.query` — the middleware has a pub-sub side, so a
future Pademelon could be told when snapshots change instead of polling.

### pool.snapshot (10) + pool.dataset (1)

See the snapshot family table above.

### system / misc (9) — open to any authenticated session

- `system.boot_id`
- `system.version`
- `system.version_short`
- `system.advanced.login_banner`
- `directoryservices.status`
- `privilege.roles`
- `truenas.managed_by_truecommand`
- `user.has_local_administrator_set_up`
- `user.renew_2fa_secret`
- `user.set_password`
- `user.setup_local_administrator`

`user.set_password` appears unguarded but is self-service; the account's
password is random and unused either way.

### Choices/enum endpoints (*) — listed despite declared roles

- `interface.lacpdu_rate_choices`
- `interface.xmit_hash_policy_choices`
- `system.advanced.syslog_certificate_authority_choices`
- `tunable.tunable_type_choices`

These declare read-ish roles in the schema yet appear in the callable
list; choice endpoints seem open to any authenticated session. Harmless
(metadata only), noted as an open question.

## Error shapes worth remembering

- Refused method: `-32001 Method call error`, data `error: 13` (`EACCES`).
- Delete of a snapshot that no longer exists: `-32602 Invalid params`,
  data `errname: EINVAL`, reason `[ENOENT] ... not found` — treat as
  "already gone", not a crash.
- The client library must always send `"params": []` — `null` is rejected
  (`-32600 'params' member must be of type array`).
