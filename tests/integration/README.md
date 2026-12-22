# Integration tests

End-to-end tests that drive a **deployed dumpstore instance** over HTTP and
verify real host state — ZFS pools/datasets, users and groups, Samba, ACLs,
iSCSI, TLS and service state — inside the Lima dev VM. No mocks: every write goes through the same
Ansible/jobs machinery production uses.

They are excluded from `go test ./...` by the `integration` build tag.

## Running locally

```sh
make vm-linux-start     # boot the Lima VM (first run: creates it + 3 scratch disks)
make vm-linux-deploy    # build + install dumpstore inside the VM
make test-integration   # run the suite from the host against http://localhost:8080
```

`make ci-full` runs the PR checks (`make ci`), then both VM suites in
parallel: `make ci-integration` (Linux) and `make ci-freebsd` — what CI
runs as `linux-vm` and `freebsd-vm`. Each starts its VM, verifies provisioning
(`make vm-linux-verify` / `make vm-freebsd-verify`), deploys, and runs the
suite with `DUMPSTORE_REQUIRE_TOOLS=1`. CI's `freebsd-vm` job runs
`make ci-freebsd` itself.

The suite logs in as `admin` / `admin` (the dev VM default) and uses
`limactl shell` for fixtures the API can't provide (writing files into
datasets, pre-cleaning stale state) and to verify results on the host
(`id`, `getfacl`, `stat`, `zfs holds`).

The Linux VM is provisioned with the share/ACL tooling the suite exercises
(`acl samba nfs-kernel-server targetcli-fb zfs-auto-snapshot`); the FreeBSD
VM gets `samba416` (iSCSI uses `ctld` from base). A dev VM created before
those were added needs a rebuild (or a manual `pkg install samba416` /
`apt-get install …`) — tests that depend on a
missing tool skip with a hint rather than fail:

```sh
make vm-linux-destroy && make vm-linux-start && make vm-linux-deploy
```

## What is covered

| Test | Exercises |
|------|-----------|
| `TestAuth` | session gate (401), failed login, session cookie login |
| `TestLegacyPathsGone` | #181 hard cut: pre-v1 paths (`GET /api/pools`, `GET /api/sysinfo`, `POST /api/datasets/rename`) → 404 for a logged-in client |
| `TestDatasetLifecycle` | dataset create, property PATCH, nested-name properties read through a percent-encoded path segment, rename, destroy |
| `TestSnapshotsAndDiff` | snapshot create/list, `zfs diff` between snapshots, clone, batch delete |
| `TestUserQuota` | `userquota@` set/clear + userspace report |
| `TestSendReceiveJob` | `zfs send \| recv` pipeline through the jobs manager, job polling, job removal |
| `TestPoolLifecycle` | pool create (mirror), duplicate-name refusal, device offline/online, `zpool replace` + resilver, spare add/remove, export, importable discovery, import |
| `TestPoolDeviceClasses` | #235: pool create on a disk already in a pool is refused and the pool stays intact; cache, log and data vdevs added and removed; a scrub held by `zfs_scan_suspend_progress` is cancelled |
| `TestReadEndpoints` | 200 + top-level shape of every read endpoint (sysinfo incl. `otel`, network, version, schema, smart, iostat, poolstatus, devices, dataset properties, whoami, auth/config, tls, acl-status, importable pools, scrub/auto-snapshot schedules, jobs, services, users, groups, smb/status, iscsi targets, replication tasks) + unauthenticated `/metrics` (families present; `http_requests_total` `path` label is the route pattern, e.g. `/api/v1/datasets/{name}`) |
| *OpenAPI conformance* (after all tests, in `TestMain`) | #181: every JSON response the suite received validates against the served spec's schema for its operation and status, and every 4xx status is documented for that operation; `DUMPSTORE_RECORD=<file>` also writes the recordings as NDJSON |
| `TestOpenAPISpec` / `TestSchemaValidatorRejects` | #181: `GET /api/v1/openapi.json` is OpenAPI 3.1 with every operation; the live response of every parameterless GET with a declared schema validates against it (types, nullability, required fields, no undocumented properties, enums, minimums); the validator itself rejects mismatches |
| `TestReadNegatives` | invalid dataset name 400, unknown job 404, SSE with no valid topic 400 |
| `TestSSEEvents` | `/api/v1/events` stream headers + cached `user.query` replay on connect |
| `TestOperations` | #184: two clients create snapshots concurrently while one watches `ansible.progress` — each operation's live steps carry its ID with contiguous `seq` and match its HTTP response; `GET /api/v1/operations/{id}` returns the same steps/result, `?after=1` the tail; duplicate ID → 409 (not executed), invalid → 400, no header → generated ID; unknown → 404 |
| `TestUserLifecycle` / `TestUserNegatives` | user create/modify/delete, SSH key add/list (fingerprint matches `ssh-keygen -lf` in the VM)/remove by percent-encoded fingerprint, unknown fingerprint 404, `id` in the VM; invalid names 400, system user 403, unknown user 404 |
| `TestSSHKeyForeignPrimaryGroup` | #197: SSH key add for a user whose primary group isn't named after the user; `authorized_keys` owned by `<user>:<primary group>` |
| `TestExtraVarsNotTemplated` | #214: a password and an SSH key comment containing Jinja (`{{ }}` / `{% %}`) reach the playbook as literal text: the stored password hash matches the literal and the key comment is listed unchanged |
| `TestGroupLifecycle` | group create, members + rename, unknown member 400, delete; system group 403 |
| `TestSMBSurface` | init gate (#193): a distro-default smb.conf (no dumpstore header) is not initialised and share routes return 409; init backs it up to `.pre-dumpstore` and carries the workgroup over; usershare set/list/unset by share name (delete returns name + path; unknown share 404), Samba user add/remove, `[homes]`, Time Machine shares |
| `TestSMBWriteWhileStopped` | with Samba stopped: a usershare can be created and removed (no running `smbd` needed for the ACL), and a Time Machine write starts Samba again |
| `TestPosixACL` | acltype gate, POSIX ACE set/get/remove (+ `getfacl` check), 404 on re-delete — Linux only |
| `TestNFSv4ACL` | NFSv4 ACE add/list/remove in the nfs4-acl-tools form (+ `getfacl` check), 404 on re-delete, bad permission 400 — FreeBSD only (Linux ZFS cannot apply NFSv4 ACLs locally) |
| `TestChown` | mountpoint owner/group read + change, verified with `stat`; `mountpoint=legacy` → 400 for GET and PUT |
| `TestDatasetRefGuard` | #183 reference guard: destroy (incl. recursive parent), rename, and mountpoint change of a usershare'd dataset → 409 with conflict list; replication source/target and iSCSI zvol → 409; stale usershare listed with `path_missing`, removed, and not resurrected by a new dataset at the same path; unreadable `smb.conf`/`smb4.conf` → 500 fail-closed with nothing destroyed. Runs on Linux and FreeBSD |
| `TestISCSITarget` | zvol → iSCSI target create/list/delete by IQN (unknown IQN 404; targetcli on Linux, ctld on FreeBSD — `/etc/ctl.conf`, its `.pre-dumpstore` backup, and ctld state restored afterwards); CHAP-without-password, bad IQN, and quote-in-secret 400. ctld: write before init 409, init imports an old block-patched `ctl.conf`, three targets share one portal and survive `service ctld restart`, duplicate IQN/zvol 409, unknown target 404 |
| `TestReplicationTask` | task CRUD, invalid schedule/target 400, manual run → job → received snapshot → history record, hold released; a re-held replication snapshot is destroyed by a single `DELETE` |
| `TestAutoSnapshotProperties` | per-dataset auto-snapshot properties set/read/inherit, value validation |
| `TestScrubSchedule` | scrub schedule add/remove (`/etc/default/zfs` backed up and restored) |
| `TestAutosnapTakeoverRelease` | #152, Linux: zfs-auto-snapshot cron entry points disabled by takeover (twice), restored byte-for-byte by release — skipped unless the daemon owns auto-snapshots initially |
| `TestAutosnapTakeoverReleaseFreeBSD` | #197, FreeBSD only: zfs-periodic switches in `/etc/periodic.conf` and `/etc/periodic.conf.local` set to `NO` by takeover (twice), restored byte-for-byte by release; the three conf files and the record are backed up and restored |
| `TestAutosnapZfstoolsCron` | #208, FreeBSD only: a `zfs-auto-snapshot` line in `/etc/cron.d` → status `zfstools`, active, `cron_files`; takeover 409 with the file unchanged; a commented-out line is ignored |
| `TestServices` | disable → enable → restart (wsdd on Linux, because of #306; Samba on FreeBSD), original enablement restored; Samba restart; unknown service 404, bad action/name 400 |
| `TestJobCancel` | #235: a snapshot send to an SSH host that never answers (`ProxyCommand sleep`) is cancelled → `cancelled`, no process left; cancelling a finished or unknown job 400 |
| `TestTLSGencert` | self-signed cert generation, status, regeneration with another hostname (new CN), cert/key config; invalid input 400 |
| `TestChangePassword` | wrong current 401, change → session survives, only the new password logs in → change back |
| `TestChangeUsername` | #235: bad name 400; rename → every session ends, only the new name logs in → rename back (on a failed revert, `dumpstore.conf` is restored and the service restarted) |
| `TestLogout` | #235: logout → 302 to `/login`, the old session cookie is refused afterwards, the shared session is unaffected |
| `TestWSDDApply` | #235: wsdd apply renders `/etc/default/wsdd` with Samba's workgroup and wsdd reports managed (Linux, wsdd-server); 409 where the unit reads no options file (FreeBSD) |
| `TestACMEValidation` | #235: ACME issue with bad email/domain/cert_dir 400, renew without ACME 400 (a real issue/renew needs a public domain) |
| `TestRewrite` | `zfs rewrite` background job, volume 400; on an OpenZFS without `zfs rewrite` (Ubuntu 24.04) the documented 409 |

Deliberately **not** exercised: a successful ACME issue/renew (needs a public
domain and an ACME server) and service stop (it would leave the shared VM
without the daemon for the rest of the suite).
Tests that rewrite host config (`dumpstore.conf`, `/etc/default/zfs`) back the
file up and restore it byte-for-byte, so the next deploy starts from the
provisioned state.

Pool tests run on the three dedicated 1 GiB scratch disks
(`/dev/vdc`–`/dev/vde`), never on the `tank` data pool. All fixtures are
prefixed `itest` and cleaned up defensively before *and* after each test, so
an aborted run cannot poison the next one.

## Configuration

| Env var | Default | Purpose |
|---------|---------|---------|
| `DUMPSTORE_URL` | `http://localhost:8080` | Base URL of the instance under test |
| `DUMPSTORE_VM` | `dumpstore-linux` | Lima VM name used for fixture commands |
| `DUMPSTORE_USER` / `DUMPSTORE_PASS` | `admin` / `admin` | Login credentials |
| `DUMPSTORE_TEST_POOL` | `tank` | Existing pool for dataset/snapshot tests |
| `DUMPSTORE_TEST_DISKS` | `/dev/vdc,/dev/vdd,/dev/vde` | Three unused disks for pool tests (set empty to skip them) |
| `DUMPSTORE_REQUIRE_TOOLS` | unset | `1` turns "tool not installed" skips into failures, and the same for missing provisioned state: fewer than three attached test disks, or an initial auto-snapshot owner other than the OS daemon (#283). CI, `make ci-integration` and `make ci-freebsd` set it, after checking the VM's provisioning; a plain `make test-integration` on a stale VM keeps skipping |

### Against the FreeBSD VM

`make ci-freebsd` does all of this, strict. By hand:

```sh
make vm-freebsd-start && make vm-freebsd-deploy
DUMPSTORE_URL=http://localhost:8081 \
DUMPSTORE_VM=dumpstore-freebsd \
DUMPSTORE_TEST_DISKS=/dev/vtbd2,/dev/vtbd3,/dev/vtbd4 \
make test-integration
```

## CI

`.github/workflows/integration-tests.yml` runs both VM suites: `linux-vm`
(Ubuntu 24.04, `make ci-integration`) and `freebsd-vm` (FreeBSD 15 amd64,
`make ci-freebsd`), under Lima with KVM on `ubuntu-latest`.

- **When:** nightly, on manual dispatch, and on pull requests whose diff
  touches backend paths (Go code, `go.mod`/`go.sum`, the Makefile,
  `playbooks/`, `tests/integration/`, `dev/lima-*`, `dev/ci/`, the workflow
  itself) — decided by `dev/ci/integration-needed.sh`. The `run-integration`
  label forces a run on any other PR; it takes effect on the next push, or
  dispatch the workflow on the branch (`gh workflow run "Integration Tests"
  --ref <branch>`).
- **Result:** the `integration` job fails when a suite failed or was
  cancelled and passes when both ran green or weren't needed — the one check
  to require in branch protection.
- **Pins:** `dev/ci/vm-runner-setup.sh` installs Lima by version and SHA-256
  (FreeBSD guests need Lima ≥ 2.1); both Lima templates pin their images by
  digest.

Before the suite runs, a *Verify VM provisioning* step (`make vm-linux-verify`; FreeBSD: `make vm-freebsd-verify`) fails the job if the
provision script did not reach `==> Provisioning complete.`, if any tool the
suite uses is missing, or if `tank` doesn't exist. Lima reports READY even
when provisioning aborted half-way. They also fail if a scratch test disk
(`/dev/vdc`–`vde`, FreeBSD `/dev/vtbd2`–`vtbd4`) isn't attached; `vm-*-start`
no longer swallows a failed `limactl disk create` (#283). The suite then runs with
`DUMPSTORE_REQUIRE_TOOLS=1`, so a missing tool fails its tests instead of
skipping them. Every PR also compiles this suite
(`go vet -tags integration ./tests/integration/`) in the `CI` workflow.
