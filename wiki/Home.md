# dumpstore

A lightweight NAS management UI written in Go — built for Linux and FreeBSD, designed to stay out of the way of a vanilla system.

No container runtime, no database, no Node.js. Just a single compiled binary, some Ansible playbooks, and a handful of static files.

dumpstore **manages** ZFS and sharing (SMB, NFS, iSCSI, wsdd, and the local users and permissions they need) and owns the config of every service it manages. Everything else — identity, monitoring, UPS, notifications — it only **integrates** with.

> **AI disclosure:** dumpstore is developed with heavy use of AI coding assistants, mainly [Claude Code](https://claude.com/claude-code). Most commits are AI-assisted — they carry a `Co-Authored-By: Claude` trailer. Every change is merged by the maintainer and has to pass CI (build, unit tests, CodeQL, OpenAPI lint); the Linux and FreeBSD VM integration suites run nightly and on every PR that touches backend code. AI-written code can still contain subtle mistakes, and dumpstore runs as root and rewrites system configuration: read the code, try it on a non-critical machine first, and report problems through the issue tracker or [SECURITY.md](https://github.com/langerma/dumpstore/blob/main/SECURITY.md). Provided as is — see [LICENSE](https://github.com/langerma/dumpstore/blob/main/LICENSE).

## Features

**Pools & disks**
- Pool overview with health, usage, fragmentation, dedup ratio, vdev tree, live I/O statistics, and S.M.A.R.T. health per drive
- Create, import, and export pools; add data vdevs, cache, log, and spare devices
- Replace, offline, and online devices with resilver progress
- Start/cancel scrubs and schedule them per pool (cron) on dumpstore's own scheduler; the OS's scrub job is shown, never edited, and on Debian/Ubuntu a scheduled pool is excluded from it so it isn't scrubbed twice

**Datasets & snapshots**
- Per-pool dataset browser with a detail drawer for inline property editing, sharing, permissions (ACLs and the mountpoint's owner), and snapshots
- Create, rename, and destroy datasets and volumes; per-user/group space usage and quotas; `zfs rewrite` as a background job
- Snapshot create, clone, diff, and (batch) delete
- Native auto-snapshot scheduling for `com.sun:auto-snapshot*`, with takeover from / release back to the OS daemon, and buckets set to `true` for zfs-auto-snapshot keep working with its default keep counts

**Replication & jobs**
- One-shot `zfs send | zfs recv` to a local pool or over SSH, incremental and `--raw`
- Cron-scheduled replication (standard 5-field syntax with Vixie cron day semantics) with holds, incremental selection, and retention pruning on source and destination — one run at a time per task, recursive tasks prune child snapshots together with the parent, a failed run removes its own snapshot instead of leaving it on the source, and an unreachable target or hung command fails the run instead of blocking the task
- Long-running work runs as cancellable background jobs whose records survive restarts (written atomically, even under concurrent updates); cancel reaches every process of a send/receive pipeline, also after `zfs send` has exited; shutdown terminates every running job (no orphaned transfers on FreeBSD either), and a job that completed on its own keeps its success status even if a cancel races it

**Sharing**
- NFS via the ZFS `sharenfs` property
- SMB usershares, Samba users, `[homes]`, and Time Machine shares — dumpstore owns `smb.conf`; every write is checked with `testparm` first and rolled back if Samba won't reload with it
- Windows network discovery via wsdd, kept in sync with Samba's workgroup
- iSCSI targets for zvols (`targetcli`/LIO on Linux, `ctld` on FreeBSD — dumpstore owns `/etc/ctl.conf`) with CHAP and initiator ACLs
- Start, stop, enable, and disable Samba, NFS, iSCSI, and wsdd from the Services tab
- Datasets still referenced by a share, iSCSI target, or replication task can't be destroyed, renamed, or re-mounted — the UI lists what blocks it

**Users & permissions**
- Local users (including SSH keys and Samba password sync) and groups; key files in users' homes are edited safely as root (symlinked or hard-linked files are refused), chown/ACL changes refuse unmounted datasets and symlinked mountpoints, and an edit that doesn't touch supplementary groups leaves them unchanged
- POSIX and NFSv4 ACLs (NFSv4 on FreeBSD), dataset owner/group

**Operations**
- Session login with argon2id, connection timeouts, a 1 MiB request body cap, cross-site write protection, per-client limits and `Secure` cookies behind a trusted proxy, credential changes that need the current password and end every session, no auth bypass through encoded `..` paths, reverse-proxy delegation (`X-Remote-User`), TLS with self-signed, existing, or ACME certificates (all settings, ACME included, saved to `dumpstore.conf` as one locked write)
- Live UI updates over Server-Sent Events, with REST polling as soon as the stream drops (the header badge shows *live* or *polling*); every write streams its own progress to the tab that started it, and its result survives a dropped connection (operation IDs)
- Prometheus `/metrics` and optional OpenTelemetry export (traces, logs, metrics)
- Per-request `req_id` log correlation and an audit line for every mutating operation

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

- [[Installation]] — requirements, install options, authentication, TLS/HTTPS, command-line flags, service configuration, versioning
- [[Observability]] — Prometheus metrics reference, OpenTelemetry setup (traces, logs, metrics), log and audit format
- [[Architecture]] — execution lanes, service ownership, frontend, observability internals, project layout, testing
- [[API Reference]] — every endpoint with request/response examples, and the SSE event stream
- [[Screenshots]] — every tab and dialog
