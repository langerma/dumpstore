# API Reference

All endpoints are served at `http://<host>:8080`. The API is JSON over HTTP. The exceptions are the login form (`POST /auth/login`, form-encoded), the event stream (`GET /api/v1/events`, `text/event-stream`) and `GET /metrics` (Prometheus text).

## Endpoints

The complete endpoint list is the OpenAPI document, generated from the server's route registry, so it always matches the running version:

- served by dumpstore at `GET /api/v1/openapi.json` (authenticated)
- committed in the repository as [`api/openapi.json`](https://github.com/langerma/dumpstore/blob/main/api/openapi.json); CI fails when it is stale

It lists every operation with its method and path, parameters, request and response schemas, documented error statuses, and SDK names (`operationId`; Forge's `x-forge-group-name` / `x-forge-method-name` and Fern's `x-fern-sdk-*`). CI generates and type-checks a TypeScript SDK from it with [Forge](https://github.com/cloudflare/forge). Generated SDKs percent-encode names in paths themselves. To browse it:

```bash
# a self-contained HTML reference (Redocly CLI 2.x)
npx @redocly/cli build-docs api/openapi.json -o api-reference.html
```

Any OpenAPI 3.1 tool works as well (Swagger UI, Stoplight, client generators).

Conventions that apply to every operation:

- **Paths** live under `/api/v1`. Dataset, snapshot and device names contain `/` and `@`: percent-encode them as one path segment (`/api/v1/datasets/tank%2Fdata/acl`). Reverse proxies must forward `%2F` undecoded, see [[Installation]].
- **Writes** (`POST`, `PUT`, `PATCH`, `DELETE`) accept an optional `X-Operation-ID` header and return `tasks` (the op-log steps); see [Operations](#operations) below.
- **Errors** share one body, `{"error": "…"}`, plus `tasks` for a failed write and `conflicts` for the reference guard's `409`.
- **Request bodies** are JSON and capped at 1 MiB; a larger one gets `413` before it is read into memory (#280). A body must be sent as `Content-Type: application/json`, anything else gets `415` (#219).
- **Cross-origin writes:** a `POST`, `PUT`, `PATCH` or `DELETE` from a browser page on another origin (`Sec-Fetch-Site: cross-site` or `same-site`, or in older browsers an `Origin` that doesn't match `Host`) gets `403 {"error":"cross-origin request refused"}`, whatever credentials it carries (#219). Requests without those headers — curl, scripts, other non-browser clients — are unaffected.

The sections below describe behaviour the schema can't express: validation rules, what runs on the host, side effects and SSE topics. Where they and the spec disagree, the spec is right; please report it.

## Endpoint index

<!-- BEGIN GENERATED endpoint index: make openapi -->

Generated from the route registry by `make openapi`; don't edit by hand. Each path links to its section below.

**auth**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/login`](#get-login) | HTML login form |
| `POST` | [`/auth/login`](#post-authlogin) | Log in and receive a session cookie |
| `POST` | [`/auth/logout`](#post-authlogout) | Log out (clears the session) and redirect to /login |
| `GET` | [`/api/v1/auth/whoami`](#get-apiv1authwhoami) | The authenticated user |
| `GET` | [`/api/v1/auth/config`](#get-apiv1authconfig) | Admin username and session lifetime |
| `PUT` | [`/api/v1/auth/password`](#put-apiv1authpassword) | Change the admin password (ends all sessions) |
| `PUT` | [`/api/v1/auth/username`](#put-apiv1authusername) | Change the admin username (ends all sessions) |

**system**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/system/info`](#get-apiv1systeminfo) | Host, OS, ZFS and software information |
| `GET` | [`/api/v1/system/network`](#get-apiv1systemnetwork) | Network interfaces and addresses |
| `GET` | [`/api/v1/system/version`](#get-apiv1systemversion) | OpenZFS version |
| `GET` | [`/api/v1/system/smart`](#get-apiv1systemsmart) | SMART health of all drives |
| `GET` | [`/api/v1/system/schema`](#get-apiv1systemschema) | Dataset property metadata and ZFS capabilities for the UI |

**operations**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/operations/{id}`](#get-apiv1operationsid) | State, steps and result of a write operation |

**events**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/events`](#get-apiv1events) | Server-sent event stream |

**metrics**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/metrics`](#get-metrics) | Prometheus metrics |

**pools**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/pools`](#get-apiv1pools) | List pools |
| `GET` | [`/api/v1/pools/status`](#get-apiv1poolsstatus) | Detailed status (vdev tree, scan, errors) of all pools |
| `GET` | [`/api/v1/pools/iostat`](#get-apiv1poolsiostat) | Per-pool I/O statistics |
| `POST` | [`/api/v1/pools`](#post-apiv1pools) | Create a pool |
| `GET` | [`/api/v1/pools/importable`](#get-apiv1poolsimportable) | Pools available for import |
| `POST` | [`/api/v1/pools/import`](#post-apiv1poolsimport) | Import a pool |
| `POST` | [`/api/v1/pools/{pool}/export`](#post-apiv1poolspoolexport) | Export a pool |
| `POST` | [`/api/v1/pools/{pool}/vdevs`](#post-apiv1poolspoolvdevs) | Add a data vdev |
| `POST` | [`/api/v1/pools/{pool}/cache`](#post-apiv1poolspoolcache--log--spare--special--dedup) | Add cache (L2ARC) devices |
| `POST` | [`/api/v1/pools/{pool}/log`](#post-apiv1poolspoolcache--log--spare--special--dedup) | Add a log (SLOG) vdev |
| `POST` | [`/api/v1/pools/{pool}/special`](#post-apiv1poolspoolcache--log--spare--special--dedup) | Add a special (metadata / small blocks) vdev |
| `POST` | [`/api/v1/pools/{pool}/dedup`](#post-apiv1poolspoolcache--log--spare--special--dedup) | Add a dedup-table vdev |
| `POST` | [`/api/v1/pools/{pool}/spare`](#post-apiv1poolspoolcache--log--spare--special--dedup) | Add hot spares |
| `DELETE` | [`/api/v1/pools/{pool}/devices/{device}`](#delete-apiv1poolspooldevicesdevice) | Remove a device from a pool |
| `POST` | [`/api/v1/pools/{pool}/devices/{device}/replace`](#post-apiv1poolspooldevicesdevicereplace) | Replace a device |
| `POST` | [`/api/v1/pools/{pool}/devices/{device}/offline`](#post-apiv1poolspooldevicesdeviceoffline) | Take a device offline |
| `POST` | [`/api/v1/pools/{pool}/devices/{device}/online`](#post-apiv1poolspooldevicesdeviceonline) | Bring a device online |
| `POST` | [`/api/v1/pools/{pool}/scrub`](#post-apiv1poolspoolscrub) | Start a scrub |
| `DELETE` | [`/api/v1/pools/{pool}/scrub`](#delete-apiv1poolspoolscrub) | Cancel a running scrub |
| `GET` | [`/api/v1/pools/scrub-schedules`](#get-apiv1poolsscrub-schedules) | Scrub schedules and the OS's own scrub job |
| `PUT` | [`/api/v1/pools/{pool}/scrub-schedule`](#put-apiv1poolspoolscrub-schedule) | Set a pool's scrub schedule |
| `DELETE` | [`/api/v1/pools/{pool}/scrub-schedule`](#delete-apiv1poolspoolscrub-schedule) | Remove a pool's scrub schedule |

**devices**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/devices`](#get-apiv1devices) | Block devices, with pool membership |

**datasets**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/datasets`](#get-apiv1datasets) | List datasets and volumes |
| `POST` | [`/api/v1/datasets`](#post-apiv1datasets) | Create a filesystem or volume |
| `PATCH` | [`/api/v1/datasets/{name}`](#patch-apiv1datasetsname) | Set dataset properties |
| `DELETE` | [`/api/v1/datasets/{name}`](#delete-apiv1datasetsname) | Destroy a dataset or volume |
| `GET` | [`/api/v1/datasets/{name}/properties`](#get-apiv1datasetsnameproperties) | All properties of a dataset, with source |
| `POST` | [`/api/v1/datasets/{name}/rename`](#post-apiv1datasetsnamerename) | Rename a dataset |
| `POST` | [`/api/v1/datasets/{name}/rewrite`](#post-apiv1datasetsnamerewrite) | Rewrite dataset data in place (background job) |
| `GET` | [`/api/v1/datasets/{name}/userspace`](#get-apiv1datasetsnameuserspace) | Per-user or per-group space usage and quotas |
| `PUT` | [`/api/v1/datasets/{name}/quotas`](#put-apiv1datasetsnamequotas) | Set or clear a user or group quota |
| `GET` | [`/api/v1/datasets/{name}/owner`](#get-apiv1datasetsnameowner) | Owner and group of the mountpoint |
| `PUT` | [`/api/v1/datasets/{name}/owner`](#put-apiv1datasetsnameowner) | Change owner and group of the mountpoint |
| `GET` | [`/api/v1/datasets/acl-status`](#get-apiv1datasetsacl-status) | Which datasets carry ACLs |
| `GET` | [`/api/v1/datasets/{name}/acl`](#get-apiv1datasetsnameacl) | ACL of a dataset's mountpoint |
| `POST` | [`/api/v1/datasets/{name}/acl/entries`](#post-apiv1datasetsnameaclentries) | Add or update an ACL entry |
| `DELETE` | [`/api/v1/datasets/{name}/acl/entries`](#delete-apiv1datasetsnameaclentries) | Remove an ACL entry |
| `GET` | [`/api/v1/datasets/{name}/auto-snapshot`](#get-apiv1datasetsnameauto-snapshot) | Auto-snapshot properties of a dataset |
| `PUT` | [`/api/v1/datasets/{name}/auto-snapshot`](#put-apiv1datasetsnameauto-snapshot) | Set auto-snapshot properties of a dataset |

**snapshots**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/snapshots`](#get-apiv1snapshots) | List snapshots |
| `POST` | [`/api/v1/snapshots`](#post-apiv1snapshots) | Create a snapshot |
| `DELETE` | [`/api/v1/snapshots/{snap}`](#delete-apiv1snapshotssnap) | Destroy a snapshot |
| `POST` | [`/api/v1/snapshots/batch-delete`](#post-apiv1snapshotsbatch-delete) | Destroy several snapshots |
| `POST` | [`/api/v1/snapshots/{snap}/clone`](#post-apiv1snapshotssnapclone) | Clone a snapshot into a new dataset |
| `POST` | [`/api/v1/snapshots/{snap}/send`](#post-apiv1snapshotssnapsend) | Send a snapshot to another dataset (background job) |
| `GET` | [`/api/v1/snapshots/{snap}/diff`](#get-apiv1snapshotssnapdiff) | Files changed between a snapshot and a later snapshot or the live filesystem |

**autoSnapshot**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/auto-snapshot/schedules`](#get-apiv1auto-snapshotschedules) | Auto-snapshot properties of all datasets |
| `GET` | [`/api/v1/auto-snapshot/status`](#get-apiv1auto-snapshotstatus) | Who runs auto-snapshots (OS daemon or dumpstore) and last runs |
| `POST` | [`/api/v1/auto-snapshot/takeover`](#post-apiv1auto-snapshottakeover) | Disable the OS daemon and let dumpstore run auto-snapshots |
| `POST` | [`/api/v1/auto-snapshot/release`](#post-apiv1auto-snapshotrelease) | Hand auto-snapshots back to the OS daemon |

**replication**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/replication/tasks`](#get-apiv1replicationtasks) | List replication tasks |
| `POST` | [`/api/v1/replication/tasks`](#post-apiv1replicationtasks) | Create a replication task |
| `PATCH` | [`/api/v1/replication/tasks/{id}`](#patch-apiv1replicationtasksid) | Update a replication task |
| `DELETE` | [`/api/v1/replication/tasks/{id}`](#delete-apiv1replicationtasksid) | Delete a replication task |
| `POST` | [`/api/v1/replication/tasks/{id}/run`](#post-apiv1replicationtasksidrun) | Run a replication task now (background job) |
| `GET` | [`/api/v1/replication/tasks/{id}/history`](#get-apiv1replicationtasksidhistory) | Recent runs of a replication task |

**jobs**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/jobs`](#get-apiv1jobs) | List background jobs |
| `GET` | [`/api/v1/jobs/{id}`](#get-apiv1jobsid) | Get a background job |
| `POST` | [`/api/v1/jobs/{id}/cancel`](#post-apiv1jobsidcancel) | Cancel a running job |
| `DELETE` | [`/api/v1/jobs/{id}`](#delete-apiv1jobsid) | Remove a finished job |

**users**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/users`](#get-apiv1users) | List local users |
| `POST` | [`/api/v1/users`](#post-apiv1users) | Create a local user |
| `PUT` | [`/api/v1/users/{name}`](#put-apiv1usersname) | Modify a local user |
| `DELETE` | [`/api/v1/users/{name}`](#delete-apiv1usersname) | Delete a local user |
| `GET` | [`/api/v1/users/{name}/ssh-keys`](#get-apiv1usersnamessh-keys) | List a user's SSH keys |
| `POST` | [`/api/v1/users/{name}/ssh-keys`](#post-apiv1usersnamessh-keys) | Add an SSH key |
| `DELETE` | [`/api/v1/users/{name}/ssh-keys/{fingerprint}`](#delete-apiv1usersnamessh-keysfingerprint) | Remove an SSH key by its SHA256 fingerprint |

**groups**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/groups`](#get-apiv1groups) | List local groups |
| `POST` | [`/api/v1/groups`](#post-apiv1groups) | Create a local group |
| `PUT` | [`/api/v1/groups/{name}`](#put-apiv1groupsname) | Rename a group or change its GID or members |
| `DELETE` | [`/api/v1/groups/{name}`](#delete-apiv1groupsname) | Delete a local group |

**smb**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/smb/status`](#get-apiv1smbstatus) | Samba initialisation state and wsdd status |
| `POST` | [`/api/v1/smb/init`](#post-apiv1smbinit) | Initialise Samba (dumpstore takes over smb.conf) |
| `POST` | [`/api/v1/smb/wsdd/apply`](#post-apiv1smbwsddapply) | Take over the wsdd configuration |
| `GET` | [`/api/v1/smb/shares`](#get-apiv1smbshares) | List SMB usershares |
| `PUT` | [`/api/v1/smb/shares/{name}`](#put-apiv1smbsharesname) | Share a dataset over SMB |
| `DELETE` | [`/api/v1/smb/shares/{name}`](#delete-apiv1smbsharesname) | Remove an SMB share |
| `GET` | [`/api/v1/smb/users`](#get-apiv1smbusers) | List Samba users |
| `PUT` | [`/api/v1/smb/users/{name}`](#put-apiv1smbusersname) | Register a user with Samba |
| `DELETE` | [`/api/v1/smb/users/{name}`](#delete-apiv1smbusersname) | Remove a user from Samba |
| `GET` | [`/api/v1/smb/homes`](#get-apiv1smbhomes) | The [homes] share |
| `PUT` | [`/api/v1/smb/homes`](#put-apiv1smbhomes) | Enable or update the [homes] share |
| `DELETE` | [`/api/v1/smb/homes`](#delete-apiv1smbhomes) | Disable the [homes] share |
| `GET` | [`/api/v1/smb/timemachine`](#get-apiv1smbtimemachine) | List Time Machine shares |
| `PUT` | [`/api/v1/smb/timemachine/{name}`](#put-apiv1smbtimemachinename) | Create a Time Machine share |
| `DELETE` | [`/api/v1/smb/timemachine/{name}`](#delete-apiv1smbtimemachinename) | Delete a Time Machine share |

**iscsi**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/iscsi/targets`](#get-apiv1iscsitargets) | List iSCSI targets |
| `POST` | [`/api/v1/iscsi/targets`](#post-apiv1iscsitargets) | Export a zvol as an iSCSI target |
| `DELETE` | [`/api/v1/iscsi/targets/{iqn}`](#delete-apiv1iscsitargetsiqn) | Delete an iSCSI target |
| `GET` | [`/api/v1/iscsi/status`](#get-apiv1iscsistatus) | iSCSI backend and initialisation state (ctld init gate on FreeBSD) |
| `POST` | [`/api/v1/iscsi/init`](#post-apiv1iscsiinit) | Initialise ctld: back up and take over /etc/ctl.conf (FreeBSD) |

**services**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/services`](#get-apiv1services) | Status of managed services |
| `POST` | [`/api/v1/services/{service}/{action}`](#post-apiv1servicesserviceaction) | Start, stop, restart, enable or disable a service |

**tls**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/tls`](#get-apiv1tls) | TLS configuration and certificate details |
| `PATCH` | [`/api/v1/tls`](#patch-apiv1tls) | Use an existing certificate and key |
| `POST` | [`/api/v1/tls/self-signed`](#post-apiv1tlsself-signed) | Generate a self-signed certificate |
| `POST` | [`/api/v1/tls/acme/issue`](#post-apiv1tlsacmeissue) | Issue a certificate via ACME |
| `POST` | [`/api/v1/tls/acme/renew`](#post-apiv1tlsacmerenew) | Renew the ACME certificate |

**meta**

| Method | Path | Summary |
|---|---|---|
| `GET` | [`/api/v1/openapi.json`](#get-apiv1openapijson) | This OpenAPI document |

<!-- END GENERATED -->

## Authentication

All routes except `/login`, `/auth/*`, `/images/*` and the paths in `unprotected_paths` (default `["/metrics"]`, prefix match) require one of:

- a valid `dumpstore_session` cookie (from `POST /auth/login`), or
- an `X-Remote-User` header on a request whose source IP is inside a `trusted_proxies` CIDR.

Unauthenticated requests to `/api/*` (or with `Accept: application/json`) get `401 {"error":"unauthorized"}`; anything else is redirected (`302`) to `/login`.

A path with a `.` or `..` segment after percent-decoding (e.g. `/metrics/..%2fapp.js`) is refused with `400 {"error":"invalid request path"}` before any of this, with or without a session, so no allowlisted prefix can be used to reach another route (#269). Dots inside a name (`tank%2Fmy.data`) are not segments and pass.

If no password is configured, dumpstore binds to `127.0.0.1:8080` only, and no login can succeed until one is set with `dumpstore --set-password`.

Sessions are kept in memory: a restart (an upgrade included) logs everyone out. This is intended (#317): restarting the service revokes every session, and no session token is ever written to disk. Expiry is fixed at login time + `session_ttl` (default `24h`), not extended by activity.

### GET /login

Serves the HTML login form. Redirects (`302`) to `/` if the request already carries a valid session cookie. The `error` query parameter is shown above the form (HTML-escaped); the username field is left empty, so the page doesn't reveal the admin username (#220). `POST /auth/login` checks the password even when the username is wrong and compares the username in constant time, so response timing doesn't reveal it either.

### POST /auth/login

Form-encoded (`application/x-www-form-urlencoded`), not JSON.

| Field | Required | Description |
|-------|----------|-------------|
| `username` | yes | Must equal the configured username |
| `password` | yes | Verified against the argon2id hash in `dumpstore.conf` |

Answers with a `302` redirect, except when an API client is rate limited:

| Outcome | Response | Cookie |
|---------|----------|--------|
| Success | `302` → `/` | `dumpstore_session=<64 hex chars>`; `Path=/`, `HttpOnly`, `SameSite=Strict`, `Max-Age=<session_ttl>`, `Secure` when served over HTTPS |
| Wrong credentials, or no password configured | `302` → `/login?error=Invalid+username+or+password.` | — |
| Rate limited, browser | `302` → `/login?error=Too+many+attempts.+Try+again+later.` | — |
| Rate limited, `Accept: application/json` | `429` with `Retry-After: <seconds>` and `{"error": "too many failed login attempts; try again later"}` | — |

Rate limit: 10 failed attempts per client per 60 s window (counted from the first failure); IPv6 clients are counted per /64. A successful login resets the client's count; while blocked, even the correct password is refused. The client is the source IP, or behind a proxy listed in `trusted_proxies` the rightmost `X-Forwarded-For` entry that isn't itself a trusted proxy (#280). The session cookie is `Secure` over HTTPS, including when a trusted proxy reports `X-Forwarded-Proto: https`.

### POST /auth/logout

Deletes the session server-side, expires the cookie (`Max-Age=-1`), and redirects (`302`) to `/login`. Works without a session too.

### GET /api/v1/auth/whoami

```json
{ "user": "admin" }
```

`user` is the `X-Remote-User` header when the request comes from a `trusted_proxies` CIDR, otherwise the configured username for a valid session cookie. The header is ignored from any other address. `401 {"error":"unauthorized"}` without either. The auth middleware uses the same rule.

### GET /api/v1/auth/config

```json
{ "username": "admin", "session_ttl": "24h0m0s" }
```

`session_ttl` uses Go duration formatting. The password hash, trusted proxies and TLS fields are not returned.

### PUT /api/v1/auth/password

```json
{ "current_password": "old-secret", "new_password": "new-secret" }
```

| Field | Required | Description |
|-------|----------|-------------|
| `current_password` | yes | Must match the stored hash |
| `new_password` | yes | Non-empty; no other strength rules |

The new password is hashed (argon2id) in Go and written to `password_hash` in `dumpstore.conf`: Go rewrites the whole file under the config lock, so memory and disk change together (#227). The new hash is used for the next login straight away. Then **all sessions are invalidated**, including the caller's, so a cookie issued under the old password (a stolen one included) can't outlive it (#271). Returns Ansible task steps.

`400` invalid body or empty `new_password` · `401 "current password is incorrect"` (also when no password is configured) · `500` hashing or playbook failure.

### PUT /api/v1/auth/username

```json
{ "username": "storage-admin", "current_password": "secret" }
```

| Field | Required | Description |
|-------|----------|-------------|
| `username` | yes | `^[a-zA-Z][a-zA-Z0-9._-]{0,62}$` — starts with a letter, max 63 chars |
| `current_password` | yes | Must match the stored hash, so a session alone can't rename the admin and lock everyone out (#271) |

Writes `username` to `dumpstore.conf` (the whole file, from Go, #227), then **invalidates all sessions**, including the caller's, so everyone has to log in again. Returns Ansible task steps.

`400` invalid body or username · `401 "current password is incorrect"` (missing or wrong; checked first) · `500` playbook failure.

---

## System

### GET /api/v1/system/info

Host and process information. The installed-software probes and platform warnings run about 13 external binaries, so they are cached for 5 minutes. Everything else is read on each request.

```json
{
  "app_version": "v0.9.0",
  "otel": { "enabled": false },
  "hostname": "nas",
  "os": "linux",
  "arch": "amd64",
  "kernel": "6.8.0-45-generic",
  "cpu_count": 8,
  "uptime_secs": 864213.4,
  "load1": 0.52,
  "load5": 0.58,
  "load15": 0.59,
  "pid": 1234,
  "proc_uptime_secs": 3600.2,
  "heap_alloc_mb": 6.1,
  "sys_mb": 22.4,
  "goroutines": 41,
  "num_gc": 87,
  "software": [
    { "name": "ZFS", "version": "zfs-2.2.3-1", "required": true },
    { "name": "smartctl", "version": "smartctl 7.4 2023-08-01 r5530 …", "required": false, "feature": "SMART drive health" },
    { "name": "lego (ACME)", "version": "", "required": false, "feature": "TLS via ACME (Let's Encrypt)" }
  ]
}
```

| Field | Notes |
|-------|-------|
| `otel` | `{"enabled": false}`, or, when an `OTEL_EXPORTER_OTLP_*` endpoint is set, `enabled`, `endpoint`, `protocol` (default `http/protobuf`), `service_name` |
| `software[].version` | First output line of the tool's version command, `"installed"` for tools probed only by presence, `""` when missing |
| `warnings` | FreeBSD only, omitted when empty: ZFS kernel module not loaded, `zfs_enable` not `YES` in rc.conf, zfs-auto-snapshot installed without a cron entry |

### GET /api/v1/system/version

```json
{ "version": "zfs-2.2.3-1" }
```

First line of `zpool version`. If the command fails, the response is still `200` with `"version": ""`.

### GET /api/v1/system/network

All network interfaces (Go `net.Interfaces()`).

```json
[
  {
    "name": "eno1",
    "state": "up",
    "mac": "3c:ec:ef:12:34:56",
    "mtu": 1500,
    "addrs": ["192.168.1.10/24", "fe80::3eec:efff:fe12:3456/64"],
    "speed_mbps": 1000,
    "rx_bytes": 123456789,
    "tx_bytes": 98765432,
    "virtual": false
  }
]
```

| Field | Notes |
|-------|-------|
| `state` | `up` or `down` (interface flag, not link carrier) |
| `speed_mbps` | `-1` if unknown. Linux: `/sys/class/net/<if>/speed`; FreeBSD: parsed from `ifconfig -a` `media:` line |
| `rx_bytes`, `tx_bytes` | Linux only (`/sys/class/net/<if>/statistics`); always `0` on FreeBSD |
| `virtual` | Loopback, or name starts with `docker`, `virbr`, `veth`, `br-`, `tun`, `tap` |

`500` if the interfaces cannot be listed.

### GET /api/v1/system/schema

Dataset property definitions filtered for the running OS, plus host metadata the UI needs to build its forms.

```json
{
  "os": "linux",
  "dataset_properties": [
    {
      "name": "compression",
      "label": "Compression",
      "input_type": "select",
      "editable": true,
      "create": true,
      "applies_to": ["filesystem", "volume"],
      "options": [
        { "value": "", "label": "— inherit —" },
        { "value": "lz4", "label": "lz4", "default": true },
        { "value": "zstd", "label": "zstd" }
      ]
    }
  ],
  "user_shells": ["/bin/sh", "/bin/bash", "/usr/sbin/nologin"],
  "capabilities": { "rewrite": true, "draid": true }
}
```

| Field | Notes |
|-------|-------|
| `dataset_properties[].input_type` | `select` or `text` |
| `dataset_properties[].editable` / `create` | Shown in the edit / create dialog |
| `user_shells` | Non-comment lines of `/etc/shells` (fallback `["/bin/sh"]` if unreadable), then the no-login shells installed on the host (`/usr/sbin/nologin`, `/sbin/nologin`, `/usr/bin/false`, `/bin/false`), each once: one that is a symlink to a listed shell is left out. These are the shells user create/modify accept (#315) |
| `capabilities.rewrite` | `zfs rewrite` subcommand present (gates `POST /api/v1/datasets/{name}/rewrite`) |
| `capabilities.draid` | `draid` listed in `zpool upgrade -v` |

Capabilities are probed once per process; reinstalling ZFS requires a restart to update them. The same property schema is the allow-list the dataset create and modify handlers check select values against (`400` for any other value, #228).

### GET /api/v1/openapi.json

The OpenAPI 3.1 document for every route, generated on first request from the server's route registry (`internal/apispec`); identical to the committed `api/openapi.json` of the same version. Requires authentication like the rest of `/api`. Each operation carries `operationId`, a tag, and its SDK group and method as `x-forge-group-name` / `x-forge-method-name` (Forge) and `x-fern-sdk-group-name` / `x-fern-sdk-method-name` (Fern). Operations that are not meant for SDKs (SSE, `/metrics`, the HTML login page, this document) are marked `x-forge-skip` and `x-fern-ignore`.

### GET /metrics

Prometheus text exposition (`text/plain; version=0.0.4`). Unauthenticated by default (`unprotected_paths: ["/metrics"]`).

| Metric | Type | Labels |
|--------|------|--------|
| `process_start_time_seconds` | gauge | — |
| `go_goroutines`, `go_memstats_*`, `go_gc_cycles_total`, `go_gc_pause_ns_total` | gauge / counter | — |
| `dumpstore_build_info` | gauge (`1`) | `version`, `goversion` |
| `http_requests_total` | counter | `method`, `path` (route pattern, e.g. `/api/v1/datasets/{name}`; `(unauthenticated)` / `(unmatched)` for requests that reached no route), `status` |
| `http_request_duration_seconds` | histogram | `method`, `path` |
| `ansible_runs_total` | counter | `playbook`, `status` |
| `ansible_run_duration_seconds` | histogram | `playbook` |
| `dumpstore_op_runs_total` | counter | `op`, `status` (in-process single-command writes) |
| `dumpstore_op_duration_seconds` | histogram | `op` |

No pool, dataset or SMART metrics are exported. Only `/api/*` and `/metrics` requests are counted in the HTTP metrics; static files are not.

### GET /api/v1/system/smart

S.M.A.R.T. summary for every device found by `smartctl --scan`, read with `smartctl -j -a <dev>`, letting smartctl autodetect the type. Only disks behind a RAID controller (`--scan` types like `megaraid,N`, `cciss,N`) get `-d <type>`: they share one device name and are reachable only that way. Other `--scan` types are guesses from the device name (every Linux SATA disk is `scsi`) and are not passed on. Each `smartctl` run is killed after 30 s.

```json
{
  "available": true,
  "drives": [
    {
      "device": "/dev/sda",
      "model": "WDC WD40EFRX-68N32N0",
      "serial": "WD-WCC7K1234567",
      "protocol": "ATA",
      "capacity_bytes": 4000787030016,
      "temp_c": 34,
      "power_on_hours": 21873,
      "passed": true,
      "reallocated_sectors": 0,
      "pending_sectors": 0,
      "uncorrectable_errors": 0,
      "grown_defects": 0,
      "media_errors": 0
    }
  ]
}
```

| Field | Notes |
|-------|-------|
| `available` | `false` when `smartctl` is not in `PATH` (`drives` is then `null`) |
| `device` | Device path; disks behind a controller that share one path get the type appended (`/dev/bus/0 [megaraid,1]`) |
| `protocol` | `ATA`, `SCSI`, or `NVMe` |
| `passed` | Overall SMART verdict; `null` when smartctl reports none (common for USB bridges and VMs) — unknown, not failed |
| `temp_c`, `capacity_bytes` | `0` if unknown |
| `reallocated_sectors` / `pending_sectors` / `uncorrectable_errors` | ATA attributes 5 / 197 / 198 (raw value) |
| `grown_defects` | SCSI only |
| `media_errors` | NVMe only |

Always `200`. Drives that return no output or invalid JSON are left out. Each call queries every drive one after another, with no timeout.

### GET /api/v1/pools/iostat

One fresh sample per pool from `zpool iostat -H -p -y 1 1`, so the request blocks for about 1 s.

```json
[
  { "pool": "tank", "read_ops": 12, "write_ops": 443, "read_bw": 1572864, "write_bw": 28311552 }
]
```

`read_bw` / `write_bw` are bytes per second; ops are per second. `500` if `zpool iostat` fails (30 s timeout). Also pushed on the `iostat` SSE topic.

---

## Pools (read)

### GET /api/v1/pools

From `zpool list -H -p -o name,size,alloc,free,health,frag,cap,dedup`.

```json
[
  {
    "name": "tank",
    "size": 3985729650688,
    "alloc": 1288490188800,
    "free": 2697239461888,
    "health": "ONLINE",
    "frag": "4",
    "cap": "32",
    "dedup": "1.00",
    "used_percent": 32.33
  }
]
```

`size` / `alloc` / `free` are bytes. `frag`, `cap`, `dedup` are the raw `zpool list -p` strings (`frag` is `-` when not applicable). `used_percent` is `alloc / size × 100`, computed server-side. Empty array if there are no pools; `500` if `zpool list` fails. Also pushed on the `pool.query` SSE topic.

### GET /api/v1/pools/status

Parsed `zpool status` for every pool.

```json
[
  {
    "name": "tank",
    "state": "ONLINE",
    "status": "Some supported and requested features are not enabled on the pool.",
    "scan": "scrub repaired 0B in 01:12:44 with 0 errors on Sun Nov  8 01:36:45 2026",
    "errors": "No known data errors",
    "vdevs": [
      { "name": "tank",     "state": "ONLINE", "read": 0, "write": 0, "cksum": 0, "depth": 0 },
      { "name": "mirror-0", "state": "ONLINE", "read": 0, "write": 0, "cksum": 0, "depth": 1 },
      { "name": "sda",      "state": "ONLINE", "read": 0, "write": 0, "cksum": 0, "depth": 2 },
      { "name": "sdb",      "state": "ONLINE", "read": 0, "write": 0, "cksum": 0, "depth": 2 }
    ]
  }
]
```

| Field | Notes |
|-------|-------|
| `status` | First line of the advisory message only; omitted when absent |
| `scan` | Scan/scrub/resilver text; continuation lines joined with `\n`. The UI derives the scrub state (in progress / paused / idle) from it |
| `vdevs` | Flat list in `zpool status` order; `depth` (indent ÷ 2) encodes the tree. Section headers such as `logs`, `cache`, `spares` appear as entries with empty `state` |

`500` if `zpool status` fails. Also pushed on the `poolstatus` SSE topic.

---

## Datasets

### GET /api/v1/datasets

Lists every filesystem and volume. Runs `zfs list -H -p -o name,used,avail,refer,mountpoint,type,compressratio,compression,quota,reservation,sharenfs,sharesmb,acltype`. Sizes are in bytes.

```json
[
  {
    "name": "tank/data",
    "used": 10737418240,
    "avail": 53687091200,
    "refer": 10737418240,
    "mountpoint": "/tank/data",
    "type": "filesystem",
    "compress_ratio": "1.42x",
    "compression": "lz4",
    "quota": 0,
    "reservation": 0,
    "pool": "tank",
    "depth": 1,
    "sharenfs": "off",
    "sharesmb": "off",
    "acltype": "posix"
  }
]
```

- `pool` and `depth` are derived from the name: the first path component, and the number of `/` characters.
- `quota: 0` and `reservation: 0` mean none.
- Volumes report `mountpoint: "-"`.
- `acltype` is normalised to `posix`, `nfsv4` or `off`.

The same payload is pushed on the `dataset.query` SSE topic.

### POST /api/v1/datasets

Create a filesystem or volume.

```json
{
  "name": "tank/data",
  "type": "filesystem",
  "compression": "lz4",
  "quota": "50G",
  "mountpoint": "/mnt/data",
  "recordsize": "128K",
  "atime": "off",
  "exec": "on",
  "sync": "standard",
  "dedup": "off",
  "copies": "1",
  "xattr": "sa"
}
```

For volumes, use `"type": "volume"` and add `"volsize": "10G"`. Optional: `"volblocksize"`, `"sparse": true`.

Select properties (`compression`, `recordsize`, `volblocksize`, `atime`, `exec`, `sync`, `dedup`, `copies`, `xattr`) must be one of the options in `dataset_properties` from `GET /api/v1/system/schema`; `mountpoint` must be a clean absolute path. Anything else gets `400` before ZFS is called (#228).

### PATCH /api/v1/datasets/{name}

Update dataset properties. Any subset of editable properties may be sent. An empty string value resets the property to inherited; a non-empty value sets it explicitly. Unknown properties are ignored.

```json
{
  "compression": "zstd",
  "quota": "",
  "readonly": "on"
}
```

A `mountpoint` change is subject to the [reference guard](#reference-guard-409).

Editable properties: `compression`, `quota`, `mountpoint`, `recordsize`, `atime`, `exec`, `sync`, `dedup`, `copies`, `xattr`, `readonly`, `acltype`, `sharenfs`, `sharesmb`, `special_small_blocks`.

Values are checked before ZFS is called (`400` otherwise, #228): select properties against their options in `GET /api/v1/system/schema`, `acltype` as `off`, `posix` or `nfsv4`, `mountpoint` as `none`, `legacy` or a clean absolute path, sizes as sizes.

`special_small_blocks` takes `0` or a size (`4K`, `65536`; `400` otherwise). Which sizes are accepted beyond that depends on the OpenZFS version (2.2 wants 0 or a power of 2 from 512 to 16M), so `zfs set` validates it.

### GET /api/v1/datasets/{name}/properties

Returns the editable properties of one dataset, each with its value and source. Runs `zfs get -H` for `compression, quota, mountpoint, recordsize, atime, exec, sync, dedup, copies, xattr, readonly, acltype, sharenfs, sharesmb, special_small_blocks`.

```json
{
  "compression": { "value": "lz4",        "source": "inherited from tank" },
  "quota":       { "value": "50G",        "source": "local" },
  "mountpoint":  { "value": "/tank/data", "source": "default" },
  "recordsize":  { "value": "128K",       "source": "default" },
  "readonly":    { "value": "off",        "source": "default" }
}
```

- Values are human-readable (no `-p`).
- On volumes, filesystem-only properties come back as `"-"` / `"-"`.
- Returns `400` if the name is invalid.
- Returns `500` if `zfs get` fails, which includes a dataset that does not exist.

### POST /api/v1/datasets/{name}/rename

Renames a dataset or volume within its current parent. The current name is the (percent-encoded) path parameter, e.g. `POST /api/v1/datasets/tank%2Fdata/rename`.

```json
{ "new_name": "tank/archive" }
```

Validation (`400`):
- both names are required and must be valid ZFS names
- neither name may be a pool root (both must contain `/`)
- both names must have the same parent. Moving to another parent is refused.

Other status codes:
- `404` if `name` does not exist.
- `409` from the [reference guard](#reference-guard-409). The check covers the dataset and all of its descendants.

Runs `zfs rename <name> <new_name>` in-process (single-command write, no playbook, #228) and publishes `dataset.query` and `snapshot.query`.

```json
{ "name": "tank/data", "new_name": "tank/archive", "tasks": [ { "name": "Rename dataset tank/data to tank/archive", "status": "changed" } ] }
```

### POST /api/v1/datasets/{name}/rewrite

Rewrite the existing blocks of a mounted filesystem via `zfs rewrite` so that updated properties (compression, checksum, dedup, copies) apply to already-stored data. Runs as a **background job** — returns `202 Accepted` with a `job_id`; progress and output appear in the Jobs tab (`GET /api/v1/jobs`).

```json
{
  "recursive": true,
  "skip_snapshot_shared": true,
  "skip_clone_shared": false
}
```

- `recursive` → `-r` (recurse into directories; crosses into child dataset mountpoints)
- `skip_snapshot_shared` → `-S` (don't duplicate blocks shared with snapshots)
- `skip_clone_shared` → `-C` (don't duplicate blocks shared via block cloning)

Caveats: `recordsize` changes are **not** applied by rewrite; rewriting blocks shared with snapshots/clones duplicates them (pool usage can increase) unless skipped; rewritten blocks appear as modified in incremental send streams. Volumes are rejected with `400` — rewrite operates through the mounted filesystem. Requires OpenZFS with `zfs rewrite` support (2.3+). `409` when the installed OpenZFS has no `zfs rewrite` (before 2.3, e.g. Ubuntu 24.04's 2.2) — no job is started.

### GET /api/v1/datasets/{name}/userspace

Per-user or per-group space consumption and quotas for a dataset, via `zfs userspace -Hp` / `zfs groupspace -Hp`. Query parameter `kind` is `user` (default) or `group`.

```json
{
  "dataset": "tank/data",
  "kind": "user",
  "rows": [
    { "name": "alice", "used": 1073741824, "quota": 10737418240 },
    { "name": "root", "used": 53248, "quota": 0 }
  ]
}
```

`quota: 0` means no quota is set.

### PUT /api/v1/datasets/{name}/quotas

Set or remove a per-user/per-group quota (`userquota@<principal>` / `groupquota@<principal>`).

```json
{ "kind": "user", "principal": "alice", "quota": "10G" }
```

`"quota": "none"` removes the limit. Runs in-process (`zfs set userquota@…` / `groupquota@…`) and returns its step in `tasks`.

### DELETE /api/v1/datasets/{name}

Destroy a dataset or volume. Append `?recursive=true` to also destroy all child datasets and snapshots. Runs `zfs destroy -f [-r] <name>` in-process (single-command write, no playbook, #228); `-f` force-unmounts a busy filesystem.

Pool roots (e.g. `tank`) cannot be deleted via this endpoint — use `zpool destroy`.

#### Reference guard (409)

Destroy, rename (`POST /api/v1/datasets/{name}/rename`), and a `mountpoint` change (`PATCH /api/v1/datasets/{name}`) are refused with `409 Conflict` while dumpstore-managed configuration still refers to an affected dataset — for a recursive destroy or a rename, that includes every descendant. Nothing is changed. Checked references:

| `kind` | Blocks when |
|--------|-------------|
| `smb_usershare` | a usershare's path lies on the dataset (longest mountpoint match) |
| `smb_homes` | the `[homes]` base path (up to the first `%` substitution) lies on it |
| `smb_timemachine` | a Time Machine share's path lies on it |
| `iscsi_target` | an iSCSI target exports the zvol |
| `replication_source` | a replication task uses it as its exact source |
| `replication_target` | a replication task with a local target receives into it |

Path-based references only block when the path actually disappears or moves: a child with its own `mountpoint` is unaffected by a rename of its parent.

```json
{
  "error": "cannot destroy tank/data: still in use by dumpstore-managed configuration:\n  - SMB share \"data\" (/tank/data)\nRemove these references first, then retry.",
  "conflicts": [
    { "kind": "smb_usershare", "dataset": "tank/data", "name": "data", "path": "/tank/data",
      "describe": "SMB share \"data\" (/tank/data)" }
  ]
}
```

Replication conflicts also carry the task `id`. If the references cannot be read (e.g. `smb.conf` unreadable), the request fails closed with `500` and an error starting `reference check failed:`.

---

## Snapshots

### GET /api/v1/snapshots

Lists all snapshots. Runs `zfs list -H -p -t snapshot -o name,used,refer,creation,clones`.

```json
[
  {
    "name": "tank/data@2026-05-06",
    "dataset": "tank/data",
    "snap_label": "2026-05-06",
    "used": 1048576,
    "refer": 10737418240,
    "creation": 1778073693,
    "clones": ""
  }
]
```

- `creation` is a Unix timestamp in seconds.
- `clones` is the raw comma-separated `clones` property. It is `""` when the snapshot has no clones (`zfs list -p` prints an empty field).

The same payload is pushed on the `snapshot.query` SSE topic.

### POST /api/v1/snapshots

```json
{
  "dataset": "tank/data",
  "snapname": "2024-01-15_backup",
  "recursive": false
}
```

### POST /api/v1/snapshots/{snap}/clone

Clones a snapshot into a new writable dataset. Runs in-process as `zfs clone <snapshot> <target>`. The snapshot is the (percent-encoded) path parameter, e.g. `POST /api/v1/snapshots/tank%2Fdata%402026-05-06/clone`.

```json
{ "target": "tank/data-restore" }
```

Validation (`400`):
- snapshot and target are required
- `snapshot` must be `dataset@label` with a valid dataset name and label
- `target` must be a valid ZFS name that contains `/`

`404` when the snapshot doesn't exist (#280). If `target` already exists or is in a different pool, `zfs clone` fails and the request returns `500` with `tasks`.

On success, returns `201` and publishes `dataset.query` and `snapshot.query`.

```json
{ "snapshot": "tank/data@2026-05-06", "target": "tank/data-restore", "tasks": [ { "name": "Clone tank/data@2026-05-06 to tank/data-restore", "status": "changed" } ] }
```

### POST /api/v1/snapshots/{snap}/send

Dispatch `zfs send | zfs recv` as a background job. The snapshot is the (percent-encoded) path parameter. Returns `202 Accepted` immediately with the job metadata; live status is published on the `jobs.update` SSE topic and visible in the Jobs tab. Local target:

```json
{
  "target": "backup/data",
  "incremental_from": "tank/data@2026-05-05",
  "raw": false
}
```

Add `"remote": "user@host"` to receive over SSH (`ssh -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3`, so a dead link fails the job within about a minute instead of hanging it); the dumpstore service account must have SSH keys pre-configured for `host`. `incremental_from` and `raw` are optional. Response shape:

```json
{
  "job_id": "8f3c…",
  "type": "snapshot.send",
  "started_at": "2026-05-06T15:21:33Z",
  "snapshot": "tank/data@2026-05-06",
  "target": "user@host:backup/data"
}
```

Use `GET /api/v1/jobs/{id}` to poll status, or subscribe to the `jobs.update` SSE topic.

### GET /api/v1/snapshots/{snap}/diff

Show files changed between two snapshots, or between a snapshot and the live dataset, via `zfs diff -H`.

The older snapshot is the (percent-encoded) path parameter, e.g. `GET /api/v1/snapshots/tank%2Fdata%40before/diff?to=tank%2Fdata%40after`.

Query parameters:
- `to` (optional) — a later snapshot of the **same dataset**; omit to diff against the current filesystem state

```json
{
  "from": "tank/data@before",
  "to": "tank/data@after",
  "truncated": false,
  "entries": [
    { "change": "+", "path": "/tank/data/new.txt" },
    { "change": "-", "path": "/tank/data/gone.txt" },
    { "change": "M", "path": "/tank/data/report.pdf" },
    { "change": "R", "path": "/tank/data/old.txt", "new_path": "/tank/data/renamed.txt" }
  ]
}
```

Entries are capped at 10 000 (`truncated: true` when more changed). The dataset must be mounted for `zfs diff` to work.

### DELETE /api/v1/snapshots/{snap}

Destroys one snapshot. Runs in-process as `zfs destroy [-r] <dataset>@<snapname>`.

- `?recursive=true` passes `-r`. This also destroys the snapshot with the **same name in every descendant dataset**. It does not destroy clones: dependent clones make the destroy fail.
- Returns `400` if the path is not a valid `dataset@label`.
- Returns `404` if the snapshot does not exist.
- Releases dumpstore's `dumpstore-repl` hold first (#197), like batch delete, so a replication snapshot can be deleted. Holds placed by anything else still make the destroy fail with "dataset is busy".

```json
{ "snapshot": "tank/data@2026-05-06", "tasks": [ { "name": "Destroy snapshot tank/data@2026-05-06", "status": "changed" } ] }
```

### POST /api/v1/snapshots/batch-delete

Destroys up to 100 snapshots in one request.

```json
{ "snapshots": ["tank/data@2026-05-05", "tank/home@2026-05-05"] }
```

- Every entry must be a valid `dataset@label`. If any entry is invalid, the request returns `400` and nothing is destroyed.
- An empty list returns `400`, and so does a list of more than 100.
- Any `dumpstore-repl` holds on the listed snapshots are released first, so replication snapshots can be deleted.
- Each snapshot gets its own step, `zfs destroy <snap>`, run in-process.
- One failure does not stop the remaining steps. If any step failed, the response is `500` with an aggregate error (`"N of M step(s) failed: …"`) and every step in `tasks`.

```json
{ "snapshots": ["tank/data@2026-05-05", "tank/home@2026-05-05"], "tasks": [ { "name": "Destroy snapshot tank/data@2026-05-05", "status": "changed" }, { "name": "Destroy snapshot tank/home@2026-05-05", "status": "changed" } ] }
```

---

## Operations

Every write request (`POST`, `PUT`, `PATCH`, `DELETE` under `/api/`) is tracked as an **operation** (#184). This is what lets several tabs or clients run writes at the same time without seeing each other's progress, and lets a client recover the outcome of a write whose connection dropped.

**Request header `X-Operation-ID`** (optional) — the client's ID for this write: 8–64 characters of `[A-Za-z0-9-]`, unique per request. Choosing it client-side lets the client filter live progress before the response arrives. Without the header the server generates one. The ID is always returned in the `X-Operation-ID` response header.

| Case | Response |
|------|----------|
| Invalid ID | `400` |
| ID already used (running or retained) | `409 {"error":"operation ID already in use","duplicate_operation":true}` — the request is **not** executed. Browsers may retransmit a write after a connection reset; treat this as "the original request arrived" and fetch its result. |

Live steps of the operation are published on the `ansible.progress` SSE topic as `{"op":"<id>","seq":N,"name":…,"status":…,"msg":…}` with `seq` counting 1, 2, 3, … per operation. A gap in `seq` means events were missed (SSE reconnect, slow subscriber); fetch them with `?after=`.

Step `status` is one of `ok`, `changed`, `failed`, `ignored`, `skipped` (`unreachable` can't occur, all playbooks run locally). `ignored` is a task that failed under `ignore_errors: true`; it doesn't fail the operation (#273). A playbook run fails only when `ansible-playbook` exits non-zero, and its first `failed` step then supplies the error message. `msg` is capped at 64 KiB per step. A playbook that runs past its timeout (5 min) is stopped as a whole: its process group gets SIGTERM, SIGKILL after 10 s, so no module keeps running unowned (#277).

### GET /api/v1/operations/{id}

```json
{
  "id": "3f9c0a…",
  "state": "succeeded",
  "started": "2026-11-09T19:02:11Z",
  "finished": "2026-11-09T19:02:12Z",
  "http_status": 201,
  "steps": [{"op":"3f9c0a…","seq":1,"name":"Create snapshot tank@bkp","status":"changed"}],
  "result": {"snapshot":"tank@bkp","tasks":[…]}
}
```

| Field | Notes |
|-------|-------|
| `state` | `running`, `succeeded` (final status < 400), or `failed` |
| `steps` | Steps with `seq` greater than the `after` query parameter (default `0` = all) |
| `http_status`, `result` | The final HTTP status and JSON response body, exactly as the original request returned them; absent while running. `result` is omitted (`result_truncated: true`) when the body exceeded 256 KiB. |

Returns `404 operation not found or expired` for unknown IDs. Records are held in memory only (lost on restart): running operations always, finished ones for up to 1 hour and at most 200.

---

## Jobs

Long-running data-plane operations (job types `snapshot.send`, `replication.run`, `dataset.rewrite`) run as direct child processes outside Ansible, since they may run for hours. Each job has a status (`running`, `success`, `failed`, `cancelled`, `interrupted`), the captured argv, bounded stdout/stderr tails (last 64 KiB each), and timestamps. Records are persisted to disk so status survives a restart. At shutdown the manager marks every `running` job `interrupted`, signals its process group (SIGTERM, SIGKILL after a 5 s grace), and refuses new dispatches — no child process outlives the service. Shutdown then waits briefly (up to 3 s) for the final records to be written. Each record write uses its own temp file and an atomic rename, so concurrent updates can't corrupt it (#274). A job found `running` on disk after a crash is rewritten to `interrupted` on next boot.

### GET /api/v1/jobs

Returns the list of known jobs, newest first.

### GET /api/v1/jobs/{id}

Returns a single job's full record (including stdout/stderr tail).

### POST /api/v1/jobs/{id}/cancel

Sends SIGTERM to the job's process group, escalating to SIGKILL after a 10 s grace. The group is signalled by its recorded ID, so a pipeline can still be cancelled after its first process (`zfs send`) has exited (#268). Returns `204 No Content` on success, `400` if the job is already terminal, or if its processes have all exited and only the final result is still being recorded (`job "<id>" already exiting`; the job then keeps the status it actually ended with). The cancellation is recorded only after the signal was delivered, and skipped when the job completed in the meantime — a job that finished on its own keeps its real status (#222). The SIGKILL escalation is cancelled when the job exits, so it never fires at a reused process-group ID.

### DELETE /api/v1/jobs/{id}

Removes a terminal job from the manager and deletes its on-disk record. Returns `204 No Content` on success, `400` if the job is still running (cancel it first).

---

## Scheduled replication

Cron-scheduled replication tasks. Each fire creates a `dumpstore-repl-<task id>-YYYY-MM-DD_HH-MM-SS` snapshot (UTC) on the source, holds it for the duration of the transfer, picks the most recent common `dumpstore-repl-*` snapshot for an incremental send, dispatches the pipeline through the jobs runner, and releases the hold. After a successful run, replication snapshots beyond `retention_count` are pruned on the destination and on the source. Source pruning only removes the task's own snapshots (label starting with `dumpstore-repl-<task id>-`), never the one just sent, so other tasks replicating the same source, or a recursive parent task, are never affected. Snapshots from before task IDs were added to the label (`dumpstore-repl-<UTC>`) are not pruned automatically; remove them from the Snapshots tab, which releases their holds (#221).

A run that doesn't complete its transfer (the target listing fails, the job can't be dispatched, or the transfer fails or is cancelled) releases the hold and destroys its own source snapshot (#275): a failed `zfs recv` leaves nothing on the target, so the snapshot is no incremental base, and keeping it would leave one more snapshot per failed run. Remote commands use the same SSH options as `POST /api/v1/snapshots/{snap}/send` (`ConnectTimeout`, `ServerAlive*`), and each `zfs`/`ssh` command the runner issues outside the transfer job (listing, snapshot, hold, release, destroy) is killed after 2 minutes, so a hung command fails the run instead of keeping the task "running" until a restart (#276). The same 2-minute bound applies to auto-snapshot's `zfs` commands. A `zfs` process stuck in the kernel on a hung pool can't be killed by any timeout.

Run safety (#222): at most one run per task is in flight at a time — a scheduled fire while the previous transfer is still running is skipped, and "Run now" answers `409`. `retention_count` is at least 1, so the newest snapshot (the next run's incremental base) is never pruned. Recursive tasks prune with `zfs destroy -r`, which also takes the child snapshots `zfs snapshot -r` created on the destination. A local target may not be the source dataset or one of its descendants.

### GET /api/v1/replication/tasks

Returns all replication tasks. `last_runs` carries only each task's latest run (omitted when it has never run), which the Replication tab shows as *Last run*; use `/history` for the full run records (#321).

### POST /api/v1/replication/tasks

Create a task. `enabled` and `retention_count` default to `true` and `7` respectively; `retention_count` must be ≥ 1. For local tasks (no `remote`), `target` must not be the source dataset or a descendant of it — `400` otherwise.

```json
{
  "name": "nightly-backup",
  "source": "tank/data",
  "target": "backup/data",
  "remote": "user@host",
  "schedule": "0 3 * * *",
  "retention_count": 7,
  "raw": false,
  "recursive": false,
  "enabled": true
}
```

`schedule` is a standard 5-field cron expression (minute, hour, day-of-month, month, day-of-week) with 1-minute resolution and no catch-up on missed firings. Each field takes `*`, `N`, `N-M`, `*/S`, `N-M/S` and comma lists; names (`MON`) and `@hourly`-style aliases are not supported. Day-of-week is `0`–`7`, where both `0` and `7` mean Sunday (`1-7` is Monday through Sunday). As in Vixie cron, when day-of-month and day-of-week are both restricted either one suffices (`0 0 1 * 1` fires on the 1st *and* on every Monday); when either starts with `*`, both must match (`0 0 */2 * 1` fires on Mondays that are odd days). `remote` is optional; when empty the task replicates between local pools.

### PATCH /api/v1/replication/tasks/{id}

Partial update; any subset of the above fields is accepted. Re-registers the task with the scheduler.

### DELETE /api/v1/replication/tasks/{id}

Unregister and remove the task. Replicated snapshots on the destination, and `dumpstore-repl-*` snapshots on the source, are **not** deleted.

### POST /api/v1/replication/tasks/{id}/run

Fire the task immediately, off-schedule. Returns `202 Accepted` with the job_id of the dispatched send/recv pipeline. The body of the running task continues asynchronously; subscribe to `jobs.update` for completion. Returns `409 Conflict` when a run of the same task is already in flight.

### GET /api/v1/replication/tasks/{id}/history

Returns the recent `RunRecord` list (capped at 20):

```json
[
  {
    "job_id": "8f3c…",
    "snapshot": "tank/data@dumpstore-repl-3f9c2a1b7d4e5f60-2026-05-24_03-00-00",
    "started_at": "2026-05-24T03:00:00Z",
    "finished_at": "2026-05-24T03:11:42Z",
    "status": "success"
  }
]
```

`status` is the transfer job's final status: `success`, `failed`, `cancelled`, or `interrupted` when dumpstore shut down during the transfer (nothing is pruned then; #281).

---

## Pool lifecycle

### POST /api/v1/pools

Create a new pool via `zpool create`. **Destroys all existing data on the selected devices** — the UI gates this behind confirm-by-typing.

```json
{
  "name": "tank",
  "vdev_type": "mirror",
  "devices": ["/dev/sdb", "/dev/sdc"],
  "ashift": "12",
  "compression": "zstd",
  "special": { "devices": ["/dev/nvme0n1", "/dev/nvme1n1"], "mirror": true },
  "dedup": { "devices": ["/dev/nvme2n1", "/dev/nvme3n1"], "mirror": true },
  "log": { "devices": ["/dev/nvme4n1"] },
  "cache": ["/dev/sdf"],
  "spare": ["/dev/sdg"]
}
```

`vdev_type`: `single` (stripe, no redundancy keyword), `mirror`, `raidz1`, `raidz2`, `raidz3`, `draid`, `draid2`, `draid3`. Minimum device counts are enforced (mirror ≥ 2, raidzN ≥ N+1, draidN ≥ N+1). `ashift` (9–16) and `compression` are optional.

`special`, `dedup`, `log` (`{devices, mirror}`, mirror needs ≥ 2 devices), `cache` and `spare` (device lists) are optional; empty groups are omitted. They follow the data devices in that order: `zpool create … tank mirror sdb sdc special mirror … dedup mirror … log … cache … spare …`. A device listed in two groups is a `400`. dumpstore never passes `-f`, so zpool refuses layouts whose redundancy doesn't match (e.g. a mirrored special on a single-disk pool: "mismatched replication level"), returned as `500` with `tasks`. Returns `409` if a pool with that name already exists. Returns task steps (runs in-process, no playbook).

### GET /api/v1/pools/importable

Scans with `zpool import` (no pool name) and returns pools available for import.

```json
[
  { "name": "tank", "id": "11536261005894085344", "state": "ONLINE" },
  { "name": "backup", "id": "9183745610293847561", "state": "DEGRADED", "status": "One or more devices are missing from the system." }
]
```

### POST /api/v1/pools/import

```json
{ "pool": "tank", "force": false }
```

`force: true` passes `-f` — needed for pools that were not cleanly exported or belonged to another system. Returns task steps (runs in-process, no playbook).

### POST /api/v1/pools/{pool}/export

Export the pool via `zpool export`. Fails when the pool is busy (open files, active shares, running jobs) — the error is surfaced in the op-log. Returns task steps (runs in-process, no playbook).

### POST /api/v1/pools/{pool}/vdevs

Add a data vdev via `zpool add`. **Irreversible on most pool layouts** — the UI gates this behind confirm-by-typing.

```json
{ "vdev_type": "mirror", "devices": ["/dev/sdd", "/dev/sde"] }
```

`vdev_type`: `single`, `mirror`, `raidz1`, `raidz2`, `raidz3` (minimum device counts enforced). Returns task steps (runs in-process, no playbook).

### POST /api/v1/pools/{pool}/cache · /log · /spare · /special · /dedup

Adds auxiliary devices: an L2ARC cache, a SLOG log, a hot spare, a special vdev (metadata and, per `special_small_blocks`, small file blocks), or a dedup-table vdev. Runs in-process as `zpool add <pool> cache|spare|log [mirror]|special [mirror]|dedup [mirror] <devices…>`. No playbook runs.

```json
{ "devices": ["/dev/nvme0n1", "/dev/nvme1n1"], "mirror": true }
```

For `/log`, `/special` and `/dedup`, an optional `"mirror": true` adds the `mirror` keyword and requires at least 2 devices (body type `ClassVdev`). Losing a special or dedup vdev loses the pool, so the UI mirrors them by default. zpool refuses a special/dedup vdev whose redundancy doesn't match the data vdevs (e.g. a single disk on a mirror pool), which returns `500` with `tasks`.

Validation (`400`):
- `pool` must be a valid pool name, with no `/`
- `devices` must contain at least one device
- each device must match `^/?[a-zA-Z0-9][a-zA-Z0-9/_.:-]*$`

If `zpool add` itself fails, the request returns `500` with `tasks`. On success, it publishes `pool.query`.

```json
{ "pool": "tank", "tasks": [ { "name": "Add log devices to tank", "status": "changed" } ] }
```

### DELETE /api/v1/pools/{pool}/devices/{device}

Remove a cache, log, or spare device, or a top-level special/dedup/data vdev (e.g. `mirror-1`, as shown in the vdev tree), via `zpool remove`. zpool itself rejects removals that aren't legal for the given vdev — e.g. a special vdev on a pool with raidz data vdevs. Returns task steps (runs in-process, no playbook).

---

## Devices & drive replacement

### GET /api/v1/devices

Returns the physical block devices on the host (Linux: `/sys/block`, skipping loop/ram/zvol/dm pseudo-devices; FreeBSD: `geom disk list`). `in_use_by` carries the pool name when the device currently backs a vdev (best-effort matching: by-id/by-path symlinks resolved, FreeBSD GEOM labels such as `gpt/…` and `diskid/…` resolved via `glabel status`, partition and MBR slice suffixes stripped — `ada10` is not a partition of `ada1`). FreeBSD optical drives (`cd0`) are not listed.

`system_use` (omitted when empty) says what the OS uses a device for outside ZFS, so the disk pickers don't offer it (#320): `mounted at /, /boot`, `swap`, or `held by <holder>`. On Linux, mounts are matched by device number from `/proc/self/mountinfo`, swap comes from `/proc/swaps`, and holders (LVM and dm-crypt mappings by their device-mapper name, md, bcache) from `/sys/block/*/holders`. On FreeBSD it comes from `geom -t`: a mounted filesystem (`mounted msdosfs on gpt/efiboot0`), `swap`, or any other GEOM class above the disk (`used by GEOM ELI`, `MIRROR`, …). A device can carry both `in_use_by` and `system_use` (a FreeBSD boot disk with `zroot`, EFI and swap partitions).

```json
[
  { "name": "sdb", "path": "/dev/sdb", "size_bytes": 4000787030016, "model": "WDC WD40EFRX", "in_use_by": "tank" },
  { "name": "sdc", "path": "/dev/sdc", "size_bytes": 4000787030016, "model": "WDC WD40EFRX", "in_use_by": "" }
]
```

### POST /api/v1/pools/{pool}/devices/{device}/replace

Replace a vdev with a new device via `zpool replace`. A resilver onto the new device starts automatically; progress is visible in the pool's `scan` field (`GET /api/v1/pools/status`, `poolstatus` SSE topic).

```json
{ "new_device": "/dev/sdc" }
```

The `{device}` path parameter is the device being replaced: a device name, a path (percent-encoded, e.g. `%2Fdev%2Fdisk%2Fby-id%2F…`), or the numeric guid `zpool status` prints for missing devices. Returns task steps (runs in-process, no playbook).

### POST /api/v1/pools/{pool}/devices/{device}/offline

Take the `{device}` offline for maintenance via `zpool offline`. No body. Returns task steps (runs in-process, no playbook).

### POST /api/v1/pools/{pool}/devices/{device}/online

Bring the offlined `{device}` back via `zpool online`. No body. Returns task steps (runs in-process, no playbook).

---

## Pool scrub

### POST /api/v1/pools/{pool}/scrub

Start a scrub on the named pool. Returns task steps (runs in-process, no playbook).

### DELETE /api/v1/pools/{pool}/scrub

Cancel a running scrub on the named pool. Returns task steps (runs in-process, no playbook).

### GET /api/v1/pools/scrub-schedules

dumpstore's own per-pool scrub schedules, and the operating system's scrub job read-only (#223).

```json
{
  "schedules": [
    { "pool": "tank", "schedule": "0 3 * * 0", "debian_periodic_scrub_before": "-",
      "last_run": "2026-12-20T03:00:00Z", "last_status": "started" }
  ],
  "os": {
    "mechanism": "zfsutils",
    "active": true,
    "description": "zfsutils-linux scrubs every healthy pool on the second Sunday of the month, except pools whose org.debian:periodic-scrub is \"disable\".",
    "pools": ["backup"]
  }
}
```

Schedules run on dumpstore's built-in scheduler (the one auto-snapshot and replication use): at each fire it runs `zpool scrub <pool>` unless a scrub is already in progress (`last_status` `skipped`); `failed` comes with `last_error`. They are stored in `scrub-schedules.json` in the state directory.

`os` is the OS job, which dumpstore never configures: `mechanism` is `zfsutils` (Debian/Ubuntu's monthly cron job, per-pool switch `org.debian:periodic-scrub`), `periodic` (FreeBSD's `periodic(8)`, settings resolved like `periodic` does: `/etc/defaults/periodic.conf` plus `periodic.conf` and `periodic.conf.local`) or `none`. `pools` lists the existing pools it scrubs.

### PUT /api/v1/pools/{pool}/scrub-schedule

Create or replace the pool's schedule.

```json
{ "schedule": "0 3 * * 0" }
```

`schedule` is a 5-field cron expression in the server's local time (same syntax as replication tasks). `400` for an invalid expression or pool name, `404` if the pool doesn't exist. On Debian/Ubuntu, if the zfsutils job would also scrub the pool, it sets `org.debian:periodic-scrub=disable` on the pool's root dataset so the pool isn't scrubbed twice, and remembers the previous value (`debian_periodic_scrub_before`). On FreeBSD the periodic job is left alone; turn it off in `/etc/periodic.conf` (`daily_scrub_zfs_enable="NO"`) if it overlaps.

### DELETE /api/v1/pools/{pool}/scrub-schedule

Remove the pool's schedule and restore `org.debian:periodic-scrub` to its previous value (`zfs inherit` if it was unset). `404` if the pool has no schedule.

**Upgrading from versions before #223:** they wrote `ZFS_SCRUB_POOLS` into `/etc/default/zfs` (which Debian/Ubuntu's job never read) and `daily_scrub_zfs_pools`/`daily_scrub_zfs_default_threshold` into `/etc/periodic.conf`. Those lines are left in place; remove them by hand if you no longer want them. Schedules from those versions aren't carried over: set them again in the UI.

---

## Auto-snapshot scheduling

Manages `com.sun:auto-snapshot*` ZFS user properties per dataset. Snapshots are created and pruned either by **dumpstore's built-in scheduler** (registered at startup when no OS daemon is active, or via `POST /api/v1/auto-snapshot/takeover`) or by the OS daemon — `zfs-auto-snapshot` (Linux), or `zfs-periodic` or `zfstools` (FreeBSD). Both use the same properties and the `zfs-auto-snap_<bucket>-YYYY-MM-DD-HHMM` naming, so either can prune the other's snapshots. `GET /api/v1/auto-snapshot/status` shows which one is active.

#### Default behaviour — important

**The two schedulers select datasets differently.** dumpstore's built-in scheduler is **opt-in**: a dataset is snapshotted in a bucket only when `com.sun:auto-snapshot` is `true` (set or inherited) *and* that bucket's property turns it on: a positive keep-count, or `true`, which (as in zfs-auto-snapshot) means the upstream default keep: frequent 4, hourly 24, daily 31, weekly 8, monthly 12 (#224). An unset bucket is off: dumpstore's dialog clears a bucket to turn it off, so it can't follow upstream, where an unset bucket inherits the master switch. Retention keeps the newest N snapshots of the bucket and destroys older ones, never all of them; a keep below 1 destroys nothing. After a takeover, datasets that were only snapshotted implicitly by the daemon are no longer snapshotted until you set the properties.

`zfs-auto-snapshot` (the OS daemon) uses an **opt-out** model: any dataset where `com.sun:auto-snapshot` is **not explicitly set** is snapshotted by default. Setting the property to `false` is how you exclude a dataset.

The recommended pattern for snapshotting only specific datasets:

```bash
# 1. Opt the entire pool out
zfs set com.sun:auto-snapshot=false tank

# 2. Opt specific datasets back in
zfs set com.sun:auto-snapshot=true tank/data
zfs set com.sun:auto-snapshot=true tank/home
```

#### Inspect current config via CLI

```bash
# All datasets, all 6 properties
zfs get com.sun:auto-snapshot,com.sun:auto-snapshot:frequent,com.sun:auto-snapshot:hourly,com.sun:auto-snapshot:daily,com.sun:auto-snapshot:weekly,com.sun:auto-snapshot:monthly -t filesystem,volume

# Recursively from a pool root
zfs get -r com.sun:auto-snapshot tank

# Only locally-set values (excludes inherited/default)
zfs get -r -s local com.sun:auto-snapshot tank
```

### GET /api/v1/auto-snapshot/schedules

Returns the `com.sun:auto-snapshot*` properties of every filesystem and volume, keyed by dataset name. Each property has the same `{value, source}` shape as `GET /api/v1/datasets/{name}/auto-snapshot`. Inherited values are already resolved by `zfs get`. An unset property returns `"-"` for both value and source.

```json
{
  "tank": {
    "com.sun:auto-snapshot":          { "value": "false", "source": "local" },
    "com.sun:auto-snapshot:frequent": { "value": "-",     "source": "-" },
    "com.sun:auto-snapshot:hourly":   { "value": "-",     "source": "-" },
    "com.sun:auto-snapshot:daily":    { "value": "-",     "source": "-" },
    "com.sun:auto-snapshot:weekly":   { "value": "-",     "source": "-" },
    "com.sun:auto-snapshot:monthly":  { "value": "-",     "source": "-" }
  },
  "tank/data": {
    "com.sun:auto-snapshot":          { "value": "true",  "source": "local" },
    "com.sun:auto-snapshot:daily":    { "value": "7",     "source": "local" },
    "…": "…"
  }
}
```

The same payload is pushed on the `autosnapshot.query` SSE topic after every `PUT /api/v1/datasets/{name}/auto-snapshot`.

### GET /api/v1/auto-snapshot/status

Reports which component runs auto-snapshots: the OS daemon or dumpstore's built-in scheduler.

```json
{
  "os_daemon": "zfs-auto-snapshot",
  "os_daemon_active": false,
  "dumpstore_managed": true,
  "last_runs": {
    "frequent": "2026-11-10T09:45:00Z",
    "hourly":   "2026-11-10T09:00:00Z"
  }
}
```

- `os_daemon` is `zfs-auto-snapshot` on Linux. On FreeBSD it is `zfstools` when a crontab runs zfstools (see `cron_files`), otherwise `zfs-periodic`. On any other OS it is `""`. On Linux and FreeBSD it is reported whether or not the daemon is installed.
- `os_daemon_active` on Linux is true if any `zfs-auto-snapshot-<bucket>.timer` is enabled, or if any of `/etc/cron.d/zfs-auto-snapshot` or `/etc/cron.{hourly,daily,weekly,monthly}/zfs-auto-snapshot` exists.
- `os_daemon_active` on FreeBSD is true if any of `{hourly,daily,weekly,monthly}_zfs_snapshot_enable` is `YES` after reading `/etc/periodic.conf`, `/etc/periodic.conf.local` and `/usr/local/etc/periodic.conf` in that order (a later file overrides an earlier one, as periodic(8) does). These are the switches of the `zfs-periodic` package's periodic scripts.
- On FreeBSD, `os_daemon_active` is also true when `zfstools` runs from cron: a line that isn't a comment and contains `zfs-auto-snapshot` in `/etc/crontab`, `/etc/cron.d/*`, `/usr/local/etc/cron.d/*` or `/var/cron/tabs/*`. zfstools has no periodic or rc.d hook; its pkg-message has the admin add crontab lines. `cron_files` lists those files (omitted when there are none).
- `dumpstore_managed` is true when the five bucket tasks are registered with the internal scheduler. At startup they are registered automatically if the OS daemon is not active.
- `last_runs` maps a bucket name (`frequent`, `hourly`, `daily`, `weekly`, `monthly`) to the time that bucket last fired. It is omitted when no bucket has fired.

### POST /api/v1/auto-snapshot/takeover

Disables the OS daemon, then registers dumpstore's bucket tasks. Runs `auto_snapshot_takeover.yml` with `timer_state_file=<state dir>/autosnap-disabled-timers` and `periodic_state_file=<state dir>/autosnap-disabled-periodic.json`. The playbook:

- **Linux, systemd timers:** stops and disables the enabled `zfs-auto-snapshot-*.timer` units and records their names in `timer_state_file`.
- **Linux, cron packaging:** renames each zfs-auto-snapshot cron file to `<file>.dumpstore-disabled`.
- **FreeBSD:** for each of the three periodic.conf files and four switches above, every definition that is `YES` is recorded (file, variable, value) in `periodic_state_file` and set to `NO` with `sysrc -f <file> <var>=NO`. A repeated takeover merges new finds into the record.

The request is idempotent. Bucket schedules (cron syntax):

| Bucket | Schedule |
|--------|----------|
| frequent | `*/15 * * * *` |
| hourly | `0 * * * *` |
| daily | `0 0 * * *` |
| weekly | `0 0 * * 0` |
| monthly | `0 0 1 * *` |

On success, publishes `autosnap.status` (this payload has no `last_runs`).

```json
{ "tasks": [ { "name": "Linux — stop and disable zfs-auto-snapshot systemd timers", "status": "changed" } ] }
```

Returns `409` on FreeBSD while zfstools runs from cron (`cron_files` in the status): dumpstore never edits a crontab, so remove the `zfs-auto-snapshot` lines from the named files first. Nothing is changed.

Returns `500` if the autosnap runner is not initialised, if the playbook fails (with `tasks`), or if scheduler registration fails.

### POST /api/v1/auto-snapshot/release

The inverse of takeover. It first unregisters dumpstore's bucket tasks, then runs `auto_snapshot_release.yml`. The playbook:

- **Linux, cron packaging:** renames each `<file>.dumpstore-disabled` back to `<file>`, unless the package has recreated the file in the meantime.
- **Linux, systemd timers:** re-enables and starts the timers listed in `timer_state_file`. If there is no record, it enables every installed `zfs-auto-snapshot-*.timer`. It then deletes the record.
- **FreeBSD:** restores each recorded value with `sysrc -f` (written quoted: `x=YES` comes back as `x="YES"`), then deletes the record. With no record, `periodic.conf` is left alone: release only puts back what takeover recorded (#228).

The package is never reinstalled. Publishes `autosnap.status`.

```json
{ "tasks": [ { "name": "Linux — enable and start zfs-auto-snapshot systemd timers", "status": "changed" } ] }
```

Returns `500` if the autosnap runner is not initialised or the playbook fails. The bucket tasks are already unregistered at that point.

### GET /api/v1/datasets/{name}/auto-snapshot

Returns the current `com.sun:auto-snapshot*` property values and their source (local/inherited/default) for the given dataset.

```json
{
  "com.sun:auto-snapshot":          { "value": "true",  "source": "local" },
  "com.sun:auto-snapshot:frequent": { "value": "4",     "source": "local" },
  "com.sun:auto-snapshot:hourly":   { "value": "24",    "source": "local" },
  "com.sun:auto-snapshot:daily":    { "value": "7",     "source": "local" },
  "com.sun:auto-snapshot:weekly":   { "value": "4",     "source": "local" },
  "com.sun:auto-snapshot:monthly":  { "value": "-",     "source": "-" }
}
```

A `value` and `source` of `"-"` mean the property is not set anywhere in the hierarchy.

### PUT /api/v1/datasets/{name}/auto-snapshot

Set or clear `com.sun:auto-snapshot*` properties on a dataset. Returns Ansible task steps.

**Request body** — any combination of these keys; omitted keys are left unchanged:

| Key | Values |
|-----|--------|
| `com.sun:auto-snapshot` | `"true"`, `"false"`, or `""` (inherit) |
| `com.sun:auto-snapshot:frequent` | integer 1–9999, or `""` (inherit) |
| `com.sun:auto-snapshot:hourly` | integer 1–9999, or `""` (inherit) |
| `com.sun:auto-snapshot:daily` | integer 1–9999, or `""` (inherit) |
| `com.sun:auto-snapshot:weekly` | integer 1–9999, or `""` (inherit) |
| `com.sun:auto-snapshot:monthly` | integer 1–9999, or `""` (inherit) |

Empty string (`""`) triggers `zfs inherit` on the property (clears the local value).

```json
{
  "com.sun:auto-snapshot": "true",
  "com.sun:auto-snapshot:daily": "7",
  "com.sun:auto-snapshot:monthly": "3"
}
```

---

## iSCSI targets

Expose ZFS volumes as iSCSI targets. Uses `targetcli`/LIO on Linux or `ctld` on FreeBSD. Endpoints return 501 if no backend is detected.

On FreeBSD dumpstore owns `/etc/ctl.conf` completely (#186): every write re-reads the file, changes the target list, and renders the whole file again — one portal group per listen address, discovery allowed and filtered to what each initiator may reach (`discovery-filter portal-name`), and per-target auth. Writes are gated: `POST`/`DELETE /api/v1/iscsi/targets/{iqn}` return `409 "ctld not initialised — run POST /api/v1/iscsi/init first"` until init has run. After reloading ctld the playbook checks `ctladm portlist` and ctld's listening sockets; if the new config did not take effect (e.g. a portal IP not assigned to the host), the previous file is restored, ctld reloaded, and the request fails with the reason.

### GET /api/v1/iscsi/status

```json
{ "backend": "freebsd", "initialized": false, "conf_path": "/etc/ctl.conf", "conf_exists": true }
```

`backend` is `linux`, `freebsd`, or `""`. On Linux `initialized` is always `true` (targetcli has no init gate) and `conf_path` is empty.

### POST /api/v1/iscsi/init

FreeBSD only (`400` on Linux, `501` without ctld). Backs up an existing `/etc/ctl.conf` once to `/etc/ctl.conf.pre-dumpstore` (never overwritten), imports the targets dumpstore can represent — zvol-backed, LUN 0, one portal, auth none or a single CHAP credential, which includes files written by earlier dumpstore versions — and renders the file from template, then enables and reloads (or starts) ctld. Everything else (other LUN types, multi-portal targets, auth groups, `chap-mutual`, global settings) is not carried over; each item is reported as a `skipped` step `Not imported: …`. Safe to call again.

```json
{ "initialized": true, "imported": 2, "skipped": 1, "tasks": [ … ] }
```

### GET /api/v1/iscsi/targets

List all iSCSI targets backed by ZFS volumes.

```json
[
  {
    "iqn": "iqn.2024-03.io.dumpstore:tank-vms-win11",
    "zvol_name": "tank/vms/win11",
    "zvol_device": "/dev/zvol/tank/vms/win11",
    "lun": 0,
    "portals": ["0.0.0.0:3260"],
    "auth_mode": "none",
    "initiators": []
  }
]
```

### POST /api/v1/iscsi/targets

Create an iSCSI target for a ZFS volume.

```json
{
  "zvol": "tank/vms/win11",
  "iqn": "iqn.2024-03.io.dumpstore:tank-vms-win11",
  "portal_ip": "0.0.0.0",
  "portal_port": "3260",
  "auth_mode": "none",
  "chap_user": "",
  "chap_password": "",
  "initiators": []
}
```

| Field | Required | Description |
|-------|----------|-------------|
| `zvol` | yes | ZFS volume name, must contain `/` |
| `iqn` | yes | RFC 3720 iSCSI Qualified Name (`iqn.YYYY-MM.domain:name`) |
| `portal_ip` | no | Listen IP, defaults to `0.0.0.0` |
| `portal_port` | no | Listen port, defaults to `3260` |
| `auth_mode` | yes | `"none"` or `"chap"` |
| `chap_user` | when chap | CHAP username |
| `chap_password` | when chap | CHAP password; no `"`, `\`, or newlines |
| `initiators` | no | Array of allowed initiator IQNs; empty = allow all |

Returns Ansible task steps. `409` if the IQN already exists or the zvol is already exported, and on FreeBSD before init; `501` when neither `targetcli` nor `ctld` is installed. FreeBSD: `400` if `/dev/zvol/<zvol>` does not exist. CHAP credentials are never returned by `GET /api/v1/iscsi/targets`.

Linux (targetcli): with CHAP and no initiators, every initiator may log in with the credentials (`generate_node_acls=1`); with initiators, each initiator ACL gets the credentials, since LIO applies TPG-level CHAP only to generated ACLs. The block backstore is named from the zvol with an injective encoding (`/` → `-`, `-` → `_-`, `_` → `__`; `tank/vms/win11` → `tank-vms-win11`). If any step fails, the target and backstore this request created are removed again and the config is re-saved, so a retry starts clean. The saved config is read from `/etc/rtslib-fb-target/saveconfig.json` (Debian/Ubuntu) or `/etc/target/saveconfig.json` (Fedora/RHEL).

### DELETE /api/v1/iscsi/targets/{iqn}

Remove an iSCSI target and its backstore. The zvol, and on Linux the backstore, are looked up from the target's LUN; a backstore another target still maps is kept. Returns `{iqn, zvol, tasks}`; `404` if no target has that IQN; `501` without an iSCSI backend. FreeBSD: `409` before init.

---

## Services

Manage the sharing daemons dumpstore controls (Samba, NFS, iSCSI). Status reads happen directly via `systemctl`/`service` — no Ansible overhead. Mutations (start/stop/restart/enable/disable) go through playbooks with op-log.

Logical service names: `samba`, `nfs`, `iscsi`, `wsdd`.

### GET /api/v1/services

Returns the status of all managed services. `active` comes from `systemctl is-active` on Linux. On FreeBSD it is whether the main daemon runs (`pgrep -x smbd`, `nfsd`, `ctld`; `service wsdd onestatus` for wsdd): rc.d's `status` exit code can't be trusted there (for a service not enabled in rc.conf, `samba_server status` exits 0 even when Samba is stopped). `enabled` is `systemctl is-enabled` or `<name>_enable="YES"` in rc.conf.

```json
[
  {
    "name": "samba",
    "display_name": "Samba (SMB)",
    "unit_name": "smbd",
    "active": true,
    "enabled": true,
    "state": "active",
    "installed": true
  }
]
```

`state` values: `active`, `inactive`, `failed`, `unknown`. `installed` is false when the unit file (Linux) or rc.d script (FreeBSD) is absent — `unit_name` is then the preferred candidate name.

### POST /api/v1/services/{service}/{action}

Control a service. Valid actions: `start`, `stop`, `restart`, `enable`, `disable`.

Returns Ansible task steps. `409` if the service is not installed on this host.

On FreeBSD, rc.d only starts and stops services enabled in `rc.conf` (#229). `stop` uses `onestop`, so it works for a disabled service and succeeds for one that isn't running, like `systemctl stop`. `start`/`restart` of a disabled service fail with rc.d's own "Cannot 'start' X. Set X_enable to YES…" — rc.d exits 0 there, so this used to be reported as a success while nothing started. Enable the service first; `onestart` is deliberately not used, since for `samba_server` it would also start winbindd.

On Linux, `enable` of a running unit that isn't enabled yet and has an `Alias=` (smbd: `smb.service`) stops it, enables it and starts it again — a short restart. Enabling it in place recreates the alias symlink, and on Ubuntu 24.04 (systemd 255) a systemd that has run since the package was installed then loses track of the running daemon: it shows as stopped and every later restart times out (#306).

---

## Users & Groups

Local Unix users and groups. Reads parse `/etc/passwd` and `/etc/group` directly. Writes go through playbooks, are serialised server-side, and push fresh `user.query` / `group.query` SSE events when they succeed.

**System-account protection:** modify, delete and SSH-key writes return `403` when the account's UID/GID is below `UID_MIN` from `/etc/login.defs` (default `1000`). Modify, delete and SSH-key writes also return `403` for `nobody` and `nfsnobody` (users), and group modify and delete for `nogroup`, `nobody` and `nfsnobody` (groups), whatever their ID. The playbooks repeat the check against the same `UID_MIN`, passed as `uid_min`.

Names (user, group, members, supplementary groups) must match `^[a-zA-Z_][a-zA-Z0-9._-]{0,31}$`. Lists are comma-separated. Paths (`shell`, `home`) must match `^/[a-zA-Z0-9/_.-]+$`. Passwords are **plaintext** — the OS hashes them (`chpasswd` on Linux, `pw usermod -h 0` on FreeBSD) — and must not contain newline characters.

A playbook failure, including a failed playbook `assert`, returns `500` with `tasks`.

### GET /api/v1/users

All entries in `/etc/passwd`, including system accounts.

```json
[
  { "username": "root",  "uid": 0,    "gid": 0,    "home": "/root",       "shell": "/bin/bash" },
  { "username": "alice", "uid": 1001, "gid": 1001, "home": "/home/alice", "shell": "/bin/bash" }
]
```

### POST /api/v1/users

Create a local user (`user_create.yml`). The home directory is always created.

`shell` must be one of `user_shells` from `GET /api/v1/system/schema`, or an installed no-login shell (`400` otherwise, #315). Without one, the user gets bash where it is listed (`/bin/bash`, or `/usr/local/bin/bash` on FreeBSD once the bash package has added itself to `/etc/shells`), else `/bin/sh`. Shells installed from FreeBSD packages live in `/usr/local/bin` and are accepted the same way, through `/etc/shells`.

```json
{
  "username": "alice",
  "shell": "/bin/bash",
  "uid": "1001",
  "group": "",
  "groups": "wheel,backup",
  "password": "s3cret",
  "create_group": true,
  "smb_user": true
}
```

| Field | Required | Description |
|-------|----------|-------------|
| `username` | yes | Login name |
| `shell` | no | Login shell, defaults to `/bin/bash` |
| `uid` | no | Explicit UID **as a string**; must be `>= UID_MIN` (playbook assert). Empty = auto |
| `group` | no | Primary group name; created if it doesn't exist |
| `groups` | no | Comma-separated supplementary groups |
| `password` | no | Plaintext password; empty leaves the account without one |
| `create_group` | no | `true` creates a group named after the user and makes it the primary group (unless `group` is set) |
| `smb_user` | no | `true` also registers the user in Samba (`smbpasswd -a`) with the same password. Requires `password`: `400 smb_user requires a password` otherwise |

Returns `201`:

```json
{ "username": "alice", "tasks": [ … ] }
```

### PUT /api/v1/users/{name}

Modify a user (`user_modify.yml`). `404` if the user doesn't exist, `403` for system and protected accounts.

A new `shell` follows the same rule as on create; the user's current shell is accepted unchanged, so editing other fields of an account with an unlisted shell still works. `home` must be an absolute path in clean form, without `.` or `..` segments or a trailing slash (`400`, #315).

```json
{
  "shell": "/bin/zsh",
  "group": "storage",
  "user_groups": "wheel,backup",
  "password": "",
  "home": "/tank/home/alice",
  "move_home": true,
  "smb_sync": false
}
```

| Field | Required | Description |
|-------|----------|-------------|
| `shell` | no | New login shell; empty = unchanged |
| `group` | no | New primary group (must already exist); empty = unchanged |
| `user_groups` | no | Comma-separated supplementary groups. **Replaces** the current set. Omitted = unchanged; an explicit empty string **clears all** supplementary groups |
| `password` | no | New plaintext password; empty = unchanged |
| `home` | no | New home directory; created as `0700` and owned by the user. Empty = unchanged |
| `move_home` | no | With `home`: copy the old home's contents, dotfiles included, then delete the old directory. Refused (before anything changes) when the old home is `/` or a top-level directory, a symlink, a mountpoint (a ZFS dataset: rename it or change its mountpoint instead), not a normalised absolute path, or contains the new home (#229) |
| `smb_sync` | no | With `password`: also update the Samba password (`smbpasswd -s`) |

```json
{ "username": "alice", "tasks": [ … ] }
```

### DELETE /api/v1/users/{name}

Delete a user **and their home directory** (`userdel` with remove and force). `404` if the user doesn't exist, `403` for system and protected accounts. Doesn't remove the user from Samba — use [`DELETE /api/v1/smb/users/{name}`](#delete-apismb-usersname).

```json
{ "username": "alice", "tasks": [ … ] }
```

### GET /api/v1/users/{name}/ssh-keys

Reads `<home>/.ssh/authorized_keys` and returns one entry per non-blank, non-`#` line, with its OpenSSH SHA256 fingerprint (identical to `ssh-keygen -lf`). A leading options field (`from="…",no-pty …`) is skipped when parsing. Lines that can't be parsed have empty `type`/`fingerprint` and can't be removed through the API. If the file is missing, `keys` is `[]`. `404` if the user doesn't exist. `409` if `~/.ssh` or `authorized_keys` is a symlink, a hard link, not a regular file or directory, or not owned by the user (see the note under POST).

```json
{ "keys": [ { "key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI… alice@laptop", "type": "ssh-ed25519", "fingerprint": "SHA256:a1ZSPmADOkmNRQozRPfkpT+3L/FxfP+/OF+7UHWjENQ", "comment": "alice@laptop" } ] }
```

### POST /api/v1/users/{name}/ssh-keys

Add an authorized key. Creates `~/.ssh` (`0700`) and `authorized_keys` (`0600`) if they are missing, owned by the user and their primary group. The key is appended only if that exact line isn't already present.

The file is written in Go, confined to the user's home (`os.Root`), and replaced atomically (temp file + rename); it is never written through an existing name. Because the user controls their home while dumpstore runs as root, `~/.ssh` must be a directory owned by the user and `authorized_keys` a regular file owned by the user with a single link; a symlink (to anywhere), a hard link or another owner gets `409` and nothing is touched (#215, #216).

```json
{ "key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI… alice@laptop" }
```

`key` is trimmed and must be a single line starting with `ssh-`, `ecdsa-sha2-` or `sk-` (`400` otherwise). `404` if the user doesn't exist, `403` if UID < `UID_MIN` or the user is `nobody`/`nfsnobody`, `409` for an unsafe `~/.ssh` or key file (above).

```json
{ "tasks": [ … ] }
```

### DELETE /api/v1/users/{name}/ssh-keys/{fingerprint}

Remove the authorized key with that fingerprint, with the same safety rules as POST (comments and other lines are kept verbatim). The fingerprint is the one returned by the list; percent-encode it (it can contain `/` and `+`), e.g. `DELETE /api/v1/users/alice/ssh-keys/SHA256%3Aa1ZSPmADOkmNRQozRPfkpT%2B3L%2FFxfP%2B%2FOF%2B7UHWjENQ`. No body.

`400` if the fingerprint doesn't start with `SHA256:`, `404` if the user or the key doesn't exist, `403` if UID < `UID_MIN` or the user is `nobody`/`nfsnobody`, `409` for an unsafe `~/.ssh` or key file.

```json
{ "tasks": [ … ] }
```

### GET /api/v1/groups

All entries in `/etc/group`. `members` lists only supplementary members, never users whose primary group this is. It is always an array.

```json
[
  { "name": "wheel",   "gid": 0,    "members": [ "root" ] },
  { "name": "storage", "gid": 1500, "members": [ "alice", "bob" ] }
]
```

### POST /api/v1/groups

Create a local group (`group_create.yml`).

```json
{ "groupname": "storage", "gid": "1500" }
```

| Field | Required | Description |
|-------|----------|-------------|
| `groupname` | yes | Group name |
| `gid` | no | Explicit GID **as a string**; must be `>= UID_MIN` (playbook assert). Empty = auto |

Returns `201`:

```json
{ "groupname": "storage", "tasks": [ … ] }
```

### PUT /api/v1/groups/{name}

Rename a group, change its GID, and set its member list (`group_modify.yml`). `404` if the group doesn't exist, `403` for system and protected groups.

```json
{ "new_name": "media", "gid": "1501", "members": "alice,bob" }
```

| Field | Required | Description |
|-------|----------|-------------|
| `new_name` | no | Rename to this name (`groupmod -n` / `pw groupmod -l`); empty = keep |
| `gid` | no | New GID as a string, `>= UID_MIN`; empty = keep |
| `members` | no | Comma-separated members. **Always applied** (`gpasswd -M` / `pw groupmod -M`): replaces the current list, and empty or omitted **removes all members**. Every name must be an existing user — otherwise `400 "unknown member(s): …"` |

`groupname` in the response is the new name if the group was renamed:

```json
{ "groupname": "media", "tasks": [ … ] }
```

### DELETE /api/v1/groups/{name}

Delete a local group (`group_delete.yml`). `404` if the group doesn't exist, `403` for system and protected groups.

```json
{ "groupname": "storage", "tasks": [ … ] }
```

---

## Dataset ownership

Owner and group of a dataset's **mountpoint directory**. Volumes, and datasets with `mountpoint=none` or `mountpoint=legacy`, return `400 "dataset … has no mountpoint"`.

### GET /api/v1/datasets/{name}/owner

```json
{ "dataset": "tank/data", "mountpoint": "/tank/data", "owner": "alice", "group": "storage" }
```

`owner` and `group` are numeric strings (e.g. `"1005"`) when the UID or GID has no name.

### PUT /api/v1/datasets/{name}/owner

Set the mountpoint's owner and group (`dataset_chown.yml`, which runs `chown [-R] owner:group <mountpoint>`).

```json
{ "owner": "alice", "group": "storage", "recursive": false }
```

| Field | Required | Description |
|-------|----------|-------------|
| `owner` | yes | User name |
| `group` | yes | Group name — both are required; to change only one, send the current value for the other |
| `recursive` | no | `true` applies `chown -R` to everything below the mountpoint |

`404` if the dataset doesn't exist. `409` when the dataset isn't mounted or its mountpoint path is not a plain directory (a symlink, say): unmounted, that path belongs to the parent dataset, and whoever owns the parent directory could plant a symlink there that root would follow (#220). The response follows; a failed `chown` (e.g. unknown user) returns `500` with `tasks`.

```json
{ "dataset": "tank/data", "tasks": [ … ] }
```

---

## ACLs

### GET /api/v1/datasets/acl-status

Map of dataset name → `true`/`false` for every mounted filesystem (volumes and datasets with mountpoint `none`/`-` are left out). Used for the ACL badge in the datasets table.

```json
{ "tank": false, "tank/data": true, "tank/media": false }
```

A dataset is `true` if `getfacl` shows more than the three base entries (or `nfs4_getfacl` shows any entry), **or** if its `acltype` is anything other than `off`. So `true` means "extended entries present or ACLs enabled", not strictly "has extra entries". When neither tool is installed, the result is based on `acltype` alone. `500` only if `zfs list` fails.

### GET /api/v1/datasets/{name}/acl

Returns the ACL type and entries for the dataset's mountpoint.

```json
{
  "dataset": "tank/data",
  "mountpoint": "/mnt/data",
  "acl_type": "posix",
  "entries": [
    { "tag": "user",  "qualifier": "",      "perms": "rwx", "default": false },
    { "tag": "user",  "qualifier": "alice", "perms": "r-x", "default": false },
    { "tag": "group", "qualifier": "",      "perms": "r-x", "default": false },
    { "tag": "mask",  "qualifier": "",      "perms": "rwx", "default": false },
    { "tag": "other", "qualifier": "",      "perms": "---", "default": false }
  ]
}
```

`acl_type` is one of `"posix"`, `"nfsv4"`, or `"off"`.

For NFSv4 datasets each entry has the form:
```json
{ "tag": "A", "flags": "fd", "qualifier": "OWNER@", "perms": "rwaDxtTnNcCoy" }
```

### POST /api/v1/datasets/{name}/acl/entries

Add or modify an ACL entry. The `ace` string format depends on the dataset's `acltype`:

- **POSIX**: `setfacl -m` spec — `"user:alice:rwx"`, `"group:storage:r-x"`, `"default:user:alice:rwx"`
- **NFSv4**: full ACE string — `"A::alice@localdomain:rwaDxtTnNcCoy"`

```json
{ "ace": "user:alice:rwx", "recursive": false }
```

`recursive` (POSIX only) applies `setfacl -R` to all files inside the mountpoint.

`409` when the dataset isn't mounted or its mountpoint path is not a plain directory (a symlink, say): unmounted, that path belongs to the parent dataset, and whoever owns the parent directory could plant a symlink there that root would follow (#220).

### DELETE /api/v1/datasets/{name}/acl/entries

Remove an ACL entry. The `entry` query parameter:

- **POSIX**: `user:alice`, `default:group:storage`
- **NFSv4**: full ACE string to match

Append `&recursive=true` (POSIX only) to remove recursively. Same mount check as adding an entry (`409`, #220).

---

## SMB shares & users

dumpstore owns `smb.conf` (`/etc/samba/smb.conf` on Linux, `/usr/local/etc/smb4.conf` on FreeBSD) and renders it from a template on every config write. Per-dataset shares are Samba **usershares** (`net usershare`), stored in dumpstore's own directory (`/etc/dumpstore/smb/usershares`, or `/usr/local/etc/dumpstore/smb/usershares` on FreeBSD).

**Init gate:** `GET /api/v1/smb/shares`, `PUT`/`DELETE /api/v1/smb/shares/{name}`, `POST`/`DELETE /api/v1/smb/users/{name}` (as well as homes, Time Machine and wsdd writes) return `409 "Samba not initialised — run POST /api/v1/smb/init first"` until `smb.conf` was rendered by dumpstore (its first line is `# This file is managed by dumpstore.`). A missing, distro-default or hand-written `smb.conf` doesn't count.

### GET /api/v1/smb/status

```json
{
  "initialized": true,
  "conf_path": "/etc/samba/smb.conf",
  "os": "linux",
  "conf_mtime": "2026-11-10T09:14:02Z",
  "wsdd": { "installed": true, "unit": "wsdd", "state": "active", "active": true, "enabled": true,
            "conf_path": "/etc/default/wsdd", "manageable": true, "managed": true, "workgroup": "WORKGROUP" }
}
```

| Field | Description |
|-------|-------------|
| `initialized` | `smb.conf` at `conf_path` was rendered by dumpstore (starts with its header) |
| `conf_path` | OS-specific `smb.conf` path |
| `os` | `linux` or `freebsd` |
| `conf_mtime` | UTC mtime of `smb.conf`; omitted when the file is missing |
| `wsdd` | See [Windows Discovery (wsdd)](#windows-discovery-wsdd); omitted when `smb.conf` can't be parsed |

### POST /api/v1/smb/init

Initialise Samba for dumpstore. Safe to call again.

1. Returns `422 "Samba not installed — run: <install command>"` if `smbd` is missing.
2. `smb_init.yml`: copies an existing `smb.conf` to `smb.conf.pre-dumpstore` once (never overwritten). On Linux it ensures the `sambashare` group exists. It creates the usershares directory (`1770 root:sambashare` on Linux, `1755 root:wheel` on FreeBSD).
3. `smb_apply.yml`: renders `smb.conf` from the template and carries over `workgroup` and `server string` from the existing file (defaults `WORKGROUP` / `Samba Server`). It checks the rendered file with `testparm -s` first, so a config Samba can't load never reaches `smb.conf`, then creates the referenced directories, deploys the file (keeping a backup), and reloads Samba (`smbd`+`nmbd`, or `samba_server` on FreeBSD), and renders the wsdd options file if wsdd is installed. If Samba won't reload or start with the new file, the previous one is restored and Samba reloaded with it (#229).

```json
{ "initialized": true, "tasks": [ … ] }
```

`tasks` holds the steps from both playbooks, in order.

### GET /api/v1/smb/shares

Reads the usershare files directly, so the list also includes shares whose path no longer exists (`path_missing: true`). Samba hides those shares but re-activates them when the path reappears. Sorted by name; `[]` if there are none.

```json
[
  { "name": "data",  "path": "/tank/data",  "path_missing": false },
  { "name": "olds",  "path": "/tank/olds",  "path_missing": true }
]
```

### PUT /api/v1/smb/shares/{name}

Create or update a usershare for the dataset's mountpoint (`smb_usershare_set.yml` → `net usershare add <sharename> <mountpoint> "" S-1-1-0:F guest_ok=n`; `S-1-1-0` is Everyone's well-known SID, so no running `smbd` is needed to resolve it). Adding the share holds the [reference guard](#reference-guard-409) lock, so the dataset can't be destroyed or moved at the same moment. Once the share exists, it blocks destroy, rename and mountpoint changes of the dataset.

The share name is the path parameter (1–80 chars of `[a-zA-Z0-9._-]`); the body names the dataset:

```json
{ "dataset": "tank/data" }
```

`400` for an invalid dataset name or sharename. A dataset whose mountpoint is `none` or `-` fails the playbook (`500` with `tasks`).

```json
{ "dataset": "tank/data", "sharename": "data", "tasks": [ … ] }
```

### DELETE /api/v1/smb/shares/{name}

Remove a usershare (`smb_usershare_unset.yml` → `net usershare delete <sharename>`). Works for stale shares whose path no longer exists too. `404` if no usershare has that name. The response reports the path the share pointed to:

```json
{ "sharename": "data", "path": "/tank/data", "tasks": [ … ] }
```

### GET /api/v1/smb/users

Users in Samba's passdb (`pdbedit -L`). Not behind the init gate. If `pdbedit` isn't installed, the response is `200` with `available: false`.

```json
{ "available": true, "users": [ "alice", "bob" ] }
```

### PUT /api/v1/smb/users/{name}

Register an existing local user with Samba, or reset their Samba password (`smb_user_add.yml` → `smbpasswd -a -s`).

```json
{ "password": "s3cret" }
```

`password` is required and must not contain newline characters (`400`). The playbook fails (`500` with `tasks`) if `smbpasswd` is missing or the Unix user doesn't exist.

```json
{ "username": "alice", "tasks": [ … ] }
```

### DELETE /api/v1/smb/users/{name}

Remove a user from Samba's passdb (`smb_user_remove.yml` → `pdbedit -x -u`). The Unix account isn't touched.

```json
{ "username": "alice", "tasks": [ … ] }
```

---

## SMB Home Shares

Manage the Samba `[homes]` section in `smb.conf`. When enabled, each authenticated user automatically gets a personal share mapped to a subdirectory under the configured base path.

### GET /api/v1/smb/homes

Returns the current `[homes]` configuration. If the section is not present, `enabled` is `false` and all fields are empty.

```json
{
  "enabled": true,
  "path": "/tank/homes/%U",
  "browseable": "yes",
  "read_only": "no",
  "create_mask": "0644",
  "directory_mask": "0755"
}
```

### PUT /api/v1/smb/homes

Enable or update the `[homes]` section. Returns Ansible task steps.

```json
{
  "path": "/tank/homes/%U",
  "dataset": "tank/homes",
  "browseable": "yes",
  "read_only": "no",
  "create_mask": "0644",
  "directory_mask": "0755"
}
```

| Field | Required | Description |
|-------|----------|-------------|
| `path` | one of `path`/`dataset` | Path of the home directories; `%U` is replaced by the username. Must be absolute and clean, with no control characters or backslashes (`400`) |
| `dataset` | one of `path`/`dataset` | Dataset whose mountpoint + `/%U` becomes the path (used when `path` is empty) |
| `browseable` | no | `"yes"` or `"no"` (default `"no"`) — whether the share is visible in browse lists |
| `read_only` | no | `"yes"` or `"no"` (default `"no"`) |
| `create_mask` | no | File creation mask (default `"0644"`) |
| `directory_mask` | no | Directory creation mask (default `"0755"`) |

### DELETE /api/v1/smb/homes

Remove the `[homes]` section from `smb.conf`. Returns Ansible task steps.

---

## Windows Discovery (wsdd)

wsdd announces the host in the Windows Network view. It advertises only the host and its workgroup, so dumpstore derives everything from `smb.conf` — there are no separate settings. `GET /api/v1/smb/status` carries a `wsdd` object:

| Field | Description |
|-------|-------------|
| `installed` | wsdd unit (Linux) / rc.d script (FreeBSD) present |
| `install_hint` | Distro install command (only when not installed) |
| `unit`, `state`, `active`, `enabled` | Service status (`wsdd-server` on Debian/Ubuntu, else `wsdd`) |
| `conf_path` | Options file dumpstore renders — the unit's `EnvironmentFile`; `""` on FreeBSD |
| `manageable` | Linux: the unit expands `$WSDD_PARAMS`; always true on FreeBSD |
| `managed` | Options file carries dumpstore's header (FreeBSD: always true — rc.d reads `smb4.conf`) |
| `workgroup` | Workgroup announced (`""` → wsdd's default `WORKGROUP`; names with spaces/shell characters are not passed) |

On Linux every Samba config write (`smb_apply.yml`) also renders the options file and restarts wsdd only if it was running and the file changed.

### POST /api/v1/smb/wsdd/apply

Re-applies the current Samba config so the wsdd options file is rendered — for hosts where wsdd was installed after Samba was initialised. Returns Ansible task steps. `409` if Samba is not initialised, or wsdd is not installed / its unit does not read `$WSDD_PARAMS`.

---

## Time Machine Shares

Manage Samba shares configured as macOS Time Machine backup targets using `vfs_fruit` with catia and streams_xattr VFS modules.

### GET /api/v1/smb/timemachine

List all Time Machine shares. Parses `smb.conf` for sections with `fruit:time machine = yes`.

```json
[
  {
    "name": "timemachine",
    "path": "/tank/backups/timemachine",
    "max_size": "1T",
    "valid_users": "alice bob"
  }
]
```

### PUT /api/v1/smb/timemachine/{name}

Create or update the Time Machine share named by the path parameter. Returns Ansible task steps.

```json
{
  "dataset": "tank/backups",
  "path": "/tank/backups/timemachine",
  "max_size": "1T",
  "valid_users": "alice bob"
}
```

| Field | Required | Description |
|-------|----------|-------------|
| `dataset` | one of `path`/`dataset` | Dataset whose mountpoint becomes the path (used when `path` is empty) |
| `path` | one of `path`/`dataset` | Filesystem path for the share: absolute and clean, no control characters, backslashes or `%` (`400`) |
| `max_size` | no | Maximum size for Time Machine backups: a number with an optional `K`/`M`/`G`/`T`/`P` suffix, e.g. `500G` (`400` otherwise) |
| `valid_users` | no | Allowed users and groups (`@group`, `+group`, `&group`), separated by commas or spaces (`400` otherwise) |

The share name must not be a reserved section (`global`, `homes`, `printers`, `print$`; `400`). Every value is also re-checked before `smb.conf` is written: a newline would otherwise start a new parameter or section in the file dumpstore owns (#217).

### DELETE /api/v1/smb/timemachine/{name}

Remove a Time Machine share from `smb.conf`. Returns Ansible task steps.

---

## TLS / HTTPS

TLS settings live in `dumpstore.conf` (`tls_enabled`, `tls_cert_path`, `tls_key_path`, and for ACME `acme_enabled`, `acme_email`, `acme_domain`). Every change rewrites the whole file from Go under one lock, so concurrent password, username and TLS changes can't overwrite each other, and the ACME settings survive a restart (#227). **No endpoint switches the running server to HTTPS.** HTTPS starts only when dumpstore is restarted with `--tls` and both cert paths are set. The certificate is read once at startup, so a restart is also needed after every gencert/issue/renew. With `--tls`, `-addr` is ignored: HTTPS listens on `--tls-port` (default `443`) and plain HTTP on `--http-port` (default `80`) answers with `301` to `https://`.

Path fields must be absolute and must not contain NUL, `;`, `|`, `&`, `$` or `` ` ``. Hostnames and domains must be DNS names (labels of letters, digits and `-`).

### GET /api/v1/tls

```json
{
  "enabled": true,
  "cert_path": "/etc/dumpstore/tls/cert.pem",
  "key_path": "/etc/dumpstore/tls/key.pem",
  "cn": "nas.local",
  "sans": ["nas.local", "127.0.0.1"],
  "expires_at": "2036-11-08T10:12:00Z",
  "days_remaining": 3649,
  "self_signed": true
}
```

| Field | Notes |
|-------|-------|
| `enabled` | The `tls_enabled` config flag, **not** whether HTTPS is being served (that depends on `--tls`) |
| `cn`, `sans`, `expires_at`, `days_remaining`, `self_signed` | Parsed from the first PEM block of `cert_path`; omitted if the file cannot be read or parsed. `sans` = DNS names + IPs. `self_signed` = issuer equals subject. `days_remaining` is negative once expired and omitted when `0` |
| `acme_email`, `acme_domain` | Present only after `POST /api/v1/tls/acme/issue` in the current process (not persisted, see below) |

All fields except `enabled` are omitted when empty.

### POST /api/v1/tls/self-signed

Generate a self-signed certificate and point the config at it.

```json
{ "hostname": "nas.local", "cert_dir": "/etc/dumpstore/tls" }
```

| Field | Required | Description |
|-------|----------|-------------|
| `hostname` | yes | Becomes CN and DNS SAN |
| `cert_dir` | no | Default `<config dir>/tls` (e.g. `/etc/dumpstore/tls`, `/usr/local/etc/dumpstore/tls`). Must be an absolute path of `A-Z a-z 0-9 . _ / -` only |

Runs `tls_gencert.yml`: creates `cert_dir` (`0700`), then `openssl req -x509` with an ECDSA P-256 key, valid 3650 days, SAN `IP:127.0.0.1,DNS:<hostname>`, written to `cert.pem` / `key.pem` (key `0600`). Every request writes a new certificate and key, replacing any existing ones. Then `tls_set_config.yml` stores both paths and `tls_enabled: true`. Returns the Ansible task steps of both playbooks.

`400` missing/invalid `hostname` or invalid `cert_dir` · `500` playbook failure.

### PATCH /api/v1/tls

Use an existing certificate + key from disk (e.g. from certbot or acme.sh).

```json
{ "cert_path": "/etc/letsencrypt/live/nas.example.com/fullchain.pem",
  "key_path":  "/etc/letsencrypt/live/nas.example.com/privkey.pem" }
```

| Field | Required | Description |
|-------|----------|-------------|
| `cert_path` | yes | PEM certificate (chain) |
| `key_path` | yes | PEM private key matching the certificate |

Both paths must be absolute and consist of `A-Z a-z 0-9 . _ / -` only (`400` otherwise); the same rule applies to `cert_dir` for self-signed and ACME certificates.

Before anything is written, the pair is loaded in Go (`tls.LoadX509KeyPair`), so files that are missing, unreadable or don't match are rejected. Then `tls_set_config.yml` stores the paths and `tls_enabled: true`. Files are not copied. Returns Ansible task steps.

`400` missing/invalid path or `invalid cert/key pair: …` · `500` playbook failure.

### POST /api/v1/tls/acme/issue

Issue a Let's Encrypt certificate with [`lego`](https://go-acme.github.io/lego/).

```json
{ "email": "admin@example.com", "domain": "nas.example.com", "cert_dir": "/etc/dumpstore/tls/acme" }
```

| Field | Required | Description |
|-------|----------|-------------|
| `email` | yes | ACME account email |
| `domain` | yes | Single domain; no wildcards |
| `cert_dir` | no | lego `--path`; default `<config dir>/tls/acme` |

Runs `tls_acme_issue.yml`: checks that `lego` is installed, creates `cert_dir` (`0700`), runs `lego --email … --domains … --path … --tls run`. This is the **TLS-ALPN-01** challenge: Let's Encrypt must reach this host on port 443, and nothing (including dumpstore itself with `--tls`) may be listening on 443. Then `tls_set_config.yml` stores `<cert_dir>/certificates/<domain>.crt` / `.key` and `tls_enabled: true`. Returns the Ansible task steps of both playbooks.

`email`/`domain` are kept **in memory only**, not in `dumpstore.conf`. After a restart, renew no longer knows them (see below).

`400` missing/invalid `email`, `domain` or `cert_dir` · `500` lego missing, challenge failed, or playbook failure.

### POST /api/v1/tls/acme/renew

No request body. Runs `tls_acme_renew.yml` → `lego --email … --domains … --path <cert_dir> --tls renew --days 30` using the email/domain from the last issue. lego renews only when the certificate expires within 30 days; otherwise the call succeeds without changing anything. `cert_dir` is derived from the configured cert path (two levels up from `certificates/<domain>.crt`).

**Renewal is manual.** dumpstore has no renewal timer. Same port-443 constraint as issue, so this fails while dumpstore itself serves HTTPS on 443. Restart afterwards to load the renewed certificate. Returns Ansible task steps.

`400 "ACME is not configured"` if no issue has run since the process started (includes every restart after an issue) · `400 "ACME email and domain are not set"` · `500` lego missing or renewal failed.

---

## Server-Sent Events

### GET /api/v1/events

Subscribe to live data updates. The server pushes named events whenever data changes.

**Query parameter:** `topics` — comma-separated list of topics to subscribe to. Unknown names are ignored and a repeated name counts once (#280).

**Available topics:**

| Topic                | Data                                            | Cadence |
|----------------------|-------------------------------------------------|---------|
| `pool.query`         | Same JSON as `GET /api/v1/pools`                   | Every 10 s on change |
| `poolstatus`         | Same JSON as `GET /api/v1/pools/status`              | Every 10 s on change |
| `dataset.query`      | Same JSON as `GET /api/v1/datasets`                | Every 10 s on change |
| `snapshot.query`     | Same JSON as `GET /api/v1/snapshots`               | Every 10 s on change |
| `autosnapshot.query` | Same JSON as `GET /api/v1/auto-snapshot/schedules` | Every 10 s on change |
| `iostat`             | Same JSON as `GET /api/v1/pools/iostat`                  | Every 10 s |
| `user.query`         | Same JSON as `GET /api/v1/users`                   | Every 10 s on change + after writes |
| `group.query`        | Same JSON as `GET /api/v1/groups`                  | Every 10 s on change + after writes |
| `service.query`      | Same JSON as `GET /api/v1/services`                | Every 10 s on change |
| `jobs.update`        | Single job object (as `GET /api/v1/jobs/{id}`)     | On every job state change |
| `replication.update` | Same JSON as `GET /api/v1/replication/tasks`             | On task create/update/delete + after each scheduled run |
| `autosnap.status`    | Same JSON as `GET /api/v1/auto-snapshot/status`    | After takeover / release |
| `ansible.progress`   | Single step `{op, seq, name, status, msg}` (see [Operations](#operations)) | Streamed during every write (Ansible and ops lanes); not cached |

Unknown topic names are ignored. The browser UI subscribes to all of them and falls back to 30 s REST polling (retrying SSE after 5 s) if the stream drops.

```
event: pool.query
data: [{"name":"tank","health":"ONLINE",...}]

event: iostat
data: [{"pool":"tank","read_ops":0,"write_ops":443,...}]
```

Example — watch pool health and I/O live:

```bash
curl -N 'http://localhost:8080/api/v1/events?topics=pool.query,iostat'
```

---

## Error responses

Non-2xx responses return:

```json
{
  "error": "human-readable message",
  "tasks": [ ... ]
}
```

`tasks` is populated for Ansible-backed operations and contains the step results up to the point of failure.
