# LitePaseo Desktop

[![License: MITNC-1.0](https://img.shields.io/badge/License-MITNC--1.0-red.svg)](LICENSE)
[![declauded](https://raw.githubusercontent.com/delip/declauded/main/declauded.svg)](https://github.com/delip/declauded)

A lightweight native desktop launcher, lifecycle manager, and protocol-safe runtime updater for **LitePaseo** + **Paseo**, built with pure Go and [NSGo](https://nsgo.dev/) (v0.7.0).

Supports **Linux** (tested on Fedora Workstation GNOME/Wayland) and **macOS** (Apple Silicon & Intel) — **zero `sudo`**, zero Electron, zero FUSE.

## Highlights

- **Tiny native shell (~15–16 MB):** Uses NSGo (`purego`) for a compact native control/status window (GTK 4 on Linux, AppKit on macOS) and opens the LitePaseo console in your existing Chromium/Chrome/Brave/Edge `--app` window (falling back to default browser).
- **Zero manual `npm install` & zero `sudo`:** Automatically reuses a compatible host Node (`>=24.11.0`) or bootstraps a verified private Node 24 LTS under user space, then installs protocol-compatible `litepaseo` + `@getpaseo/cli` into versioned directories (`~/.local/share/litepaseo-desktop/releases/` on Linux, `~/Library/Application Support/LitePaseo Desktop/data/releases/` on macOS).
- **Works with any local coding agent:** Preserves your login-shell `PATH` so `paseo daemon` automatically finds your installed `pi`, `claude`, `codex`, `git`, etc.
- **Safe coexistence & clean quit:** Attaches cleanly to external services without hijacking them; stops only Desktop-managed services on Quit (with a busy-agent warning if agents are running).
- **Protocol-safe updates with automatic rollback:** Resolves `litepaseo@latest` and its exact `@getpaseo/protocol` version for `@getpaseo/cli`, stages in the background, applies on next clean launch (or on demand), and rolls back automatically if health checks fail.

## Install / Upgrade (User Space, No `sudo`)

From GitHub Releases (re-run the same command anytime to upgrade the desktop shell):

```bash
curl -fsSL https://github.com/txchen/litepaseo-desktop/releases/latest/download/install.sh | bash
```

Or build and install locally from source (Go 1.27.5+, no cgo or GTK `-devel` headers needed):

```bash
go build -ldflags="-s -w" -o ./litepaseo-desktop ./cmd/litepaseo-desktop
./litepaseo-desktop --install
```

- **Linux:** Installs to `~/.local/bin/litepaseo-desktop` + `~/.local/share/applications/litepaseo-desktop.desktop` + hicolor PNG icons.
- **macOS:** Installs to `~/Applications/LitePaseo Desktop.app`.
- **Uninstall:** Run `litepaseo-desktop --uninstall` (preserves user data in `~/.paseo/` and `~/.litepaseo/`).

## Development

```bash
go test ./...
go vet ./...
GOOS=darwin GOARCH=arm64 go build ./cmd/litepaseo-desktop
```

See [`docs/architecture.md`](./docs/architecture.md) for the complete architecture, lifecycle state machine, and integration contracts.

## License

This project is licensed under [MITNC-1.0](LICENSE) (`LicenseRef-MITNC-1.0`).
