# DAMP — Roadmap & Backlog

> Architecture focus: **CLI + Embedded Web Dashboard (`https://damp.test`)**
> Desktop wrapper (Tauri) intentionally retired in favor of a zero-bloat web control plane and Go/Docker core.

---

## ✅ Completed in v0.9 / v1.0 Overhaul

- **Retired Desktop App (`app/`)**: Removed Tauri/React duplicate frontend and tracked binary sidecars. Single web UI served directly by `damp-dashboard` (`//go:embed`).
- **Security Hardening**:
  - Loopback-first port binding (`DAMP_BIND=127.0.0.1` by default) for Caddy, MySQL, PostgreSQL, Redis, PHPMyAdmin, Mailpit, and Dashboard.
  - Locked Caddy admin API to `localhost:2019` inside `damp-caddy`.
  - Fixed `Origin` and `Host` validation in Go API (`https://damp.test` allowed; DNS rebinding blocked; optional `DAMP_DASHBOARD_TOKEN` for remote/Tailscale server mode).
  - Removed AppleScript plaintext `sudo` password prompt (`DAMP_SUDO_PASS`) from `install.sh` and `setup-dns.sh`.
  - Blocked `.local` TLD (`DAMP_TLD=local`) and cleaned up legacy `/etc/resolver/local` to prevent macOS Bonjour/mDNS & WebRTC collisions.
- **Dashboard ↔ CLI Parity**:
  - Unified project initialization (`Dampfile`, PHP version & `document_root` detection, Node/Vite/Next/Astro port detection, accurate Caddy upstream generation).
  - Container tracking via Docker labels (`com.damp.managed=true`, `com.damp.project=<name>`) and `NetworkSettings.Networks` so stopped/crashed containers remain controllable and inspectable.
  - Proper 8-byte Docker multiplexed log stream parser.

---

## 📋 Next Milestones (Post-1.0)

- [ ] **Single Go Binary CLI (`cmd/damp`)**: Migrate remaining Bash commands in `core/bin/damp` into Go subcommands and ship via GoReleaser + `brew tap sistematlan/tools` (matching `mistah`).
- [ ] **Zero-Sudo `*.localhost` Mode**: Allow running DAMP out-of-the-box on `*.localhost` without `dnsmasq`, keeping `damp setup-dns` (`*.test`) as an optional upgrade.
- [ ] **Remote Homelab Mode (`DAMP_BIND=<tailscale-ip>`)**: First-class workflow for running DAMP on a Linux home server while coding from a lightweight laptop.
