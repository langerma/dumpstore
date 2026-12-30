# dumpstore

A lightweight NAS management UI written in Go — built for Linux and FreeBSD, designed to stay out of the way of a vanilla system.

No container runtime, no database, no Node.js. Just a single compiled binary, some Ansible playbooks, and a handful of static files.

dumpstore **manages** ZFS and sharing (SMB, NFS, iSCSI, wsdd, and the local users and permissions they need) and owns the config of every service it manages. Everything else — identity, monitoring, UPS, notifications — it only **integrates** with.

> **AI disclosure:** dumpstore is developed with heavy use of AI coding assistants, mainly [Claude Code](https://claude.com/claude-code). Most commits are AI-assisted — they carry a `Co-Authored-By: Claude` trailer. Every change is merged by the maintainer and has to pass CI (build, unit tests, CodeQL, OpenAPI lint); the Linux and FreeBSD VM integration suites run nightly and on every PR that touches backend code. AI-written code can still contain subtle mistakes, and dumpstore runs as root and rewrites system configuration: read the code, try it on a non-critical machine first, and report problems through the issue tracker or [SECURITY.md](https://github.com/langerma/dumpstore/blob/main/SECURITY.md). Provided as is — see [LICENSE](https://github.com/langerma/dumpstore/blob/main/LICENSE).

## Features

**Pools & disks**
- Pool overview: health, capacity, fragmentation, dedup ratio, live I/O and the vdev tree
- Create, import and export pools; give every disk a role at create time (data, special, dedup, log, cache, spare) or add those vdevs later; disks the OS uses are never offered
- Replace, offline and online disks with resilver progress; S.M.A.R.T. health per drive
- Start and cancel scrubs, and schedule them per pool with cron; the OS's own scrub job is shown, never edited

**Datasets & snapshots**
- Dataset browser with a detail drawer for properties, sharing, permissions and snapshots
- Create, rename and destroy datasets and zvols, refused while a share, iSCSI target or replication task still uses them
- Per-user and per-group quotas; `zfs rewrite` as a background job (OpenZFS 2.3+)
- Snapshot create, clone, diff and batch delete
- Built-in auto-snapshot scheduler for `com.sun:auto-snapshot*`, with takeover from and release back to the OS daemon

**Replication & jobs**
- One-off `zfs send | zfs recv` to a local pool or over SSH, incremental and `--raw`
- Cron-scheduled replication with holds, automatic incremental bases and per-task retention on both sides
- Long transfers run as cancellable background jobs that survive a restart and are never orphaned on shutdown

**Sharing**
- SMB shares, Samba users, `[homes]` and Time Machine targets; dumpstore owns `smb.conf` and checks every write with `testparm`
- NFS through the ZFS `sharenfs` property
- iSCSI targets for zvols with CHAP and initiator ACLs (`targetcli` on Linux, an owned `/etc/ctl.conf` on FreeBSD)
- Windows network discovery through wsdd; start, stop, enable and disable Samba, NFS, iSCSI and wsdd

**Users & permissions**
- Local users and groups, with SSH keys and Samba password sync; no-login shells for Samba-only users
- POSIX and NFSv4 ACLs, and dataset owner/group

**Security & operation**
- argon2id password login with rate limiting, or opt-in delegation to a reverse proxy that logs users in; cross-site writes refused
- HTTPS through a reverse proxy in front (caddy, nginx, haproxy): dumpstore serves plain HTTP and leaves certificates to the proxy
- Every write streams its own progress to the op-log, and its result survives a dropped connection
- Live updates over Server-Sent Events, with polling as a fallback

**Observability & API**
- Prometheus `/metrics` and optional OpenTelemetry export (traces, logs, metrics)
- A request ID on every log line and an audit entry for every write
- Versioned HTTP API under `/api/v1` with an OpenAPI 3.2.1 spec generated from the code ([`api/openapi.json`](https://github.com/langerma/dumpstore/blob/main/api/openapi.json))

The full list with versions, and what is planned, is in [FEATURES.md](https://github.com/langerma/dumpstore/blob/main/FEATURES.md).

## Quick start

On Linux, grab the `.deb`/`.rpm` from the [latest release](https://github.com/langerma/dumpstore/releases) — see [[Installation]] — or install from source:

```bash
git clone https://github.com/langerma/dumpstore.git
cd dumpstore
sudo ./install.sh
```

The installer prompts for the admin password, and the service listens on `http://<host>:8080`. See [[Installation]] for requirements, options, and configuration.

## Security

dumpstore has built-in session-based authentication (argon2id). If no password is configured the service binds to `127.0.0.1` only. It runs as root (required for ZFS) — see [SECURITY.md](https://github.com/langerma/dumpstore/blob/main/SECURITY.md) for TLS and the recommended deployment topology.

A playbook run succeeds or fails by `ansible-playbook`'s exit code (a tolerated `ignore_errors` failure shows as *ignored*, not as the error), and a timeout stops the whole process group, module children included (#273, #277). Values handed to the Ansible playbooks (passwords included) travel in a root-only temporary file, not on the command line, and are marked `!unsafe` so Ansible never evaluates them as templates (#214). Linux iSCSI CHAP credentials additionally travel through `targetcli`'s stdin, so no secret appears in any process's arguments (#218), and every task that handles a secret runs with `no_log`, so it never reaches the op-log, the live event stream or the journal (#272).

## Contributing

Contributions are welcome. See [CONTRIBUTING.md](https://github.com/langerma/dumpstore/blob/main/CONTRIBUTING.md) for the workflow, conventions, and docs update requirements. This project follows a [Code of Conduct](https://github.com/langerma/dumpstore/blob/main/CODE_OF_CONDUCT.md).

## Pages

- [[Installation]] — requirements, install options, authentication, HTTPS via a reverse proxy, command-line flags, service configuration, versioning
- [[Observability]] — Prometheus metrics reference, OpenTelemetry setup (traces, logs, metrics), log and audit format
- [[Architecture]] — execution lanes, service ownership, frontend, observability internals, project layout, testing
- [[API Reference]] — every endpoint with request/response examples, and the SSE event stream
- [[Screenshots]] — every tab and dialog
