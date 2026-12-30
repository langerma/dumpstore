<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="images/dumpstore-blue-dark-lockup.svg">
    <img src="images/dumpstore-blue-light-lockup.svg" width="480" alt="dumpstore" style="display:block;margin:0 auto;">
  </picture>
</div>

<p align="center">A lightweight NAS management UI written in Go — built for Linux and FreeBSD, designed to stay out of the way of a vanilla system.</p>

> **Pre-1.0 notice:** dumpstore is under active development. Until v1.0, any release may introduce breaking changes to the API, config format, or behaviour. Use in production at your own risk.

> **AI disclosure:** dumpstore is developed with heavy use of AI coding assistants, mainly [Claude Code](https://claude.com/claude-code). Most commits are AI-assisted — they carry a `Co-Authored-By: Claude` trailer. Every change is merged by the maintainer and has to pass CI (build, unit tests, CodeQL, OpenAPI lint); the Linux and FreeBSD VM integration suites run nightly and on every PR that touches backend code. AI-written code can still contain subtle mistakes, and dumpstore runs as root and rewrites system configuration: read the code, try it on a non-critical machine first, and report problems through the issue tracker or [SECURITY.md](SECURITY.md). Provided as is — see [LICENSE](LICENSE).

## Why this exists

I run a [Kobol Helios64](https://wiki.kobol.io/helios64/intro/) as my home NAS — a five-bay ARM board that deserves better than the software ecosystem currently offers it. The storage UIs I tried were too heavy, too opinionated about the underlying distribution, or unmaintained. I wanted to manage my ZFS pools from a browser on a machine that stays as close to a vanilla Linux or FreeBSD install as possible: no container runtime, no database, no Node.js — a single compiled binary, some Ansible playbooks, and a handful of static files.

dumpstore **manages** ZFS and sharing — SMB, NFS, iSCSI, wsdd, and the local users and permissions they need. Where it manages a service it owns that service's config completely: the file is rendered from a template on every write, never patched. Everything else — identity servers, monitoring stacks, UPS daemons, notifications — it only **integrates** with: where a mature tool already owns a domain, dumpstore reads, displays, and links out instead of rebuilding it.

If you run a Helios64, an old server, or any ZFS box where you care about what is actually installed on it, this might be the tool for you.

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
- Versioned HTTP API under `/api/v1` with an OpenAPI 3.2.1 spec generated from the code ([`api/openapi.json`](api/openapi.json))

See [FEATURES.md](FEATURES.md) for the full list with versions, and for what is planned.

## Screenshots

<table>
<tr>
<td><img src="screenshots/sysinfo.png" width="420" alt="System, installed software, network, and pools"></td>
<td><img src="screenshots/datasets.png" width="420" alt="Dataset browser"></td>
</tr>
<tr>
<td><img src="screenshots/dataset-drawer.png" width="420" alt="Dataset detail drawer"></td>
<td><img src="screenshots/snapshots.png" width="420" alt="Snapshots grouped by dataset"></td>
</tr>
<tr>
<td><img src="screenshots/snapshot-diff.png" width="420" alt="Snapshot diff"></td>
<td><img src="screenshots/acl.png" width="420" alt="POSIX ACL editor"></td>
</tr>
<tr>
<td><img src="screenshots/users-groups.png" width="420" alt="Users, groups, Samba, and Windows discovery"></td>
<td><img src="screenshots/services.png" width="420" alt="Services"></td>
</tr>
<tr>
<td><img src="screenshots/replication.png" width="420" alt="Scheduled replication tasks"></td>
<td><img src="screenshots/jobs.png" width="420" alt="Background jobs"></td>
</tr>
</table>

More — every dialog and panel — on the [Screenshots](https://github.com/langerma/dumpstore/wiki/Screenshots) wiki page.

## Quick start

**On Linux, without building:** download the `.deb` (Debian/Ubuntu) or `.rpm` (RHEL/Fedora/openSUSE) for your arch from the [latest release](https://github.com/langerma/dumpstore/releases/latest) — apt/dnf resolve the Ansible and ZFS dependencies — then set a password and start it:

```bash
sudo apt install ./dumpstore_<version>_amd64.deb
sudo /usr/lib/dumpstore/dumpstore --set-password --config /etc/dumpstore/dumpstore.conf
sudo systemctl enable --now dumpstore
```

Or install from source. On the NAS, as root:

```bash
git clone https://github.com/langerma/dumpstore.git
cd dumpstore
sudo ./install.sh
```

The installer builds the binary, installs to `/usr/local/lib/dumpstore/`, prompts for the admin password, and registers the systemd unit or rc.d script. If Go or Ansible is missing it installs them first: Go to `/usr/local/go`, Ansible only with apt (Debian/Ubuntu) or on FreeBSD; on other distributions install Ansible beforehand. Open `http://<host>:8080` and log in as `admin`.

Remove it again with `sudo ./install.sh --uninstall`. That removes the service and `/usr/local/lib/dumpstore`, but keeps the config and state directories and the Samba/ctld configs dumpstore rendered — see [Uninstall](https://github.com/langerma/dumpstore/wiki/Installation#uninstall).

## Requirements

- **Required:** ZFS and Ansible (Python 3). dumpstore checks for `zfs`, `zpool`, and `ansible-playbook` at startup and refuses to start without them. Building needs Go 1.26+.
- **Optional, per feature:** `smartmontools`, `samba`, an NFS server, `targetcli-fb`, `acl` / `nfs4-acl-tools`, `wsdd-server`, and a reverse proxy (`caddy`, `nginx` or `haproxy`) for HTTPS. The System tab's Installed Software card shows which are present and which feature each one unlocks.

Per-distro package names and commands are in [Installation](https://github.com/langerma/dumpstore/wiki/Installation); the same page covers installing the [release packages](https://github.com/langerma/dumpstore/wiki/Installation#install-from-packages).

## Security

dumpstore runs as root, because ZFS requires it. If no password is configured, it binds to `127.0.0.1` only. It serves plain HTTP: do not expose it on a public interface without a reverse proxy providing HTTPS in front of it — see [SECURITY.md](SECURITY.md) and the wiki's [HTTPS via a reverse proxy](https://github.com/langerma/dumpstore/wiki/Installation#https-via-a-reverse-proxy).

A playbook run succeeds or fails by `ansible-playbook`'s exit code (a tolerated `ignore_errors` failure shows as *ignored*, not as the error), and a timeout stops the whole process group, module children included (#273, #277). Every other command dumpstore runs has a deadline too, so a hung `zfs`, `ssh`, `systemctl` or rc.d script fails the request or task instead of blocking it (#276, #314); only long transfers (send/receive, rewrite) run without one, as cancellable background jobs. Values handed to the Ansible playbooks (passwords included) travel in a root-only temporary file, not on the command line, and are marked `!unsafe` so Ansible never evaluates them as templates (#214). Linux iSCSI CHAP credentials additionally travel through `targetcli`'s stdin, so no secret appears in any process's arguments (#218), and every task that handles a secret runs with `no_log`, so it never reaches the op-log, the live event stream or the journal (#272).

## Documentation

The [wiki](https://github.com/langerma/dumpstore/wiki) holds the details:

- [Installation](https://github.com/langerma/dumpstore/wiki/Installation) — requirements per distro, install options, authentication and the config file, reverse proxies, TLS/HTTPS, command-line flags, service configuration, versioning
- [Observability](https://github.com/langerma/dumpstore/wiki/Observability) — Prometheus metrics reference, OpenTelemetry setup (traces, logs, metrics), log and audit format
- [Architecture](https://github.com/langerma/dumpstore/wiki/Architecture) — the read/write execution lanes, service ownership model, frontend, observability internals, project layout, testing
- [API Reference](https://github.com/langerma/dumpstore/wiki/API-Reference) — an endpoint index generated from the route registry, behaviour notes and request/response examples per endpoint, and the SSE event stream; the full schema is the OpenAPI spec
- [Screenshots](https://github.com/langerma/dumpstore/wiki/Screenshots) — every tab and dialog, captured from the dev VM

## Development

```bash
make dev                 # run the UI against fake zfs/zpool/ansible stubs on 127.0.0.1:8090 (macOS, no ZFS or root needed; first run asks for a dev password)

make vm-linux-start      # Ubuntu 24.04 VM with ZFS via Lima, port 8080 (FreeBSD 15: vm-freebsd-*, port 8081 or VM_FREEBSD_PORT=…)
make vm-linux-deploy     # build and install the current tree in the VM (login admin / admin)
make test-integration    # end-to-end suite against the deployed VM
make screenshots         # regenerate screenshots/ from the VM with demo data (needs Chrome + Node)

make ci                  # every PR check from CI (except the .deb install test), locally and in parallel, with a pass/fail table
make ci-full             # … plus the Linux and FreeBSD VM integration suites, in parallel
make fmt                 # gofmt with the toolchain go.mod declares (CI checks it)
```

The VMs need [Lima](https://github.com/lima-vm/lima). See [tests/integration/README.md](tests/integration/README.md) for the integration suite.

Contributions are welcome — please read [CONTRIBUTING.md](CONTRIBUTING.md) first. Bug reports and feature requests go through the [issue tracker](https://github.com/langerma/dumpstore/issues). This project follows a [Code of Conduct](CODE_OF_CONDUCT.md).
