# LitePaseo Desktop — Design Brief

## 1. Background & Motivation

- **LitePaseo** (`/home/txchen/code/txchen/litepaseo`, npm package `litepaseo`, currently `0.20.1`, requires Node `>=24.11.0`) is a lightweight web console for **Paseo** (`@getpaseo/cli`, currently `0.21.1`).
  - Its web UI uses **91–95% less browser CPU** and **55–73% less memory** than the official Paseo web UI, with a tiny BFF overhead (**0.03%–0.68%** of one logical core).
  - It already includes Interactive UI (`/ui` sandboxed ```` ```app ```` views), Git diff/commit/PR, Files viewer, xterm terminal, Kanban board, and Host settings — **with zero Paseo daemon plugins required**.
- **Immediate target user**: A family member's **Fedora Linux desktop** (non-always-on personal machine, running Pi + Paseo locally).
  - Official Paseo Desktop on Fedora ships as `.AppImage` (poor GNOME/KDE integration, FUSE friction, manual re-download) or `.rpm` (annoying manual `sudo dnf upgrade` on every release), and bundles a heavy UI that burns CPU and wants plugins.
- **Broader product goal**: Lower the adoption barrier for LitePaseo. Today LitePaseo looks like an ops-heavy self-hosted server tool (install Node 24+, start Paseo, start LitePaseo, copy `litepaseo token`, configure Hosts, add Cloudflare Tunnel). A zero-config local desktop app turns the story into: *"Double-click to get a fast, low-CPU local AI coding console; add remote access later if you want."*

## 2. Agreed Architectural Direction

### 2.1 Native Shell: NSGo (`https://nsgo.dev/`)
- Pure Go cross-platform native UI framework (`https://github.com/nsgo-dev/nsgo`).
- Provides native desktop windows, system tray (`desktop.NewTray`), `nsgo.StartHidden()`, `desktop.SetLaunchAtLogin`, `desktop.Restart()`, `cx.OpenURL`, native `core.WebView` (isolated `DataStore`), installers, and signed auto-updates (`nsgo-update.yaml`).
- **Separate repository** (`litepaseo-desktop`) from `litepaseo` so Go/NSGo toolchains, GitHub Release binary tags, and NSGo auto-update feeds stay completely decoupled from `litepaseo`'s frequent npm releases.

### 2.2 Presentation Strategy ("Option B": Native Control Shell + Browser App Window)
- **Primary UI launch mode**: Open LitePaseo in a chromeless standalone browser window via installed Chromium/Chrome/Brave/Edge (`--app=<url>`), falling back to default system browser (`cx.OpenURL`).
  - Avoids Linux WebKitGTK GPU/Wayland/NVIDIA/Fcitx5/WebGL quirks while keeping 100% compatibility with LitePaseo's `xterm.js` WebGL, `/__genui-sandbox`, dictation `AudioContext`/WebSocket, clipboard, etc.
  - Optional future setting: let users toggle opening inside NSGo's embedded `core.WebView` if desired.
- **Important Fedora Desktop UX Constraint**:
  - **Fedora GNOME** hides system tray icons by default (unlike KDE).
  - Therefore, the NSGo app **must NOT be tray-only**. It should have a clean, compact native **Control / Status window** (running status, versions, Open UI, Check/Apply Updates, Logs, Quit & Stop Services) and treat tray minimization as an optional capability when supported/enabled.

### 2.3 Private User-Space Runtime & Lifecycle
- Avoid `npm install -g` (root permissions `EACCES`, old distro Node, GUI `.desktop` missing `nvm`/`mise` `PATH`).
- Manage a private runtime under user space (e.g. `~/.local/share/litepaseo-desktop/`):
  - `node/` — auto-bootstrap official Node `>=24.11` (e.g. Node 24 LTS / 26) if the host lacks a compatible Node binary.
  - `releases/<release-id>/` — versioned installations of `litepaseo` and `@getpaseo/cli` (and optionally Pi).
  - `current` symlink — atomic switch on upgrade, instant rollback on failure.
- Keep user data in standard `~/.paseo/` and `~/.litepaseo/` untouched across upgrades and rollbacks.
- **Environment `PATH` handling**: On Linux GUI launch, resolve the user's login-shell `PATH` (e.g., `$SHELL -lc 'printf %s "$PATH"'`) and prepend managed `node/bin` so `paseo daemon` can reliably find `pi`, `git`, and local toolchains.
- **On-demand lifecycle**: Designed for non-always-on desktops — launch starts `paseo daemon` + `litepaseo`; quitting the app cleanly stops managed services (with an option to keep running or warn if agents are actively running).

### 2.4 Protocol-Safe Version & Auto-Update System
Both `litepaseo` and `@getpaseo/cli` evolve frequently, and `litepaseo` pins its supported Paseo protocol version in `package.json` (`dependencies["@getpaseo/protocol"]`, currently `0.21.1`).

- **Default upgrade strategy ("Compatible Latest")**:
  1. Query npm registry for `litepaseo@latest`.
  2. Read its `dependencies["@getpaseo/protocol"]` to determine the compatible `@getpaseo/cli` target version (avoiding blind `@getpaseo/cli@latest` upgrades that break protocol compatibility).
  3. Install into a fresh `releases/<id>/` directory in the background without disrupting running sessions.
  4. Check for active/running agents before restarting; prompt or wait if busy.
  5. Stop `litepaseo` → stop `paseo daemon` → flip `current` symlink → start new `paseo daemon` → start new `litepaseo` → health check (`/api/health`).
  6. **Automatic rollback**: If health checks fail within timeout, flip `current` back to previous release and restart it.
- **Advanced controls**: Manual version selection / pinning, individual upgrade visibility for LitePaseo, Paseo (and optionally Pi), one-click rollback.

### 2.5 Fedora-First Distribution & Shell Self-Update
- Avoid forcing Fedora users into `.AppImage` (FUSE/menu integration pain) or manual `.rpm` (`sudo dnf upgrade` every update).
- **Primary Linux install/update flow**:
  - User-space install via `install.sh` (or binary `--install`): places binary in `~/.local/bin/litepaseo-desktop`, icons in `~/.local/share/icons/hicolor/`, desktop entry in `~/.local/share/applications/litepaseo-desktop.desktop`.
  - **In-place self-update** (zero `sudo`, zero FUSE): verify signed release binary from GitHub Releases, atomically replace `~/.local/bin/litepaseo-desktop`, and `desktop.Restart()`.
- **Optional future distribution**: CI-built `.rpm` via `nfpm` published to a static DNF repo / Fedora COPR, plus `.deb` / macOS `.dmg` / Windows setup via NSGo.

## 3. Expected Contract Boundary with `litepaseo` Repo

The `litepaseo` repo (`/home/txchen/code/txchen/litepaseo`) should remain completely unaware of NSGo, providing only small, generic local-mode primitives:

1. **Auto-attach local Paseo host**: Optional flag/env (e.g., `LITEPASEO_AUTO_LOCAL_HOST=1`) that registers the local `~/.paseo` daemon as `Local` when `store.hosts()` is empty.
2. **Loopback one-time login ticket**: A short-lived (e.g. 30s), single-use, loopback-only (non-proxied) auth ticket issued via control socket / CLI so the desktop app can open an authenticated browser window without exposing or manually copying the long-lived access token — preserving full security if the user later exposes LitePaseo via Cloudflare Tunnel/Access.

## 4. Open Questions to Resolve in the Design Phase

1. **Exact architecture & module layout** of `litepaseo-desktop` (NSGo app shell, supervisor/lifecycle manager, runtime & npm updater, browser window launcher, Fedora user-space installer & self-updater).
2. **Should `pi` (and/or other coding agent CLIs) also be managed/upgraded by the app**, or detected from the user environment with optional install/update?
3. **Existing daemon coexistence**: What happens if the user already started `paseo daemon` or `litepaseo` from the CLI or `systemd --user` before opening `litepaseo-desktop`? (Attach vs adopt vs warn, and what should "Quit" stop?)
4. **Browser `--app` window behavior**: Dedicated `--user-data-dir` vs shared Chrome profile (tradeoff: window-close detection & custom icon/WM_CLASS vs sharing existing extensions/logins/memory).
5. **Exact contract specification** for the 2 small local-mode additions needed in `/home/txchen/code/txchen/litepaseo`.
6. **NSGo Linux build & update verification**: Verify NSGo's Linux build requirements, `desktop.NewTray` / GNOME behavior, and whether NSGo's built-in `updates:` flow directly supports user-space binary replacement on Fedora or needs a small custom wrapper around NSGo's signed `nsgo-update.yaml`.
7. **Phased MVP plan & acceptance criteria** (Phase 1: Fedora local MVP for daily use; Phase 2: public release polish & cross-platform installers).
