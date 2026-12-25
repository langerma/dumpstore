# Installation

## Requirements

|                        | Linux                                                     | FreeBSD                                      |
|------------------------|-----------------------------------------------------------|----------------------------------------------|
| ZFS                    | `zfsutils-linux` or equivalent                            | built-in                                     |
| Ansible                | `ansible` package (Python 3)                              | `py311-ansible` or equivalent                |
| Service manager        | systemd                                                   | rc.d (via `daemon(8)`)                       |
| S.M.A.R.T. (optional)  | `smartmontools`                                           | `smartmontools` pkg                          |
| POSIX ACLs (optional)  | `acl` (`getfacl`/`setfacl`)                               | n/a — ZFS on FreeBSD uses NFSv4 ACLs         |
| NFSv4 ACLs (optional)  | `nfs4-acl-tools` (`nfs4_getfacl`/`nfs4_setfacl`)          | base system (`getfacl`/`setfacl`)            |
| NFS sharing (optional) | `nfs-kernel-server` (Debian) or `nfs-utils` (RHEL/Fedora) | base system                                  |
| SMB sharing (optional) | `samba` (`smbd`, `net`, `pdbedit`); Time Machine shares need the `fruit`/`catia`/`streams_xattr` VFS modules — `samba-vfs-modules` on Debian/Ubuntu (installed by default as a recommendation of `samba`, missing with `--no-install-recommends`), part of `samba` on RHEL/Fedora | `samba` pkg (the port builds its VFS modules in; no separate package) |
| Windows discovery (optional) | `wsdd-server` (Debian/Ubuntu — the `wsdd` package alone has no service), `wsdd` elsewhere | `py3*-wsdd` pkg |
| iSCSI (optional)       | `targetcli-fb` (`targetcli`)                              | built-in `ctld`                              |
| HTTPS (optional)       | a reverse proxy in front: `caddy`, `nginx` or `haproxy` (see [HTTPS via a reverse proxy](#https-via-a-reverse-proxy)) | same (`caddy`, `nginx`, `haproxy` pkgs) |
| Build                  | Go 1.26+                                                  | Go 1.26+                                     |

ZFS and Ansible are the hard runtime requirements — the server checks for `zfs`, `zpool`, and `ansible-playbook` in PATH at startup and refuses to start with a clear error if any is missing. Go is only needed to build (`make install` installs it if absent). On FreeBSD, the System tab warns when the ZFS kernel module is not loaded even though the userland tools are installed. The Installed Software card on the System tab shows which optional tools are present and which feature each one unlocks; dialogs for a feature whose tool is missing show an error. To export telemetry to an OTLP collector, see [Observability](#observability).

### Optional packages

Install only what you need:

```bash
# Debian/Ubuntu — POSIX ACLs
apt install acl

# Debian/Ubuntu — NFS sharing
apt install nfs-kernel-server
systemctl enable --now nfs-server

# Debian/Ubuntu — NFSv4 ACLs
apt install nfs4-acl-tools

# Debian/Ubuntu — SMB sharing (+ Windows network discovery)
apt install samba wsdd-server

# RHEL/Fedora — NFS sharing
dnf install nfs-utils
systemctl enable --now nfs-server

# RHEL/Fedora — ACLs
dnf install acl nfs4-acl-tools

# Debian/Ubuntu — iSCSI targets
apt install targetcli-fb

# RHEL/Fedora — iSCSI targets
dnf install targetcli

# FreeBSD — iSCSI targets: ctld is built-in. Nothing to install; the iSCSI
# dialog's "Initialize ctld" (POST /api/v1/iscsi/init) takes over /etc/ctl.conf
# (backup: /etc/ctl.conf.pre-dumpstore), enables ctld, and starts it.

# FreeBSD — Windows network discovery
pkg install -g 'py3*-wsdd'

# HTTPS: a reverse proxy in front of dumpstore — pick one (see "HTTPS via a reverse proxy")
apt install caddy     # Debian/Ubuntu (universe); or nginx, haproxy
pkg install caddy     # FreeBSD; or nginx, haproxy
```

After installing Samba, click **Initialize Samba** in the SMB section of the Users & Groups tab. dumpstore backs up any existing config (`smb.conf` / `smb4.conf`) to `<file>.pre-dumpstore` and renders its own; SMB shares, home shares, and Time Machine targets are disabled until then. If wsdd is installed later, use **Manage** in the Windows Discovery section so its workgroup follows Samba's.

---

## Install from packages

Every GitHub Release ships `.deb` and `.rpm` packages for amd64 and arm64 alongside the tarballs, built by `make packages` (#142) from the same per-target trees as the tarballs. This is the fastest route on Linux: no Go, no build, and apt/dnf resolve the dependencies — `ansible` and `python3` as hard dependencies, ZFS only as a recommendation (`zfsutils-linux` for deb, `zfs` for rpm) so the package stays installable where OpenZFS comes from outside the distro repo; skip it with `apt install --no-install-recommends` / `dnf --setopt=install_weak_deps=False install` if you manage the ZFS packages yourself.

```bash
# Debian / Ubuntu — use dumpstore_<version>_arm64.deb on arm64
sudo apt install ./dumpstore_0.3.0_amd64.deb

# RHEL / Fedora / openSUSE
sudo dnf install ./dumpstore-0.3.0-1.x86_64.rpm
```

The package installs under `/usr/lib/dumpstore/` (FHS — deliberately not `/usr/local`), the unit at `/lib/systemd/system/dumpstore.service` (deb) or `/usr/lib/systemd/system/dumpstore.service` (rpm), and an **empty, owned `/etc/dumpstore`** (`0700`). dumpstore.conf is never a package conffile: the config is created at runtime by `--set-password` and survives package upgrades and removals.

The package does **not** enable or start the service — there is no config until the admin password is set:

```bash
sudo /usr/lib/dumpstore/dumpstore --set-password --config /etc/dumpstore/dumpstore.conf
sudo systemctl enable --now dumpstore
```

To upgrade, install the new package file; if the service is enabled, it is restarted as part of the upgrade. To remove it:

```bash
sudo apt remove dumpstore     # config and state stay
sudo apt purge dumpstore      # additionally deletes /etc/dumpstore (password hash, settings)
sudo dnf remove dumpstore     # rpm: /etc/dumpstore stays
```

`/var/lib/dumpstore`, rendered Samba/ctld configs and the `.pre-dumpstore` backups survive removal and purge in every case — release a running auto-snapshot takeover first, and see [Uninstall](#uninstall) for what is left behind and why.

---

## Install script (from source)

Clone the repository and run `install.sh` as root. It is a thin wrapper around `make install`, which builds the binary, installs everything to `/usr/local/lib/dumpstore/`, **prompts for an admin password**, and registers the service. If Go or Ansible is missing, it installs them first: Go to `/usr/local/go`, Ansible only with apt (Debian/Ubuntu) or on FreeBSD; on other distributions install Ansible beforehand.

```bash
git clone https://github.com/langerma/dumpstore.git
cd dumpstore
sudo ./install.sh
```

To remove it, see [Uninstall](#uninstall).

---

## Using make

```bash
# Optional: tag a release (omitting gives "dev" as version)
git tag v0.1.0

make build
sudo make install
```

`make install` detects the OS automatically and registers the appropriate service. The service will be available at `http://localhost:8080`.

---

## Authentication

dumpstore uses session-based login. The password is stored as an argon2id hash (PHC string format) in `/etc/dumpstore/dumpstore.conf` (Linux) or `/usr/local/etc/dumpstore/dumpstore.conf` (FreeBSD).

### Set or reset the password

```bash
# Linux
sudo /usr/local/lib/dumpstore/dumpstore --set-password --config /etc/dumpstore/dumpstore.conf
sudo systemctl restart dumpstore
# FreeBSD
sudo /usr/local/lib/dumpstore/dumpstore --set-password --config /usr/local/etc/dumpstore/dumpstore.conf
sudo service dumpstore restart
```

The prompt reads from `/dev/tty` so it works correctly even when stdin is piped.

### No password configured

If the config file is missing or has no `password_hash`, the service starts but **binds to loopback only** (`127.0.0.1:8080`) and logs a warning. Run `--set-password` and restart to enable public binding.

### Config file reference

`/etc/dumpstore/dumpstore.conf` (Linux) / `/usr/local/etc/dumpstore/dumpstore.conf` (FreeBSD), mode `0600`. dumpstore owns the file: every change from the UI (password, username) rewrites it whole from the running config, so keys it doesn't know are dropped and hand edits only take effect after a restart (#227).

```json
{
  "username": "admin",
  "password_hash": "$argon2id$v=19$m=65536,t=3,p=4$...",
  "session_ttl": "24h",
  "trusted_proxies": [],
  "remote_user_proxies": [],
  "unprotected_paths": ["/metrics"]
}
```

| Field | Default | Description |
|---|---|---|
| `username` | `admin` | Login username |
| `password_hash` | — | argon2id hash; set via `--set-password` (bcrypt hashes from before v0.1.13 are rejected — reset them) |
| `session_ttl` | `24h` | How long a session cookie stays valid |
| `trusted_proxies` | `[]` | CIDRs whose `X-Forwarded-For` (login rate limit per client) and `X-Forwarded-Proto` (`Secure` cookie) headers are trusted (#280). Grants no login (#336) |
| `remote_user_proxies` | `[]` | CIDRs whose `X-Remote-User` header is accepted as the logged-in user, without a password (#336). Only for a proxy that logs users in; see [Reverse proxy delegation](#reverse-proxy-delegation) |
| `unprotected_paths` | `["/metrics"]` | Paths that bypass auth (prefix match; requests with `.`/`..` segments, even percent-encoded, are refused). `/metrics` reveals the exact version via `dumpstore_build_info`; set `[]` to require auth (#280) — only a missing key gets the default (#227) |

Files from before #190 may still contain `tls_*` and `acme_*` keys: they are ignored with a warning and dropped at the next settings change (see [Upgrading from a version with built-in TLS](#upgrading-from-a-version-with-built-in-tls)).

### Reverse proxy delegation

For a proxy that logs users in itself (SSO with Authelia, oauth2-proxy, HTTP Basic in nginx or Caddy). A proxy that only provides HTTPS doesn't need this; see [HTTPS via a reverse proxy](#https-via-a-reverse-proxy).

1. Add the proxy's CIDR to `remote_user_proxies` (a single address needs `/32` or `/128`). This is separate from `trusted_proxies`, which covers only the forwarding headers; set both to get both
2. Configure your proxy to set `X-Remote-User: <username>` after SSO authentication
3. dumpstore will accept that header as the authenticated identity — no password login required from those IPs. Every address in the list can act as any user with full access, so list only the proxy, and have it remove an `X-Remote-User` sent by the client

> **Upgrading:** up to v0.4.0, `trusted_proxies` also enabled `X-Remote-User`. If your proxy logs users in, add its CIDR to `remote_user_proxies` as well, or dumpstore asks for its own password again. It logs a warning at startup while `trusted_proxies` is set and `remote_user_proxies` isn't; set `remote_user_proxies` to `[]` if you don't use `X-Remote-User`.

> **Same-host proxy caveat.** With a proxy that logs users in on the dumpstore host, `remote_user_proxies` has to contain `127.0.0.1/32` — and then **every local user or process** that can reach `127.0.0.1:8080` can send `X-Remote-User` and use the full API (dumpstore runs as root). Only use this on hosts without untrusted local users, or run the proxy on another host. Trust scoped to a permission-restricted unix socket is planned in [#212](https://github.com/langerma/dumpstore/issues/212).

### Reverse proxy: keep `%2F` encoded

API paths carry dataset, snapshot and device names as **one percent-encoded path segment**: `tank/data` travels as `tank%2Fdata`, as in `GET /api/v1/datasets/tank%2Fdata/acl`. The proxy must forward the path **without decoding `%2F`**. If it decodes it, those requests reach dumpstore as `/datasets/tank/data/acl` and return `404`.

Checked against dumpstore on Ubuntu 24.04 (`GET /api/v1/datasets/tank%2Fdata/properties` through the proxy):

| Proxy | Works | Does not work |
|-------|-------|---------------|
| nginx 1.24 | `proxy_pass http://127.0.0.1:8080;` (no URI part) | `proxy_pass http://127.0.0.1:8080/;`: a URI part, even a lone `/`, makes nginx normalise the path and decode `%2F` |
| Caddy 2.6 | `reverse_proxy 127.0.0.1:8080`, also inside `handle_path /prefix/*` | — |
| Traefik 3.7 | default entryPoint settings | Traefik v3.6.4 to v3.6.6 rejected encoded slashes with `400` by default, per Traefik's v3 migration guide (not tested). On those versions set `entryPoints.<name>.http.encodedCharacters.allowEncodedSlash=true`; it is the default since v3.6.7 |

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;   # no trailing slash, no path
    proxy_set_header X-Remote-User $remote_user;   # only with remote_user_proxies set
    # With trusted_proxies set: per-client login rate limit and a Secure
    # session cookie when the proxy terminates TLS (#280).
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

### Change password or username in the UI

Go to **Users & Groups → Authentication** and use the Change Password or Change Username dialogs. Both ask for the current password, go through Ansible and show the operation log, and both end every session, yours included: you sign in again with the new credentials.

---

## HTTPS via a reverse proxy

dumpstore serves **plain HTTP** on `-addr` (default `:8080`). It has no built-in TLS: HTTPS comes from a reverse proxy in front of it, which also owns the certificate (#190). Any proxy works; below are minimal setups for Caddy, nginx and HAProxy, each checked on the Ubuntu 24.04 dev VM (login, `%2F` paths, the live-update stream, a spoofed `X-Remote-User` refused).

**On the dumpstore side:**

- With the proxy on the same host, bind dumpstore to loopback so plain HTTP never reaches the network: `-addr 127.0.0.1:8080` (see [Service configuration](#service-configuration)). With the proxy on another host, firewall port 8080 so only the proxy reaches it.
- Optional: add the proxy's address to `trusted_proxies` in `dumpstore.conf`. dumpstore then marks the session cookie `Secure` (from `X-Forwarded-Proto`) and rate-limits logins per client (from `X-Forwarded-For`) instead of per proxy (#280). This grants no login, so `127.0.0.1/32` is fine for a proxy on the same host (#336). Set `remote_user_proxies` to `[]` too, which says that the proxy doesn't log users in and silences the startup warning.

**What the proxy must do:** forward the path without decoding `%2F` ([details](#reverse-proxy-keep-2f-encoded)), keep the live-update stream (`/api/v1/events`, Server-Sent Events) open and unbuffered, and remove a client's `X-Remote-User`. dumpstore ignores that header unless the proxy is in `remote_user_proxies`; removing it anyway, as every snippet below does, keeps the setup safe if that changes.

### Caddy

Caddy gets and renews a certificate by itself: from Let's Encrypt for a public name, or from its own local CA with `tls internal` for a LAN-only box. It sets `X-Forwarded-For` / `X-Forwarded-Proto` and streams Server-Sent Events without extra settings.

```caddy
nas.example.com {
	# tls internal    # LAN-only name: Caddy's own CA instead of Let's Encrypt
	reverse_proxy 127.0.0.1:8080 {
		header_up -X-Remote-User
	}
}
```

### nginx

The certificate comes from elsewhere (certbot, acme.sh, your own CA). `proxy_pass` must have no path, not even a trailing `/`, or nginx decodes `%2F`.

```nginx
server {
    listen 443 ssl;
    server_name nas.example.com;
    ssl_certificate     /etc/ssl/dumpstore/fullchain.pem;
    ssl_certificate_key /etc/ssl/dumpstore/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8080;            # no trailing slash, no path
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Remote-User "";           # never pass a client's header on
        proxy_buffering off;                         # live updates (Server-Sent Events)
        proxy_read_timeout 1h;
    }
}
```

### HAProxy

The certificate and its key go into one PEM file. `timeout server` must outlast the live-update stream.

```haproxy
frontend https
    mode http
    bind :443 ssl crt /etc/haproxy/certs/nas.pem
    option forwardfor
    http-request set-header X-Forwarded-Proto https
    http-request del-header X-Remote-User
    default_backend dumpstore

backend dumpstore
    mode http
    timeout server 1h
    server dumpstore 127.0.0.1:8080
```

These are minimal, not hardened, setups. Tested reference setups with SSO in front are planned in [#212](https://github.com/langerma/dumpstore/issues/212).

### Upgrading from a version with built-in TLS

Releases before #190 could serve HTTPS themselves (`--tls`, a self-signed or existing certificate, Let's Encrypt via lego). Those are gone:

- `--tls`, `--tls-port` and `--http-port` are still accepted, so an existing unit file or `dumpstore_args` keeps working, but they are ignored: dumpstore logs a warning and serves plain HTTP on `-addr`. Remove them, and put a proxy in front.
- `tls_*` and `acme_*` keys in `dumpstore.conf` are ignored with a warning and dropped at the next settings change. Certificates under `<config dir>/tls` are left in place; point the proxy at them or delete them.
---

## Run without installing

```bash
go build -o dumpstore .
sudo ./dumpstore -addr :8080 -dir .
```

`-dir` must point to the directory that contains `playbooks/` and `static/`. It defaults to the directory of the executable.

### Command-line flags

| Flag | Default | Description |
|---|---|---|
| `-addr` | `:8080` | Listen address (plain HTTP; HTTPS comes from a [reverse proxy](#https-via-a-reverse-proxy)). Forced to `127.0.0.1:8080` while no password is configured |
| `-dir` | executable's directory | Base directory containing `playbooks/` and `static/` |
| `-config` | `/etc/dumpstore/dumpstore.conf` (Linux), `/usr/local/etc/dumpstore/dumpstore.conf` (FreeBSD) | Config file (authentication) |
| `-state-dir` | `/var/lib/dumpstore` (Linux), `/var/db/dumpstore` (FreeBSD) | Job records and replication tasks; `make dev` points it into the repo (`.cache/dev/state`) |
| `-set-password` | `false` | Prompt for a new admin password, write its hash to `-config`, and exit |
| `-tls`, `-tls-port`, `-http-port` | — | Removed with built-in TLS (#190): accepted so old unit files keep starting, ignored with a warning |
| `-debug` | `false` | Log at debug level |
| `-log-stdout` | `true` | Write logs to stdout (journald / log file); set `false` only when shipping logs via OTLP (see [Observability](#observability)) |
| `-version` | — | Print the version and exit |

---

## Service configuration

### Linux (systemd)

The unit file is installed to `/etc/systemd/system/dumpstore.service` by `make install` / `install.sh`, or to `/lib/systemd/system/dumpstore.service` when installed from a `.deb` (`/usr/lib/systemd/system/` for `.rpm`). In all cases customise via a drop-in rather than editing the file:

To change the listen address, override `ExecStart` in a drop-in:

```bash
sudo systemctl edit dumpstore
# add:
# [Service]
# ExecStart=
# ExecStart=/usr/local/lib/dumpstore/dumpstore -addr :9090
sudo systemctl daemon-reload && sudo systemctl restart dumpstore
```

### FreeBSD (rc.d)

The rc script is installed to `/usr/local/etc/rc.d/dumpstore`. To customise, add to `/etc/rc.conf`:

```
dumpstore_enable="YES"
dumpstore_addr=":9090"
dumpstore_dir="/usr/local/lib/dumpstore"
# optional: extra dumpstore flags (e.g. -debug, -log-stdout=false)
dumpstore_args="-debug"
# optional: OpenTelemetry export (no-op when unset)
dumpstore_env="OTEL_EXPORTER_OTLP_ENDPOINT=http://collector.example:4318"
```

`dumpstore_args` is appended to dumpstore's own arguments. `dumpstore_flags` would not work: rc.subr passes it to `daemon(8)`, not to dumpstore. Then restart: `service dumpstore restart`. Logs go to `/var/log/dumpstore.log` in the same format as previous releases; with OTLP enabled they are additionally exported with `trace_id` correlation.

---

## Observability

- **Prometheus** — `GET /metrics` is always on (and unauthenticated by default via `unprotected_paths`); point a scrape job at it.
- **OpenTelemetry** — set `OTEL_EXPORTER_OTLP_ENDPOINT` on the service to push traces, logs, and runtime metrics to an OTLP collector:

```bash
# Linux (systemd)
sudo systemctl edit dumpstore   # [Service] Environment=OTEL_EXPORTER_OTLP_ENDPOINT=http://alloy.example:4318
sudo systemctl restart dumpstore
# FreeBSD (rc.d)
sysrc dumpstore_env="OTEL_EXPORTER_OTLP_ENDPOINT=http://alloy.example:4318" && service dumpstore restart
```

- **Logs** — journald on Linux, `/var/log/dumpstore.log` on FreeBSD; every request line carries a `req_id`, every write an audit line.

The full metric list, all OTEL variables, span names, and the log/audit format are on the [[Observability]] page.

---

## Uninstall

If dumpstore took over auto-snapshots, **release** them first (Datasets tab banner, or `POST /api/v1/auto-snapshot/release`). Otherwise the OS's auto-snapshot cron entries stay disabled (`*.dumpstore-disabled`) or, on FreeBSD, the `zfs-periodic` switches stay `NO`.

```bash
sudo make uninstall
# or
sudo ./install.sh --uninstall
```

Installed from a package instead? `sudo apt remove dumpstore` / `sudo dnf remove dumpstore` stop and remove the service the same way — `apt purge` also deletes `/etc/dumpstore` — and leave everything below in place as well (see [Install from packages](#install-from-packages)).

This stops and removes the service and `/usr/local/lib/dumpstore`. It deliberately leaves:

| What | Linux | FreeBSD |
|------|-------|---------|
| Config: admin password hash and settings, usershares | `/etc/dumpstore/` | `/usr/local/etc/dumpstore/` |
| State: job records, replication tasks, auto-snapshot takeover records | `/var/lib/dumpstore/` | `/var/db/dumpstore/` |
| Rendered service configs, still used by Samba/wsdd/ctld | `/etc/samba/smb.conf`, `/etc/default/wsdd` | `/usr/local/etc/smb4.conf`, `/etc/ctl.conf` |
| The originals from before *Initialize* | `smb.conf.pre-dumpstore` | `smb4.conf.pre-dumpstore`, `ctl.conf.pre-dumpstore` |

Shares, iSCSI targets, users and ZFS properties keep working without dumpstore. To go back to the configs from before dumpstore, restore the `.pre-dumpstore` files and reload the services. To remove everything, delete the config and state directories as well.

---

## Versioning

Releases are tagged with semver (`v0.1.0`, `v0.2.0`, …). Besides the source-tree tarballs, every release attaches `.deb` and `.rpm` packages for Linux amd64 and arm64 ([Install from packages](#install-from-packages)); the package version drops the leading `v` and turns a pre-release suffix into `~` (`v1.2.3-rc1` → `1.2.3~rc1`). The version is injected at build time via ldflags:

```
v0.1.0                 ← exact tag
v0.1.0-3-gabcdef       ← 3 commits after tag
v0.1.0-3-gabcdef-dirty ← uncommitted changes present
dev                    ← built outside git
```

The version appears in:
- `./dumpstore -version`
- `GET /api/v1/system/info` → `app_version` field
- `GET /metrics` → `dumpstore_build_info{version="..."}` label
- UI version badge
