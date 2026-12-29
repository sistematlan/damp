<p align="center">
  <img src="docs/assets/mascota-Q4VFY6J4.png" alt="DAMP" width="128">
</p>

<h1 align="center">DAMP v1.0</h1>

<p align="center"><strong>Dynamic Auto-SSL Modern Platform — Hybrid Zero-Docker Native + Optional Container Stack</strong></p>

<p align="center"><a href="https://damp.sistematlan.com">damp.sistematlan.com</a> · <a href="https://damp.sistematlan.com/en/">English Docs</a> · <a href="https://github.com/sistematlan/damp/releases/latest">Download Desktop &amp; CLI</a></p>

<p align="center">
An open-source, hardware-adaptive replacement for <strong>MAMP Pro</strong>, <strong>Laravel Herd</strong>, XAMPP, and WAMP.<br>
Runs PHP (5.6–8.4), Laravel, CodeIgniter 4, Symfony, WordPress, and Node/Vite natively with <strong>0 MB VM overhead</strong> — with per-project toggleable Docker isolation whenever you need it.
</p>

---

## Why DAMP v1.0?

- **⚡ Zero-Docker Native by Default (`0 MB` VM RAM)** — FrankenPHP / Caddy Auto-SSL, shared `ondemand` PHP-FPM pools, native Node/Vite processes, Native Host MySQL/Postgres/Redis, and Native Mailpit run directly on your silicon. Keep OrbStack / Docker Desktop completely closed on 8 GB RAM laptops.
- **🐳 Hybrid Optional Docker per Project** — Need legacy `PHP 5.6` (`php-ancient`) or strict container parity for one specific app? Toggle **`⚡ native` ⇄ `🐳 docker`** per project in 1 click.
- **🖥️ Two Thin Editions, One Engine** —
  - **`DAMP Desktop` (`DAMP.app` on macOS · `DAMP-Desktop.exe` on Windows)**: Native OS window (`WKWebView` / `WebView2`) + live Menubar / System Tray icon (~8 MB, zero Electron).
  - **`damp` Lite (`damp` CLI + Web Control Panel)**: Single static binary (`CGO_ENABLED=0`) for terminal-first workflows, Linux, and chromeless app mode.
- **🧼 MAMP Non-Invasive Mode** — Point DAMP at any existing project folder; zero `Dockerfile`, `docker-compose.yml`, or `Caddyfile` pollution inside your git repository (generated configs live cleanly under `~/.damp/projects/<name>/`, with optional `damp eject`).
- **🧠 3-Tier Hardware-Adaptive Engine + `⚡ Eco / Meet` Mode** — Automatically tunes budgets for **Eco** (≤ 10 GiB RAM), **Balanced** (11–24 GiB), and **Performance** (≥ 25 GiB), plus a 1-click **`⚡ Eco / Meet`** button to park secondary workloads before video calls.
- **🔒 Dual Zero-Sudo HTTPS Domains** — Every project automatically gets both `https://<app>.localhost` (RFC 6761 zero-sudo DNS) and `https://<app>.test`.

---

## Quick Start

### New Installation

```bash
git clone https://github.com/sistematlan/damp.git
cd damp
./install.sh
```

Or download **`DAMP-Desktop-macOS.zip`** (`DAMP.app`), **`DAMP-Desktop-Windows-amd64.exe`**, or the standalone **`damp`** CLI binary directly from [GitHub Releases](https://github.com/sistematlan/damp/releases/latest).

Trust local HTTPS certificates & enable clean port-free `80/443` loopback forwarding once:

```bash
damp up
damp trust
```

### Upgrading from DAMP v0.8 / v0.9 (Docker)

**Do not uninstall or delete your containers manually.** Upgrade in-place and migrate your Docker MySQL databases into Native Host MySQL with automatic `.sql` safety backups in `~/.damp/backups/`:

```bash
brew install go mysql@8.4   # macOS native database runtime (one-time)
damp update                 # builds v1.0 & installs ~/Applications/DAMP.app
damp migrate --prune-images # rescues DBs from damp-db -> Native MySQL & retires old containers
damp up && damp trust       # clean port-free HTTPS & native damp-db loopback alias
```

After `damp migrate`, you can quit OrbStack / Docker Desktop completely (`⌘Q`).

---

## Working with Projects

### Adopt Any Existing Folder (Non-Invasive)

```bash
cd ~/sourcecode/my-laravel-or-ci4-app
damp adopt
```

Or open **`DAMP.app` → Projects → Point to Existing Project Folder**, pick your directory, and click **Add & Start**. Your git status stays 100% clean (`clean-repo`).

### Switch PHP Version or Execution Engine in 1 Click

```bash
damp php my-app 8.2             # Switch PHP version (5.6, 7.4, 8.1, 8.2, 8.3, 8.4)
damp exec-mode my-app native    # Run directly on host (0 MB VM)
damp exec-mode my-app docker    # Run isolated in Docker container
```

### Download Standalone Static Runtimes On-Demand

```bash
damp runtime list
damp runtime install frankenphp
damp runtime install php@8.2
damp runtime install php@7.4
damp runtime install mailpit
```

---

## CLI Reference

```bash
# Desktop & Control Panel
damp                            # Launch Control Panel & open desktop window
damp gui [--browser|--headless] # Open Control Panel in browser or headless server mode
damp shortcut [--remove]        # Install/remove desktop launcher shortcut
damp doctor                     # Diagnose Native Engine, ports, SSL, DNS & optional Docker

# Hybrid Engine & Adaptive Profiles
damp up [profile] [--docker]    # Start Zero-Docker Native servers (profiles: mail, postgres, cache, tools, full)
damp down [--all]               # Stop all servers & workloads to 0 MB RAM
damp restart                    # Restart active servers
damp status                     # Live status, RAM usage & registered projects
damp mode [auto|eco|balanced|performance]
damp eco [keep-project]         # Park idle workloads immediately before video calls
damp migrate [--prune-images]   # Migrate v0.9 Docker DBs to Native MySQL & retire old containers

# Projects
damp adopt [path] [--php 8.3]   # Register existing folder without touching git repo
damp new [template] <name>      # Scaffold new project (frankenphp, node, php-fpm, php-legacy, php-ancient, wordpress)
damp start <name>               # Activate & start a project
damp stop <name>                # Park/stop a project
damp list                       # List all registered projects
damp eject [name]               # Export Dockerfile, docker-compose.yml & Dampfile into repo

# Databases & SSL/DNS
damp databases                  # List MySQL databases
damp create-db <name>           # Create database
damp drop-db <name>             # Drop database
damp export <name> [out.sql]    # Export SQL dump (works natively without Docker)
damp import <name> <file.sql>   # Import SQL dump
damp trust                      # Trust local Root CA & enable port-free 80/443 HTTPS
damp setup-dns                  # Configure optional wildcard *.test host DNS (dnsmasq)
```

---

## Supported Platforms

| Platform | Editions | Default Engine |
| --- | --- | --- |
| **macOS 12+** (Apple Silicon & Intel) | `DAMP.app` (Cocoa `WKWebView` + Menubar) & `damp` CLI | Zero-Docker Native + Optional OrbStack / Docker Desktop |
| **Windows 10/11** (x64) | `DAMP-Desktop.exe` (Win32 Tray + `WebView2`) & `damp.exe` CLI | Native Host / WSL2 + Optional Docker Desktop |
| **Linux** (x64 & ARM64) | `damp` CLI + Chromeless Desktop App Mode | Zero-Docker Native + Optional Docker Engine |

## License

MIT — see [LICENSE](LICENSE).
