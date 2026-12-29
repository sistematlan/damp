#!/bin/bash
# =============================================================
#  DAMP Installer
#  Dockerized Auto-SSL Modern Platform
# =============================================================
set -euo pipefail

GREEN="\033[0;32m"
YELLOW="\033[0;33m"
RED="\033[0;31m"
BOLD="\033[1m"
DIM="\033[2m"
NC="\033[0m"

# Resolve real path even if called via symlink
SOURCE="${BASH_SOURCE[0]}"
while [ -h "$SOURCE" ]; do
  DIR="$( cd -P "$( dirname "$SOURCE" )" && pwd )"
  SOURCE="$(readlink "$SOURCE")"
  [[ $SOURCE != /* ]] && SOURCE="$DIR/$SOURCE"
done
BIN_DIR="$( cd -P "$( dirname "$SOURCE" )" && pwd )"
DAMP_CORE="$(cd "$BIN_DIR/.." && pwd)"
DAMP_ROOT="$(cd "$DAMP_CORE/.." && pwd)"
cd "$DAMP_CORE"

TOTAL_STEPS=7
STEP=0

step() {
  STEP=$((STEP + 1))
  echo ""
  echo -e "${BOLD}[${STEP}/${TOTAL_STEPS}]${NC} $1"
}

# ── Header ─────────────────────────────────────────────
echo ""
echo -e "${BOLD}  DAMP Installer${NC} ${DIM}v$(cat "$DAMP_ROOT/VERSION" 2>/dev/null || echo "1.0.0")${NC}"
echo -e "  ${DIM}Hybrid Zero-Docker Native + Optional Container Web Stack${NC}"
echo "  ────────────────────────────────────────"

# ── Detect OS ──────────────────────────────────────────
OS="unknown"
if [[ "$OSTYPE" == "darwin"* ]]; then
  OS="macos"
elif [[ "$OSTYPE" == "linux"* ]]; then
  OS="linux"
fi

# ── 1. Check Native Engine & Optional Docker ──────────
step "Checking runtimes (Docker is now optional!)..."

if command -v docker &>/dev/null && docker info &>/dev/null; then
  echo -e "${GREEN}  Optional Docker runtime detected (running).${NC}"
elif command -v docker &>/dev/null; then
  echo -e "${DIM}  Optional Docker installed (parked — 0 MB VM RAM).${NC}"
else
  echo -e "${DIM}  No Docker installed — DAMP v1.0 runs 100% natively without Docker.${NC}"
fi

# ── 2. Setup .env ─────────────────────────────────────
step "Setting up configuration..."

if [ ! -f .env ]; then
  cp .env.example .env
  echo -e "${GREEN}  .env created from template.${NC}"
else
  echo -e "${DIM}  .env already exists, keeping current config.${NC}"
fi

# Guard against dangerous DAMP_TLD=local or legacy 127.0.0.1: inside *_PORT from older configs
if grep -qE '^[A-Z_]+_PORT=127\.0\.0\.1:' .env 2>/dev/null; then
  if [ "$OS" = "macos" ]; then
    sed -i '' -E 's/^([A-Z_]+_PORT)=127\.0\.0\.1:/\1=/' .env
  else
    sed -i -E 's/^([A-Z_]+_PORT)=127\.0\.0\.1:/\1=/' .env
  fi
fi
if grep -qE '^DAMP_TLD=["'\'']?local["'\'']?$' .env 2>/dev/null; then
  echo -e "${YELLOW}  Migrating DAMP_TLD=local → DAMP_TLD=test (.local conflicts with macOS mDNS/WebRTC).${NC}"
  if [ "$OS" = "macos" ]; then
    sed -i '' 's/^DAMP_TLD=.*/DAMP_TLD=test/' .env
  else
    sed -i 's/^DAMP_TLD=.*/DAMP_TLD=test/' .env
  fi
fi

set -a
source .env
set +a
TLD="${DAMP_TLD:-test}"

# WSL2: enable Windows drive access
if grep -qi microsoft /proc/version 2>/dev/null; then
  if [ ! -f docker-compose.override.yml ] && [ -f docker-compose.wsl.yml ]; then
    cp docker-compose.wsl.yml docker-compose.override.yml
    echo -e "${GREEN}  WSL2 detected — enabled Windows drive access (/mnt).${NC}"
  fi
fi

# ── 3. Build Host Engine & Ensure Native Web Runtime ──
step "Building DAMP Control Panel & Native Engine..."
if command -v go &>/dev/null && [ -f "$DAMP_ROOT/go.mod" ]; then
  (cd "$DAMP_ROOT" && CGO_ENABLED=0 go build -ldflags="-s -w" -o "$DAMP_ROOT/bin/damp" .)
  echo -e "${GREEN}  Built bin/damp.${NC}"
  if [ "$OS" = "macos" ] && [ -f "$DAMP_ROOT/scripts/bundle-macos-app.sh" ] && command -v clang &>/dev/null; then
    bash "$DAMP_ROOT/scripts/bundle-macos-app.sh" --install || true
  fi
fi

if [ -x "$DAMP_ROOT/bin/damp" ]; then
  if ! command -v frankenphp &>/dev/null && [ ! -x "$HOME/.damp/runtimes/bin/frankenphp" ]; then
    echo -e "${DIM}  Downloading standalone FrankenPHP (Caddy Auto-SSL + PHP 8.4)...${NC}"
    "$DAMP_ROOT/bin/damp" runtime install frankenphp || true
  fi
  "$DAMP_ROOT/bin/damp" up || true
fi

# ── 4. Check Native MySQL Hint ────────────────────────
step "Checking database runtime..."
if command -v mysqld &>/dev/null || [ -x /opt/homebrew/opt/mysql@8.4/bin/mysqld ] || [ -x /usr/local/opt/mysql@8.4/bin/mysqld ]; then
  echo -e "${GREEN}  Native Host MySQL detected.${NC}"
else
  echo -e "${YELLOW}  Tip: install native MySQL ('brew install mysql@8.4') to run databases with 0 MB Docker VM RAM.${NC}"
fi

# ── 5. Privilege check for SSL, DNS & PATH ───────────
echo ""
echo -e "${DIM}  Administrator privileges (sudo) are needed once to trust Caddy's local SSL${NC}"
echo -e "${DIM}  certificate, configure wildcard *.${TLD} DNS, and link 'damp' into /usr/local/bin.${NC}"
SUDO_READY=false
if sudo -v 2>/dev/null; then
  SUDO_READY=true
else
  echo -e "${YELLOW}  Skipping sudo steps. You can run 'damp trust' and 'damp setup-dns' later.${NC}"
fi

# ── 5. SSL Certificate ───────────────────────────────
step "Setting up HTTPS..."
if $SUDO_READY && bash "$BIN_DIR/trust-cert.sh"; then
  echo -e "${GREEN}  HTTPS configured — no browser warnings.${NC}"
else
  echo -e "${YELLOW}  Run ${BOLD}damp trust${NC}${YELLOW} manually later to trust local HTTPS certificates.${NC}"
fi

# ── 6. DNS ────────────────────────────────────────────
step "Configuring DNS..."
if $SUDO_READY && [ -f "$BIN_DIR/setup-dns.sh" ]; then
  bash "$BIN_DIR/setup-dns.sh"
else
  echo -e "${YELLOW}  Run ${BOLD}damp setup-dns${NC}${YELLOW} manually later for automatic *.${TLD} resolution.${NC}"
fi

# ── 7. Add damp to PATH ──────────────────────────────
step "Installing damp command..."

DAMP_BIN="$BIN_DIR/damp"
if [ -L /usr/local/bin/damp ] && [ "$(readlink /usr/local/bin/damp)" = "$DAMP_BIN" ]; then
  echo -e "${DIM}  damp is already installed at /usr/local/bin/damp${NC}"
elif $SUDO_READY && sudo mkdir -p /usr/local/bin && sudo ln -sf "$DAMP_BIN" /usr/local/bin/damp 2>/dev/null; then
  echo -e "${GREEN}  damp is now available globally.${NC}"
else
  echo -e "${YELLOW}  Could not link /usr/local/bin/damp. Add ${BIN_DIR} to your PATH.${NC}"
fi

# ── Done ──────────────────────────────────────────────
echo ""
echo "  ────────────────────────────────────────"
echo -e "${GREEN}${BOLD}  DAMP is ready!${NC}"
echo ""
echo -e "  ${BOLD}Core Services:${NC}"
echo -e "    Dashboard   ${DIM}→${NC} ${BOLD}https://damp.${TLD}${NC}      ${DIM}http://localhost:${DASHBOARD_PORT:-9200}${NC}"
echo -e "    MySQL 8.4   ${DIM}→${NC} localhost:${DB_PORT:-3306}  ${DIM}(root/${DB_ROOT_PASSWORD:-root})${NC}"
echo ""
echo -e "  ${BOLD}Optional Profiles (on-demand):${NC}"
echo -e "    ${DIM}damp up postgres${NC}  → PostgreSQL 16 (localhost:${PG_PORT:-5432})"
echo -e "    ${DIM}damp up cache${NC}     → Redis 7       (localhost:${REDIS_PORT:-6379})"
echo -e "    ${DIM}damp up tools${NC}     → PHPMyAdmin    (https://pma.${TLD})"
echo -e "    ${DIM}damp up mail${NC}      → Mailpit       (https://mail.${TLD})"
echo ""
echo -e "  ${BOLD}Next steps:${NC}"
echo -e "    ${GREEN}cd your-app && damp init${NC}   Adopt an existing project"
echo -e "    ${GREEN}damp new my-project${NC}        Create a new project from template"
echo -e "    ${GREEN}damp help${NC}                  See all commands"
echo ""
