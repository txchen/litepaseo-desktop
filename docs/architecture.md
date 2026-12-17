# LitePaseo Desktop | Linux & macOS MVP

Confirmed design · Primary targets: **Fedora Workstation x86-64 (GNOME Wayland)** and **macOS (Apple Silicon & Intel)**, single trusted **non-sudoer** user. Zero `sudo` required anywhere in install, runtime bootstrap, daily use, or upgrade. Start from the application menu / Applications folder, see a native status window immediately, then get a signed-in local console. Closing the browser leaves work running. Explicit Quit stops only services this instance started. No login service, tunnel, plugin installation or persistent polling after exit.

## 1. Boundaries and state

One Go executable. Keep NSGo out of service and filesystem logic. The existing LitePaseo web app owns all agent, terminal, file, Git and host interactions.

| Proposed path | Responsibility |
|---|---|
| `cmd/litepaseo-desktop/` | Dispatch normal launch, `--install`, activation and post-update check. Wire dependencies. |
| `internal/ui/` | NSGo window, optional tray, dialogs, UI-thread rendering of immutable snapshots. |
| `internal/controller/` | Single event loop owns state, cancellation, deadlines and exclusive mutation lease. |
| `internal/platform/` | Platform paths (Linux XDG / macOS `~/Library`), flock, same-UID activation socket, atomic files, login-shell PATH, subprocess handles and bounded logs. |
| `internal/runtime/` | Node selection, registry client, exact release resolver, npm staging, verification and journal. |
| `internal/services/` | Paseo CLI JSON adapter, LitePaseo control client, HTTP probes, ownership and activity checks. |
| `internal/browser/` | Executable discovery, one-time launch and plain URL fallback. |
| `internal/distribution/`, `packaging/` | User-space `install.sh` for Linux & macOS (install & re-run to upgrade), `--install`/`--uninstall`, desktop entry, `.app` bundle and icons. |
| `testdata/`, `integration/` | Versioned sanitized CLI/socket fixtures, fake processes and registry, disposable-home smoke tests. |

UI sends Launch, Open, Check, Apply, Retry, Rollback and Quit intents. Workers return typed results with operation IDs. Discard stale results, reap cancelled children and never block the UI thread. Serialize startup, activation, rollback and shutdown. Background staging may coexist with live services. Cancel or finish it before shutdown. Once a switch begins, queue Quit through commit or recovery.

| State | Next action or exit |
|---|---|
| Discover | Lock, recover journal, probe existing services. Conflicts enter Needs attention. |
| Prepare | Reuse verified current offline or bootstrap first release. Show progress and retry. |
| Start Paseo → Start LitePaseo → Verify | Skip attached components. Recheck identity before each transition. |
| Ready | Open once on launch. Independent update status is unchecked, checking, staging, staged, deferred or failed. |
| Switching → Verify | Commit on success. Otherwise Recovering → Ready or Needs attention. |
| Needs attention | Keep window and diagnostics accessible. Retry discovery, open existing UI if safe, or quit. |
| Stopping | Await owned processes in reverse order, then release lock and exit. |

Show component ownership, health, versions (running and staged), Open UI, Check for updates, Apply, Logs, Rollback and Quit & Stop Services. Window close prompts Quit or Keep running (minimize to taskbar). Offer Hide only with a usable tray and explicit opt-in. No hidden first launch. Native logs show sanitized events and paths to upstream logs, never raw command lines, auth material, npm output or agent content.

## 2. Files and execution environment

Use absolute paths. D, S, C and K below are the XDG data, state, config and cache roots respectively plus `/litepaseo-desktop`. Defaults are under `~/.local/share`, `~/.local/state`, `~/.config` and `~/.cache`. Private directories 0700, private files 0600, umask 077. Require a user-owned local filesystem supporting locks and atomic rename.

```text
D/node/<version>-linux-x64/bin/{node,npm}
D/releases/<id>/{package.json,package-lock.json,node_modules/,manifest.json}
D/current -> releases/<id>
D/previous -> releases/<id>
S/{instance.lock,transaction.json,events.log}
C/settings.json                     # browser, pins, port, update policy
K/{downloads/,npm/}
$XDG_RUNTIME_DIR/litepaseo-desktop/activate.sock
~/.local/bin/litepaseo-desktop
~/.paseo/                           # Paseo owns configuration and state
~/.litepaseo/{control.sock,token,service.log,...}   # LitePaseo owns these
```

Use a random release ID. Manifest written last records exact versions, platform, resolved Node path and digest, registry integrity values, lockfile hash and creation time. Execute from resolved release paths, never through a moving symlink. Keep both generations and referenced Nodes. Collect only unreferenced, inactive generations after successful recovery checks. Never edit, migrate, restore or delete service data directly. Upstream may create or migrate its own data. Flag nonstandard home overrides or live legacy LitePaseo data directories for operator resolution before spawning.

* Resolve the account's absolute login shell from passwd. Run it once with `-lc` and a constant script printing a NUL-delimited PATH marker and value, no stdin, 3 s timeout, capped output. Ignore banners and other variables. On error use inherited PATH plus `~/.local/bin`, `/usr/local/bin`, `/usr/bin`, `/bin`. Keep unique absolute directories only. Preserve desktop session variables. Log shell failures without output.
* Probe real Node and npm from that PATH. Require Node >=24.11.0 satisfying both package engines, working npm and a tested major (24 for initial qualification). Snapshot the resolved executable and version, bypass shims. If unavailable or changed, use private Node. Pin one exact supported 24 LTS patch and official Linux x64 archive SHA-256 in each signed shell build, verified at release time against Node's signed checksums. Download from `https://nodejs.org/dist/v<V>/node-v<V>-linux-x64.tar.xz`, verify before extraction, reject escaping paths/links and special files, stage beside destination, probe Node/npm and rename. No floating bootstrap script. A missing system Node can require restaging native dependencies before reuse.
* Launch npm and service entrypoints via the chosen Node and absolute JS paths resolved from package bins. Prepend its bin directory and release `node_modules/.bin` to the resolved PATH. Clear conflicting Node injection, npm prefix and remote endpoint overrides. Use an isolated npm config/cache and public registry. Never install globally.
* **Assume `pi` is already installed and configured.** Desktop does not install, upgrade, configure, or probe `pi` separately — it simply passes the resolved login-shell `PATH` so `paseo daemon` finds the user's existing `pi` and `git` naturally.

## 3. Discovery, ownership and shutdown

Baseline inspected in sibling LitePaseo commit `4df31a4` (0.20.1, Node >=24.11.0, exact protocol 0.21.1) and installed Paseo CLI 0.21.1. Capture schema fixtures per supported release. The two additions in §5 are pending.

Take nonblocking flock on S/instance.lock for the process lifetime. A second invocation sends only `show` over a private Unix socket (verify peer UID), waits for acknowledgment and exits. Retry briefly during startup. Only the lock holder may clear a stale activation socket. Never unlink upstream sockets or locks.

1. Inspect LitePaseo first, including the legacy XDG data path. Per `src/server/cli.ts` and `supervisor.ts`, connect to `~/.litepaseo/control.sock`, write literal `status` without newline, half-close writes, read one JSON reply through EOF (2 s, 64 KiB cap). Expect `{ready,url,version,startedAt,pid,workerPid,restarts,lastError?}`. Verify same UID, supervisor PID and strict HTTP loopback URL with numeric port, no credentials, path beyond root, query or fragment. An unready supervisor may be restarting. Wait up to 30 s. Permission errors, malformed responses and ambiguous sockets block spawning.
2. With a verified CLI, run `paseo daemon status --home "$HOME/.paseo" --json`. Check `localDaemon`, `daemonVersion`, `pid`, `workerPid`, `serverId`, `listen` and providers. Only a tested stopped result permits launch. Unknown schema, timeout, nonlocal listener, occupied endpoint or active conflicting user unit means Needs attention. Inspect user service state when available, including activating/restarting units. Never disable units. A running external LitePaseo can be opened without installing a CLI.
3. For missing managed services, run foreground `paseo daemon run --home "$HOME/.paseo"`, then `litepaseo serve`. Avoid detached start commands. Preflight Paseo persistent config for local-only operation, refuse unreviewed network exposure and verify actual endpoint after launch. Support default `127.0.0.1:6767` or an explicitly configured IPv4 loopback port. Set `LITEPASEO_BIND=127.0.0.1`, `LITEPASEO_PORT=8787` (user-selectable 1–65535), plus §5 opt-ins. Do not silently hop ports. Wait up to 30 s per service, polling with backoff from 250 ms to 2 s. Verify reported supervisor matches foreground child or its proven descendant. Fail closed on races.
4. Ready requires running expected daemon version, successful local CLI round trip, matching LitePaseo supervisor version and ready URL, and direct `GET /api/auth` returning JSON booleans `authenticated` and `totp`. Disable HTTP proxies and redirects. See §5 for authenticated verification. Let LitePaseo supervise its worker and backoff. On supervisor exit report failure and offer Retry, avoiding nested restart loops.

| Found before launch | Policy | Quit / upgrades |
|---|---|---|
| Neither | Own both successful foreground launches | Stop both, allow paired switch |
| Paseo only | Attach read-only if exact daemon version matches selected protocol. Start owned LitePaseo. Otherwise show required version and wait. | Stop LitePaseo only. Defer pair changes until independent daemon is stopped by its owner. |
| LitePaseo with or without Paseo | Open verified local URL with ordinary auth. Leave its choice of hosts and daemon alone. | Stop neither. Disable pair activation. |
| Unknown listener, incompatible home or ambiguous ownership | Explain endpoint and conflict. Retry after operator resolves it. | Never kill by name, port or persisted PID. |

Hold live child handles and Linux pidfds where available. Revalidate identity on every stop. Send SIGTERM to owned LitePaseo supervisor, wait up to 15 s for exit and socket release, then SIGTERM owned Paseo foreground process and wait up to 20 s. Confirm worker exit and endpoint release. Never issue blanket CLI stops. On timeout leave visible diagnostics and block switching. After a shell crash treat survivors as external. On partial startup unwind only newly owned processes subject to the activity gate.

**Activity gate.** Immediately before stopping owned Paseo run `paseo ls --home "$HOME/.paseo" --global --all --json` with a 5 s timeout. Parse in memory and retain counts only. Treat only known idle/closed rows without pending work as safe. Running, waiting, background work, unknown fields affecting activity, errors or missing coverage defer activation. Test actual `waitingOn` and `backgroundWork` shapes before enabling automatic switches. Recheck after stopping LitePaseo. If newly busy, restore the old UI and defer. There is no atomic daemon drain. Warn that terminals and other clients may be interrupted. Default to Keep running on busy Quit, offer explicit Stop anyway only for manual quit. Never force a background restart.

## 4. Browser and GNOME

Default to the existing browser profile for low overhead and existing permissions. Discover a configured absolute executable first, then `chromium`, `chromium-browser`, `google-chrome-stable`, `google-chrome`, `brave-browser`, `microsoft-edge-stable` and `microsoft-edge` on resolved PATH. Spawn directly with one `--app=<validated-url>` argument, no shell, profile override, remote debugging or GPU/Wayland flags. Use the desktop environment, separate from managed Node. Flatpak-only or unavailable browsers use `cx.OpenURL`. On launch failure discard the ticket and retry with a fresh one or plain root. Offer Open in default browser even if a browser silently ignores the flag.

Coalesce concurrent opens. A second launcher activation presents the control window using desktop activation context if available. Explicit Open UI may create another app window. Chromium can forward to an existing process and exit immediately. Wayland focus and icon grouping are compositor/browser decisions. Do not track browser lifetime by PID, promise refocus, kill browser processes or spoof WM_CLASS. Test GNOME grouping separately. A future dedicated profile trades memory and extensions for cleaner isolation. Embedded `core.WebView` remains opt-in future work.

## 5. Two proposed upstream contracts

Both default off. No Go-specific code, desktop IPC server in the web app, or changes to ordinary remote login. Require an upstream version tested with these contracts for managed first run. Older external versions retain manual login.

### A. Seed a local host

`LITEPASEO_AUTO_LOCAL_HOST=127.0.0.1:<port>` carries the **actual** local listen endpoint from verified Paseo status. Unset/empty disables. Reject any other syntax or invalid port at startup. No general URL, password or daemon-home path. A home directory selects a daemon in the CLI, whereas LitePaseo expects a connection target.

In `worker.ts`, after opening Store and before the existing `hosts.add` loop, validate with `parseHostTarget` as in `directory-routes.ts`. In one store transaction, if `store.hosts().length === 0`, call `store.addHost("Local", endpoint)`. Let the normal loop attach once. Preserve every existing host, including renamed and remote-only lists. An empty list after deliberate deletion reseeds next opted-in start. Password-protected or unreachable hosts use existing diagnostics and Hosts settings. Never synthesize credentials.

### B. Single-use local sign-in

* Enable with `LITEPASEO_LOCAL_LOGIN=1` only on a literal IPv4 loopback bind. Supervisor ensures user-owned private data directory and socket mode 0600 before accepting tickets. Extend the existing half-close protocol with literal `login-ticket`. No HTTP mint route. Forward request ID to the ready worker over fork IPC, expire pending requests before the 2 s socket timeout and reject stale worker replies.
* Reply one JSON line `{"ticket":"<base64url>","expiresIn":30}` or `{"error":"disabled|not_ready|totp_required|busy"}` (one code). Worker uses 32 random bytes, stores only SHA-256 with monotonic 30 s expiry and current auth generation, caps outstanding entries at 16 and clears on restart, token change, session-wide revocation or TOTP change. Refuse issue and exchange with TOTP enabled. Unsupported action, timeout or denial opens normal login.
* Browser receives `http://127.0.0.1:<port>/#local-ticket=<ticket>`. Before router, telemetry or other resources, capture in memory, immediately scrub via history.replaceState and POST once to `/api/local-login` with JSON `{"ticket":"..."}`, `X-LitePaseo: 1` and same-origin credentials. No storage, query string, redirects or retry. On failure show normal login. If already signed in, discard ticket and keep session.
* Add just this POST handler to the public auth exception in `auth-routes.ts`, enforce method, JSON, header, exact Host and Origin matching the bound URL, real socket peer 127.0.0.1 (including mapped form), and reject missing peer, Forwarded, any X-Forwarded-*, X-Real-IP or CF-* headers. No CORS. Apply existing login rate limits. Check and consume synchronously before issuing the normal revocable `lp_session` cookie (HttpOnly, SameSite Strict, Path /, existing TTL and Secure policy). Return 204, 404 disabled, 403 disallowed context, 401 invalid/expired/reused or 429 throttled. Always no-store. Never log bodies or secrets. Keep existing CSRF checks on subsequent writes.
* **Trust limit.** Fragments avoid HTTP request logs but a short-lived ticket can appear in process arguments, browser history or extensions. Loopback cookies also span ports. Scope MVP to trusted personal systems. A proxy stripping all indicators and rewriting Host/Origin cannot be reliably identified by HTTP. Explicitly deny this path at any tunnel ingress and disable local login when adding remote access unless that exclusion is verified. Never publish the Unix socket.

**Health contract.** In `app.ts`, `apiAuth` precedes `GET /api/health`. Anonymous 401 is expected. Desktop itself never enables or asks for TOTP; in the standard local setup, verification redeems a separate ticket in a temporary in-memory cookie jar with the same headers, checks health JSON `{ok:true,version,waiting}` against manifest and `GET /api/hosts` for connected Local on clean setup, then POSTs `/api/logout` with CSRF header and discards cookies. Never read the token file. `waiting` counts notifications, not active agents. Preserve custom host lists and report unrelated offline hosts separately. For upgrades require previously connected local host IDs to reconnect. *(Edge case: if a user already enabled TOTP in `~/.litepaseo` for remote access, local-login refuses to bypass it — fall back to §3 readiness and manual browser login rather than unattended activation.)* Any unexpected ticket failure on a standard non-TOTP candidate fails verification.

## 6. Compatible Latest transaction

Check after launch at most daily with jitter and on demand. Never delay a working offline launch. Download in background. Default activation on next clean launch, or Apply now after consent and activity checks. Display exact pair and reason for any hold. Shell updates have a separate cadence.

1. Fetch `https://registry.npmjs.org/litepaseo/latest` over HTTPS with timeout and size limits. Let L be its version and P its exact `dependencies["@getpaseo/protocol"]`. Fetch `/@getpaseo%2fcli/<P>` on the same registry. Require CLI version P and its protocol dependency P. Example from inspected packages is L=0.20.1 and P=0.21.1, predating §5. Reject ranges, missing versions, prereleases, implicit downgrades, unqualified engine changes or unrecognized contract versions. Never guess from CLI latest. Pinning L runs the same resolver.
2. Create a private staging directory under D/releases. Write private package.json with exact direct dependencies. Use `npm install --package-lock-only --ignore-scripts --no-audit --no-fund`, validate HTTPS registry origins and integrity against metadata, then `npm ci --no-audit --no-fund` with strict engines. npm lifecycle scripts execute as the user. Qualify required native dependencies and scripts in disposable Fedora CI before trusting an update family. Hold unreviewed script changes. Verify installed versions, actual protocol resolution from each package, bin paths and version commands with disposable homes. No live service smoke test against user data during staging. Write manifest and rename staging to final ID. On disk/network/install failure keep current, clean partial staging and report retry.
3. Record old/new IDs and phase in S/transaction.json before each destructive transition. Use same-directory temporary files, fsync, rename and directory fsync for journals and pointer changes. Recheck ownership and activity, stop owned LitePaseo then Paseo, set previous to old and replace current by renaming a fresh relative symlink over it. Never unlink current first. Start in dependency order. Require §3 and §5 checks within 60 s total and two successful samples 2 s apart. For TOTP allow a further 2 minutes for operator confirmation. Commit journal only after success. Reopen or refresh UI after commit.
4. Failure triggers one automatic rollback. Stop candidate children under the same safety gate, restore old pointer, restart old pair and verify. Quarantine failed ID, retain diagnostics and suppress retry loops. With no prior release remove failed pointer and offer Retry. If activity, unknown ownership, or failed shutdown prevents rollback, keep journal pending and surface recovery instructions. If old verification fails stop cycling. Manual Rollback uses the same transaction and pins the restored pair.
5. On crash, under lock inspect pointers and journal before ordinary startup. A committed record finishes cleanup. For incomplete activation with no live services restore last committed generation, even if candidate looked healthy. With survivors or inconsistent paths pause for operator reconciliation. Reject symlinks outside D/releases. Never garbage collect during recovery.

**Rollback limits.** A binary rollback cannot reverse SQLite or daemon migrations. Require backward-read tests on disposable data before allowing unattended upgrades across schema changes. Hold incompatible releases for manual backup and migration. A protocol pin proves neither data compatibility nor stable CLI output.

## 7. Fedora distribution and shell installation (zero-`sudo`)

Documentation review, not a Fedora execution test. Pin NSGo CLI and module together at implementation and record the tested versions. Recheck these requirements at that pin.

* **Hard non-sudoer constraint:** The target user is **not a sudoer**. Everything — shell binary, Node runtime, npm packages, icons, desktop entry — must install and run strictly inside `$HOME` without `sudo`, `dnf`, or FUSE.
* [NSGo setup](https://nsgo.dev/docs/getting-started/) currently specifies Go 1.27.5+ and Linux runtime GTK 4.14+, Pango and Cairo (all pre-installed on stock Fedora Workstation GNOME). Additional optional libraries include libsoup 3, WebKitGTK 6.0 (WebView) and GStreamer (media). Keep the control window to local resources only (no WebView, no network images, no media) and verify with `ldd` on a clean stock Fedora Workstation image that zero extra system packages are required.
* [Windows and panels](https://nsgo.dev/docs/windows/) documents `desktop.NewTray` and `tray.Visible()`. [GNOME's indicator extension](https://extensions.gnome.org/extension/615/Appindicator-support/) adds support absent on a normal unextended session. Do not require it or rely solely on reported tray visibility.
* [Building](https://nsgo.dev/docs/building/) and [Installers](https://nsgo.dev/docs/building/installers/) list Debian, Arch and AppImage outputs, and [Publishing and updates](https://nsgo.dev/docs/building/publishing/) targets package-manager installers. None of these fit a non-sudoer Fedora user.

**Choice:** Disable NSGo's built-in updater (`channel: none`) and do **not** build an in-app shell self-updater for MVP. The shell rarely needs changes (LitePaseo and Paseo already auto-update independently inside `D/releases/`). Distribute a single **one-command user-space `install.sh`**; to upgrade the shell later, simply re-run the same script.

1. Build with `nsgo build -target linux_x64` in CI, extract the application payload from the generated `.deb` without installing it, and publish the release tarball/binary + `SHA256SUMS` to GitHub Releases. Verify the ELF runs standalone outside `/opt` and from an arbitrary working directory on stock Fedora Workstation without extra RPMs. (If NSGo requires companion runtime files alongside the ELF, place them under `D/shell/<version>/` and symlink `~/.local/bin/litepaseo-desktop`.)
2. `install.sh` runs strictly as the unprivileged user (refuses `root`), fetches the release asset and verifies its SHA-256 checksum, then atomically installs (or replaces on re-run):
   * Binary at `~/.local/bin/litepaseo-desktop` (0755, same-directory temp + `mv`, safe even if upgrading an existing install once the app is closed).
   * Desktop entry at `$XDG_DATA_HOME/applications/litepaseo-desktop.desktop` (`Type=Application`, `Name=LitePaseo Desktop`, `Terminal=false`, `Categories=Development;`, `Icon=litepaseo-desktop`, absolute `Exec`/`TryExec`, validated with `desktop-file-validate` in CI).
   * Hicolor PNG icons (48, 128, 256 px) under `$XDG_DATA_HOME/icons/hicolor/` (plus `update-desktop-database` / `gtk-update-icon-cache` if present, non-fatal).
   * Never touches `~/.paseo/`, `~/.litepaseo/`, or `D/releases/` during shell reinstall/upgrade.
3. Also support `litepaseo-desktop --install` / `--uninstall` for local dev builds (uninstall removes owned desktop entry, icons and binary only, preserving user data).
4. Optional Phase 2: package-managed builds (`nfpm` RPM/DNF repo, macOS/Windows installers) kept strictly separate from user-space installs.

## 8. Delivery gates

### Phase 1 — daily Fedora use

| Order | Verification and pass condition |
|---|---|
| 1. Prove platform and adapters | In a clean Fedora VM build and extract the pinned NSGo app, launch from GNOME without tray extensions, validate desktop entry, and record dynamic dependencies. In disposable homes capture stopped/running status, process ancestry, SIGTERM behavior, provider and busy/idle fixtures. Block automation on ambiguous results. |
| 2. Qualify upstream features separately | Test empty, populated, renamed and deleted host lists across worker restarts. Race two exchanges and require exactly one success. Reject expired, restarted, revoked, TOTP, missing-peer, mismatched-origin and forwarded requests. Verify normal token, TOTP, cookie CSRF and tunnel sign-in still work. Inspect logs for leaks. Record first supported npm version. |
| 3. Deliver local launch | Fresh **non-sudoer** account, stripped GUI PATH, no Node, Pi available via login shell. Click menu once and see one connected Local host without token copy. Repeat offline with cached runtime. Check default-browser fallback, duplicate launches, xterm input, clipboard, Files, diff and /ui. Closing browser leaves services healthy. Idle Quit leaves zero owned processes. |
| 4. Exercise coexistence | Repeat with external CLI and user units, each service alone and both, incompatible daemon, occupied port and supervisor restart. Compare external PIDs before and after Quit and Apply. Require unchanged ownership and no duplicate starts. |
| 5. Prove recovery | Stage while an agent runs, confirm deferral, then apply idle. Inject incompatible metadata, disk full, failed npm scripts, wrong health version, disconnected Local, process crash and power loss at every journal phase. Require prior pair healthy or explicit safe hold, preserved test data and no repeated rollback. |
| 6. Prove distribution | On a clean stock Fedora Workstation VM as a **non-sudoer** (no `sudo`, no extra `dnf` installs, no FUSE), run `install.sh`, verify GNOME menu launch and `ldd` runtime deps, then re-run `install.sh` with a newer test release to confirm clean in-place upgrade while preserving `~/.paseo/`, `~/.litepaseo/` and `D/releases/`. Record cold/warm launch time, five-minute idle CPU and RSS separately for shell, services and browser on the target machine. |

### Phase 2 — public release

Publish only after repeatable CI verifies checksummed release artifacts, upgrade compatibility across supported versions, uninstall/data retention and a documented tunnel exclusion test. Add release pins UI, optional login startup, tested KDE/X11 and arm64 builds, then independently qualify RPM/DNF, macOS and Windows ownership, update and IPC paths. Evaluate isolated browser profiles or WebView only after testing WebGL terminal, sandbox, dictation, IME and clipboard parity.

## Confirmed operator decisions

- **Dual-platform MVP (Fedora Linux + macOS):** Clean `*_linux.go` / `*_darwin.go` platform adapters from day 1, sharing 90%+ Go core and NSGo native UI (GTK4 on Linux, AppKit on macOS).
- **Non-sudoer user (hard constraint):** Zero `sudo`, zero `dnf`, zero FUSE across install, Node bootstrap, runtime upgrades and shell re-install (user-space `~/.local/bin` on Linux, `~/Applications/LitePaseo Desktop.app` on macOS).
- **`pi`:** Assume already installed and configured; Desktop only preserves login-shell `PATH` for `paseo daemon`.
- **Browser profile:** Shared existing browser profile (`--app=<url>`), fallback to default browser.
- **Runtime updates (`litepaseo` + `@getpaseo/cli`):** Stage in background, apply on next clean launch, with manual "Check for updates" and "Apply" actions.
- **TOTP:** Never enabled by Desktop; local-login refusal only applies as a safety fallback if a user manually enabled TOTP in `~/.litepaseo` for remote use.
- **Shell install & upgrade:** Single user-space `install.sh` (re-run to upgrade); no custom in-app shell self-updater in MVP.
