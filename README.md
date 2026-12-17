# LitePaseo Desktop

A lightweight native desktop launcher, lifecycle manager, and auto-updater for **LitePaseo** + **Paseo**, built with [NSGo](https://nsgo.dev/).

## Goal

Make running LitePaseo locally on a desktop machine (starting with **Fedora Linux**, expanding to Linux/macOS/Windows) feel like opening a native app:

- One click starts `paseo daemon` and `litepaseo`, connects them automatically, and opens the lightweight LitePaseo web UI without manual token copy-paste or host configuration.
- Zero background drain when not in use (clean shutdown on quit for machines that aren't always on).
- Painless, protocol-safe upgrades for `litepaseo`, `@getpaseo/cli` (Paseo), and the desktop shell itself — no AppImage/FUSE friction or manual `sudo dnf upgrade` loops.

See [`DESIGN_BRIEF.md`](./DESIGN_BRIEF.md) for full product context, architectural direction, and open design questions.
