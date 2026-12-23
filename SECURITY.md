# Security Notes

dumpstore is designed for **trusted, private networks** (home lab, local LAN). It has built-in session-based authentication and runs as root. The notes below describe known risks and the recommended mitigations.

---

## Authentication

dumpstore requires a password to access the UI and API. The password is hashed with argon2id (3 passes, 64 MiB, 4 threads; PHC string format) and stored in `/etc/dumpstore/dumpstore.conf` (Linux) or `/usr/local/etc/dumpstore/dumpstore.conf` (FreeBSD) (mode `0600`). Session tokens are 32 bytes from `crypto/rand` (256-bit entropy), stored in memory, and expire after a configurable TTL (default 24 h). Because they live only in memory, a restart of the service ends every session. That is deliberate (#317): restarting dumpstore is a simple way to revoke all sessions at once, and no token, hashed or not, is ever written to disk.

Failed login attempts are rate-limited to 10 per IP per 60 seconds; a successful login resets the IP's counter. A blocked browser is redirected to the login page with an error, an API client (`Accept: application/json`) gets `429` with `Retry-After`.

**Set or reset the password:**

```bash
# Linux
sudo /usr/local/lib/dumpstore/dumpstore --set-password --config /etc/dumpstore/dumpstore.conf
sudo systemctl restart dumpstore

# FreeBSD
sudo /usr/local/lib/dumpstore/dumpstore --set-password --config /usr/local/etc/dumpstore/dumpstore.conf
sudo service dumpstore restart
```

If no password is configured the service binds to `127.0.0.1` only and logs a warning.

Every listener (HTTP, HTTPS and the HTTP→HTTPS redirect) limits how long a client may take to send its request headers (10 s) and how long an idle keep-alive connection stays open (120 s), so a slow client can't hold connections open indefinitely before logging in. JSON request bodies are capped at 1 MiB (`413` above that) (#280).

---

## TLS / plaintext credentials

dumpstore does **not** enforce HTTPS at the application layer. The session cookie and several API endpoints accept passwords in the request body:

- `POST /auth/login` — admin password
- `PUT /api/v1/auth/password` — admin password change
- `POST /api/v1/users` — Unix user password
- `PUT /api/v1/users/{name}` — Unix user password change
- `PUT /api/v1/smb/users/{name}` — Samba password
- `POST /api/v1/iscsi/targets` — iSCSI CHAP secret (`chap_password`)

Without TLS these credentials travel in plaintext.

**Recommended mitigations (pick one):**

1. **Reverse proxy with TLS termination** — put dumpstore behind nginx, Caddy, or Traefik and only expose the proxy over HTTPS. The proxy handles certificate management; dumpstore stays on `127.0.0.1`.
2. **SSH tunnel** — `ssh -L 8080:localhost:8080 nas-host` and access via `http://localhost:8080`. No certificate required.
3. **VPN** — restrict access to a WireGuard or OpenVPN network you already trust.
4. **Built-in TLS** — start dumpstore with `--tls` and set `tls_cert_path` / `tls_key_path` in the config file (self-signed generation, an existing certificate, or ACME via `lego` from the UI). HTTPS listens on `--tls-port` (443) and `--http-port` (80) redirects to it. The certificate is loaded at startup, so restart after changing it. See the wiki's Installation page.

The redirect on port 80 keeps the request's `Host` only when the certificate covers that name or address, or when it is the address the request arrived on. Anything else is redirected to that local address instead, so a forged `Host` header can't turn the redirect into a pointer to another site (#280).

---

## Values passed to Ansible

Configuration writes run `ansible-playbook` as root. Their values (passwords included) are written to a temporary vars file readable only by root (mode `0600`, removed when the playbook finishes) and passed as `--extra-vars @<file>`, so they don't appear in process arguments that other local users can read with `ps`. The file is tagged `!unsafe`, so Ansible never evaluates `{{ … }}` or `{% … %}` in a value (#214).

Some tools take a secret as a command, not a flag: on Linux, iSCSI CHAP is set with `targetcli`'s `set auth … password=<secret>`. That command is piped to `targetcli` on stdin, never put on its argv (#218), the same way passwords reach `chpasswd`, `pw` and `smbpasswd`.

Every playbook task that handles a secret runs with `no_log: true`. Otherwise Ansible's result for the task (module arguments including stdin, output, error text) could carry the secret into the op-log, the live SSE stream, `GET /api/v1/operations/{id}` and the journal (#272). A unit test (`TestSecretTasksHaveNoLog`) fails the build when a task templates a password or secret variable without it.

## Files inside users' home directories

dumpstore runs as root but edits each user's `~/.ssh/authorized_keys`, which lives in a directory the user controls. These writes are done in Go, confined to the home directory, and the file is replaced atomically (temp file + rename), never written through an existing name. A `~/.ssh` or `authorized_keys` that is a symlink, a hard link, not a regular file or directory, or not owned by the user is refused (`409`), so a local user can't redirect a root write or read to another file (#215, #216).

## Cross-site requests

The session cookie is `SameSite=Strict`, but that protects only that cookie. Behind an authenticating proxy (`trusted_proxies`) the browser attaches the proxy's own credentials (HTTP Basic, an SSO cookie) to cross-site requests, and a sibling app on another port or subdomain is *same-site*, so even the Strict cookie goes along. So every state-changing request is also checked (#219):

- Browser writes (`POST`, `PUT`, `PATCH`, `DELETE`, the login form included) are refused with `403` unless the browser marks them same-origin (`Sec-Fetch-Site`, sent by all browsers since 2023; older ones fall back to comparing `Origin` with `Host`). This is Go's `net/http.CrossOriginProtection`. Behind a reverse proxy it works unchanged: the browser computes `Sec-Fetch-Site` from the page and request URLs.
- JSON bodies must be sent as `Content-Type: application/json` (`415` otherwise), which a cross-site page can't do without a CORS preflight that dumpstore never answers.
- Non-browser clients (curl, scripts) send neither header and are unaffected.

## chown and ACL changes

`PUT /api/v1/datasets/{name}/owner` and the ACL entry routes run `chown`/`setfacl` as root on a dataset's mountpoint. They refuse (`409`) when the dataset isn't mounted, or when the mountpoint path is a symlink or not a directory: an unmounted dataset's mountpoint is a path in the parent dataset, and a local user who owns that parent could replace it with a symlink to any file (#220).

## Moving home directories

`PUT /api/v1/users/{name}` with `move_home` copies the old home into the new one and deletes the old one as root, with the old path taken from `/etc/passwd`. Before anything changes, the playbook refuses old homes that are `/` or top-level, symlinks, mountpoints (ZFS datasets included), non-normalised paths, or that contain the new home. The copy and the removal run without a shell, and the removal doesn't follow symlinks inside the tree (#229).

## Rendered config values

Every value written into the dumpstore-owned `smb.conf` is validated twice: per field in the API handler (`400`), and again for control characters and backslashes before the file is rendered, so a newline can't add parameters or sections such as `root preexec` (#217).

---

## Reverse proxy delegation

If you run dumpstore behind an authenticating proxy (nginx, Caddy, Authelia, etc.) you can configure the proxy's CIDR in `trusted_proxies` and have the proxy set `X-Remote-User`. dumpstore will accept that header as the authenticated identity from those IPs, bypassing the password login.

From the same addresses dumpstore also honours `X-Forwarded-For` and `X-Forwarded-Proto` (#280). The login rate limit then counts per client: the rightmost `X-Forwarded-For` entry that isn't itself a trusted proxy, IPv6 clients per /64, so one client can't lock everyone out and a client can't pick its own address by sending the header. The session cookie is marked `Secure` when the proxy reports `X-Forwarded-Proto: https`. From any other address these headers are ignored.

**Never** configure `trusted_proxies` to include IPs you do not fully control — any host in that range can impersonate any username.

**Same-host proxy caveat:** with the proxy on the dumpstore host, `trusted_proxies` has to contain `127.0.0.1/32`, and then **every local user or process** that can reach `127.0.0.1:8080` can send `X-Remote-User` and use the full API as root. Only do this on hosts without untrusted local users, or run the proxy on another host. Trust scoped to a permission-restricted unix socket is planned in [#212](https://github.com/langerma/dumpstore/issues/212).

---

## General advice

- Use a reverse proxy with TLS so the session cookie and passwords are encrypted in transit.
- The service runs as root (required for ZFS). Treat it with the same access controls you would apply to a root shell.
- Firewall the port at the OS level if a proxy is not in use.
- `GET /metrics` needs no login by default (`unprotected_paths: ["/metrics"]`) so Prometheus can scrape it. It exposes request counts, Go runtime figures and the exact dumpstore version (`dumpstore_build_info`), no data or names from your pools. To require authentication, set `"unprotected_paths": []` in `dumpstore.conf` and let the scraper log in or go through an authenticating proxy (#280).
