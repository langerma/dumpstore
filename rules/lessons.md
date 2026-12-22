# Lessons

## 1. Always stay compatible with FreeBSD

**Rule:** This project targets both Linux and FreeBSD. Any code touching the OS layer must work on both platforms.

Checklist:
- Go: use `runtime.GOOS` guards (`"freebsd"` vs `"linux"`) for platform-specific paths, commands, and config files. Never assume Linux-only paths like `/etc/default/zfs` without a FreeBSD fallback.
- Shell/Ansible: avoid Linux-only tools (`systemctl`, `useradd`, `groupadd`) without FreeBSD equivalents (`service`, `pw useradd`, `pw groupadd`). Use `ansible_os_family` / `ansible_system` vars when needed.
- File paths: `/etc/periodic.conf` (FreeBSD) vs `/etc/default/zfs` (Linux), `/etc/login.defs` may not exist on FreeBSD — guard with `errors.Is(err, os.ErrNotExist)`.
- When adding a new write operation, check if the playbook command differs on FreeBSD and add a `when: ansible_system == "FreeBSD"` / `"Linux"` split if so.

## 2. Always update docs, wiki, and homepage when features change

**Rule:** After every feature addition or change, update ALL five of these before considering the task done:
1. **`README.md`** — feature list, planned table (mark done with strikethrough), API route table
2. **`FEATURES.md`** — detailed feature reference (if the file exists)
3. **`wiki/Home.md`** — features bullet list
4. **`wiki/API-Reference.md`** — quick-reference table + detailed endpoint section
5. **`docs/index.html`** — features card grid (add a card for each new feature)

Never leave these out of sync. If a feature moves from planned → done, strike it through in README and add the card to docs/index.html.

## 3. Verify top-level JS wiring against the HTML before committing

**Mistake:** Added `document.getElementById('scrubScheduleFreq').addEventListener(...)` at the top level of `app.js` referencing an element that was removed from `index.html`, and calling `updateScrubScheduleRows` which was never defined. This crashed the entire script on load, leaving the UI stuck on "Loading".

**Rule:** After writing any top-level `document.getElementById(...).addEventListener(...)` wiring in `app.js`, confirm:
1. The element ID exists in `index.html`.
2. The callback function is defined somewhere in `app.js`.

A quick `grep -n '<id>' static/index.html` and `grep -n 'function <cb>' static/app.js` before finishing is enough to catch this class of bug.

## 4. A commit message claiming to implement an issue proves nothing — read the diff

**Mistake:** A local commit titled "feat(ci): implement VM-based integration test suite (#117)" turned out to contain only scaffolding: every test was `t.Skip("not yet implemented")`, the workflow targeted a runner without nested virtualization, and the commit had never been pushed to origin. Trusting the message would have meant closing #117 with zero actual coverage.

**Rule:** Before closing an issue (or reporting it done) based on a commit:

1. Read the actual diff (`git show <sha>`) — do the changes exercise what the issue asks for, or just create files shaped like it?
2. Confirm the commit is on `origin/main` (`git branch -r --contains <sha>`), not just local.
3. For CI workflows: confirm the workflow is registered on GitHub and has at least one green run.

## 5. Unit tests on macOS are not verification — deploy to both Lima VMs

**Mistake:** Reported the #139/#140 fixes as verified after `go test ./...` on the macOS host. The code execs OS binaries (`zfs`, `sysctl`, `kldstat`, …) whose behavior differs per platform, and none of it had run on Linux or FreeBSD.

**Rule:** Before reporting a backend change done:

1. `make vm-linux-start && make vm-linux-deploy` (creates the VM on first run) and `make vm-freebsd-start && make vm-freebsd-deploy`.
2. Run `make test-integration` against each (FreeBSD env vars in `tests/integration/README.md`).
3. Exercise the changed endpoint directly with curl (form login: `-d 'username=admin&password=admin' /auth/login`) and confirm the behavior the change claims.

## 6. Package and dependency claims must be checked on a real system, not carried over

**Mistake:** Opened #177 ("show the Samba ZFS ACL module, `samba-vfs-modules` / `samba-vfs`") and wrote the same claim into the wiki, copying package names from an old README line and a dropped WIP stash. Checked afterwards: Ubuntu doesn't build `vfs_zfsacl` at all (ZFS on Linux uses POSIX ACLs), `zfs_core.so` was `libzfs_core`, not a Samba module, and Fedora has no `samba-vfs` package. The real dependency was different: Time Machine's `fruit`/`catia`/`streams_xattr` live in `samba-vfs-modules` on Debian/Ubuntu.

**Rule:** Before writing a package name, file path, or "X requires Y" into docs, an issue, or code:

1. Verify on the Linux VM (`dpkg -S <file>`, `apt-cache show/depends <pkg>`, the daemon's own paths, e.g. `smbd -b`).
2. For other platforms, check the packaging source (Fedora spec `%files`, FreeBSD port `Makefile`/`pkg-plist`) — and if it can't be confirmed, word the claim only as strongly as what was verified.
3. Text already in the repo (README, stashes, old commits) is a lead, not evidence.

## 7. Any change to rendered UI markup gets a browser check, not just new buttons

**Mistake:** #208 changed the auto-snapshot banner (new text with `<strong>`/`<code>` and a new state) and shipped with "not checked in a browser", reading the CLAUDE.md rule as covering only new buttons. The banner is `display: flex`, so every bare text node and inline element became its own column — the new state was unreadable, and the existing *Take over* state had the same latent bug.

**Rule:** Whenever a render function's HTML changes (new state, new inline elements, changed text structure), render it in the deployed VM and look at it before reporting done:

1. Put the VM into each changed state (fixture via `limactl shell`, restore afterwards).
2. Screenshot the element with headless Chrome — `puppeteer-core` from `dev/screenshots/node_modules` (log in via `/login`, `page.$(sel).screenshot()`), then read the PNG.
3. In flex containers, wrap mixed text + inline markup in one `<span>` so it stays a single flex item.
4. "Not checked in a browser" in a summary is a TODO, not a status — do the check instead.

## 8. The doc list is a gate before every commit, not something to remember

**Mistake:** Repeated across PRs, most recently #214 (PR #241). I updated the docs the plan named (CHANGELOG, AGENTS.md, wiki/Architecture.md, SECURITY.md) and skipped README.md, docs/index.html, FEATURES.md and wiki/Home.md. CI's `check-docs` caught two of them, and my first move was to try the `skip-docs-check` label instead of writing the docs. FEATURES.md and wiki/Home.md weren't caught at all. Lesson 2 already listed these files. It didn't help, because a plan's "Docs" section silently replaced it.

**Rule:** Before *every* commit that touches code (`main.go`, `internal/`, `static/`, `playbooks/`, `install.sh`, `Makefile`):

1. Go through the full list, whatever a plan says. For each file, either edit it or say in the summary why it has nothing to say:
   - `CHANGELOG.md`
   - `README.md`
   - `docs/index.html`
   - `FEATURES.md` (Implemented row; open issues in Known Issues or Planned; closed issues out)
   - `wiki/Home.md`
   - the relevant `wiki/*.md` page
   - `SECURITY.md` for security changes
   - `AGENTS.md` if a rule or the file map changed
2. Run `make ci` before committing and again before pushing; `ci-docs` is CI's docs check, run against the working tree. Don't push until every row says `pass`.
3. Never add `skip-docs-check` yourself. If a change truly has nothing for README/docs, ask the user.
4. A plan's "Docs" section is a minimum. It never replaces this list.

## 9. "Passes on rerun" is not "flaky": check what the first run had that the rerun didn't

**Mistake:** In #214 the FreeBSD suite failed `TestDatasetRefGuard` ("Create usershare") on its first full run against a new VM. It passed alone and in a second full run, and I reported it as flaky. It failed again on the next new VM. The real bug: `net usershare add … everyone:F` needs a running `smbd` to resolve "everyone". A new FreeBSD VM never starts Samba, and a later test (`TestServices`) does, so every rerun passed. Every SMB share write on a host with Samba stopped had been failing, on Linux too.

**Rule:** A test that fails on a fresh VM and passes on a rerun is telling you about state. Before calling anything flaky:

1. Note what earlier runs or earlier tests changed: services started, directories or files created, config initialised. Test order matters: `go test -list '.*'` shows it.
2. Get the failing command's real stderr, from the server log or by running the command on the VM. The op-log's "non-zero return code" is not a diagnosis.
3. Reproduce the fresh state on purpose (stop the service, remove the file) and confirm the failure comes back.
4. Only call a failure flaky after it fails and passes under the same state, and say so with the evidence.

## 10. A pinned `go install` tool must build with the repo's Go, not the dev machine's

**Mistake:** #142 pinned nfpm v2.49.2 and every local check passed — including `make ci` — because the dev machine runs a newer Go than the repo. CI failed on the first `release-smoke` run: nfpm v2.49.2 declares `go >= 1.27.4` in its go.mod, the repo builds with Go 1.26.0 under `GOTOOLCHAIN=local` (setup-go + `go-version-file: go.mod`), and `go install` refuses precisely to protect against that.

**Rule:** Before pinning any tool installed via `go install <module>@<tag>` into the Makefile:

1. Read that tag's `go.mod` (`go mod download -json <module>@<tag>`, or fetch the raw file from the tag) and check its `go` directive is **≤ the repo's** `go.mod` version — the dev machine's toolchain proves nothing.
2. If the newest release is ahead of our toolchain, pin the newest one that still fits (v2.46.0 in that case) and leave a comment naming the constraint, like `NFPM_VERSION` in the Makefile.
3. Remember the direction is asymmetric: an *older* pin keeps working after we bump Go, so err old — nothing needs revisiting until we want a newer feature.

## 11. New work after a context is cancelled needs an owner that waits for it

**Mistake:** #281 made replication's `afterJob` write an "interrupted" run record once its context was cancelled. Every test passed locally with `-count=1`, then CI's `build-and-test` failed: the tests' deferred `cancel()` now triggered a store write that raced with `t.TempDir()` cleanup ("directory not empty"). The same race existed in production: nothing waited for that goroutine, so dumpstore could exit before the record reached disk, and the feature worked only by luck. `-race -count=40` reproduced it locally 50 times.

**Rule:** When a change makes a goroutine *do something* on `ctx.Done()` (write a file, send a request) where it used to just return:

1. Something must wait for it: a `sync.WaitGroup` plus a bounded `Wait(d)` that shutdown calls (`replication.Runner.Wait`, called in `main` after `jobMgr.Shutdown`). Otherwise process exit races the work.
2. Tests that cancel the context must wait too, before their temp dirs and fakes are torn down. Register the wait with `t.Cleanup` *after* the fakes it depends on, so it runs first (`runCtx` in `internal/replication/runner_test.go`).
3. Stress the package before pushing: `go test -race -count=40 ./internal/<pkg>/`. A single local pass says nothing about a timing-dependent cleanup race.

## 12. A local gate must see the files CI will see, committed or not

**Mistake:** #283's `make fmt-check` listed files with `git ls-files '*.go'`, which skips untracked files. A new, not yet committed `prune_test.go` (#224) was therefore never format-checked by the local `make ci`, which passed; after the commit, CI's `build-and-test` failed on it within seconds.

**Rule:** any gate that enumerates files must include untracked ones (`git ls-files --cached --others --exclude-standard`), because `make ci` is run *before* the commit by design. When a CI check fails that passed locally, first ask what CI saw that the local run didn't — here, a file's tracked state; in lesson 10, the Go version (`GOTOOLCHAIN=go<go.mod version> make ci-go` reproduces CI's toolchain).

## 13. Long-lived dev VMs carry state CI's fresh VMs don't have

**Mistake:** #229's FreeBSD service check passed both local VM suites, then failed CI's fresh FreeBSD VM. The local VM had `samba_server_enable=YES` in rc.conf, left over from earlier `TestServices` runs; CI's VM doesn't until that test enables it. On top of that, rc.d prints "Cannot 'start' X" yet **exits 0** for a disabled service, and `service samba_server onestatus` exits 1 while Samba runs — so status-based assumptions held locally and nowhere else.

**Rule:**
1. When a change depends on OS service state (rc.conf, enabled units, running daemons), reset the local VM to CI's starting state for that service before trusting a green run (here: `sysrc -x samba_server_enable`).
2. On FreeBSD, don't trust rc.d's exit code or `onestatus`: check the output for "Cannot '…'", and use `pgrep` to ask whether a daemon runs.
3. Surface a command's own message with a separate `fail` task: with `failed_when`, ansible-core reports only "failed_when evaluated to True".
4. A newly installed package's state counts too: #230's CHAP login test read the open-iscsi initiator name, which the long-lived VM had and CI's fresh install doesn't (Ubuntu ships `GenerateName=yes`). Tests set the state they need (and restore it) instead of reading what the VM happens to have.
5. A failure seen only on the long-running VM is reproduced on a **freshly provisioned** one (`make vm-linux-destroy vm-linux-start`) before anything is concluded — a reboot is not the same. #306 (smbd untracked after disable → enable) needed a systemd that had run since samba was installed; after a reboot it vanished, I closed it as "not reproducible", and CI's fresh VM proved it real. A reboot can hide a bug as easily as clear a corrupted state.
6. A test change runs on **both** VMs before it is pushed, from the state CI starts in. #309's "still running after enable" assertion only ran on Linux; on FreeBSD it exposed that the running state came from rc.d's unreliable `status` exit code, and that a fresh FreeBSD VM has Samba neither enabled nor running.

## 14. Hardware-facing tool behaviour needs real output, not the man page and a stub

**Mistake:** #236 passed each `smartctl --scan` device type back as `-d <type>`, so RAID-controller members could be read individually. The unit tests used a stub that returned whatever fixtures I wrote, and the VMs' virtio disks have no SMART data, so everything was green. On real hardware every Linux SATA disk came back from `--scan` as `scsi` (plain `--scan` guesses the type from the device name; only `--scan-open` probes), and `-d scsi` read the disks through the SCSI layer: protocol SCSI, no model, temperature or power-on hours, no health verdict. A cached old `pools.js` then turned the resulting `passed: null` into FAILED (fixed in #308).

**Rule:**
1. Before changing how dumpstore calls a tool whose output depends on hardware (smartctl, `geom`, `/sys/block`, `zpool` device paths), get real output from a real machine for the affected case: run it there, or ask the user for it. The man page and a stub fixture written from my own assumption prove nothing.
2. Record that real output as the test fixture, so the test checks the hardware's behaviour, not mine.
3. Keep the old, proven call as the default and narrow the new behaviour to the case that needs it (here: `-d` only for controller types).
4. An API change that alters a field's meaning (`passed` became nullable) ships with the UI that reads it — static files must be revalidated (`Cache-Control: no-cache`), or old JS meets the new API.

## 15. `check-docs` forces a docs edit, not a longer card

**Mistake:** Every code PR has to touch `docs/index.html` and README.md (`check-docs`), and PR after PR satisfied it by appending that PR's details to an existing feature card or bullet. After v0.4.0 the homepage had cards of 1,000+ characters (replication, background jobs, authentication, auto-snapshot) next to one-liners. The maintainer called them gross, and they read as a changelog.

**Rule:**
1. A homepage card is one or two sentences about what the feature *is*; a README / `wiki/Home.md` bullet is one line. Edit them only when that description becomes wrong or a feature is new.
2. Hardening, edge cases, error codes and issue numbers belong in CHANGELOG.md, the relevant wiki page and FEATURES.md.
3. When a PR touches a card, render the features section (headless Chrome, see lesson 7) and check that no card is out of proportion to its neighbours and that no group leaves an orphan card in the 3-column grid.
