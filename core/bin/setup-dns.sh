#!/bin/bash
# =============================================================
#  DAMP — Setup DNS Resolver for *.${DAMP_TLD:-test}
#  Supports: macOS, Linux (systemd-resolved, NetworkManager), WSL2
#
#  Strategy: install dnsmasq natively on the host so DNS queries
#  never cross a Docker/VM boundary.
# =============================================================
set -euo pipefail

GREEN="\033[0;32m"
YELLOW="\033[0;33m"
RED="\033[0;31m"
BOLD="\033[1m"
DIM="\033[2m"
NC="\033[0m"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [ -f "$SCRIPT_DIR/../.env" ]; then
  set -a
  source "$SCRIPT_DIR/../.env"
  set +a
fi

TLD="${DAMP_TLD:-test}"

if [ "$TLD" = "local" ]; then
  echo -e "${RED}${BOLD}Refusing to configure DAMP_TLD=local.${NC}"
  echo "The '.local' domain is reserved for multicast DNS (macOS Bonjour / Avahi)"
  echo "and WebRTC ICE candidates (Google Meet). Hijacking '.local' breaks local networking."
  echo ""
  echo -e "Set ${BOLD}DAMP_TLD=test${NC} in core/.env and run ${BOLD}damp setup-dns${NC} again."
  exit 1
fi

RESOLVE_IP="127.0.0.1"
if [ -n "${DAMP_BIND:-}" ] && [ "${DAMP_BIND}" != "0.0.0.0" ] && [ "${DAMP_BIND}" != "127.0.0.1" ]; then
  RESOLVE_IP="${DAMP_BIND}"
fi

echo -e "${BOLD}DAMP — DNS Resolver Setup${NC}"
echo -e "${DIM}Wildcard *.${TLD} → ${RESOLVE_IP} (requires sudo)${NC}"
echo ""

if ! sudo -v; then
  echo -e "${RED}Administrator privileges required. Aborting.${NC}"
  exit 1
fi

# ── Helpers ────────────────────────────────────────────────────

write_dnsmasq_conf() {
  local conf_dir="$1"
  local conf_file="${conf_dir}/damp.conf"
  sudo mkdir -p "$conf_dir"
  printf '# DAMP — wildcard DNS\n# All *.%s resolve to %s\naddress=/.%s/%s\n' \
    "$TLD" "$RESOLVE_IP" "$TLD" "$RESOLVE_IP" | sudo tee "$conf_file" > /dev/null
  echo -e "${GREEN}✓ Written: ${conf_file}${NC}"
}

install_dnsmasq_linux() {
  if command -v dnsmasq &>/dev/null; then
    echo -e "${GREEN}✓ dnsmasq already installed${NC}"
    return
  fi
  echo "Installing dnsmasq..."
  if command -v apt-get &>/dev/null; then
    sudo apt-get update -qq && sudo apt-get install -y dnsmasq
  elif command -v dnf &>/dev/null; then
    sudo dnf install -y dnsmasq
  elif command -v pacman &>/dev/null; then
    sudo pacman -Sy --noconfirm dnsmasq
  else
    echo -e "${RED}Cannot install dnsmasq automatically. Install it manually and re-run.${NC}"
    exit 1
  fi
}

restart_dnsmasq_linux() {
  if command -v systemctl &>/dev/null && systemctl is-system-running &>/dev/null 2>&1; then
    sudo systemctl enable dnsmasq
    sudo systemctl restart dnsmasq
  elif command -v service &>/dev/null; then
    sudo service dnsmasq restart
  else
    echo -e "${YELLOW}Could not start dnsmasq automatically. Start it manually: sudo dnsmasq${NC}"
  fi
}

# ── macOS ──────────────────────────────────────────────────────
if [[ "$OSTYPE" == "darwin"* ]]; then
  echo "Detected: macOS"
  echo ""

  # Heal legacy /etc/resolver/local created by older DAMP versions
  if [ -f /etc/resolver/local ] && grep -q "127.0.0.1" /etc/resolver/local 2>/dev/null; then
    echo -e "${YELLOW}Removing legacy /etc/resolver/local (prevents mDNS/WebRTC conflicts)...${NC}"
    sudo rm -f /etc/resolver/local
  fi

  # 1. Install dnsmasq via Homebrew if missing
  if ! command -v dnsmasq &>/dev/null; then
    if command -v brew &>/dev/null; then
      echo "Installing dnsmasq via Homebrew..."
      brew install dnsmasq
    else
      echo -e "${RED}Homebrew not found. Install it from https://brew.sh and re-run.${NC}"
      exit 1
    fi
  else
    echo -e "${GREEN}✓ dnsmasq already installed${NC}"
  fi

  # 2. Write damp.conf into dnsmasq's drop-in directory and ensure conf-dir is active
  BREW_PREFIX="$(brew --prefix)"
  DNSMASQ_MAIN="${BREW_PREFIX}/etc/dnsmasq.conf"
  DNSMASQ_CONFD="${BREW_PREFIX}/etc/dnsmasq.d"
  if [ -f "$DNSMASQ_MAIN" ] && ! grep -q "^conf-dir=${DNSMASQ_CONFD}" "$DNSMASQ_MAIN" 2>/dev/null; then
    printf '\nconf-dir=%s/,*.conf\n' "$DNSMASQ_CONFD" | sudo tee -a "$DNSMASQ_MAIN" > /dev/null
  fi
  write_dnsmasq_conf "$DNSMASQ_CONFD"

  # 3. Start / restart dnsmasq as a system service (binds to :53)
  echo "Starting dnsmasq service..."
  sudo brew services restart dnsmasq
  echo -e "${GREEN}✓ dnsmasq service running${NC}"

  # 4. Point macOS resolver for the TLD at 127.0.0.1
  echo "Creating /etc/resolver/${TLD}..."
  sudo mkdir -p /etc/resolver
  printf 'nameserver 127.0.0.1\n' | sudo tee "/etc/resolver/${TLD}" > /dev/null
  sudo dscacheutil -flushcache 2>/dev/null || true
  sudo killall -HUP mDNSResponder 2>/dev/null || true
  echo -e "${GREEN}✓ /etc/resolver/${TLD} created and DNS cache flushed${NC}"

  echo ""
  echo -e "${GREEN}${BOLD}Done!${NC} All *.${TLD} domains resolve to ${RESOLVE_IP}."
  echo -e "${DIM}Test: ping damp.${TLD}${NC}"

# ── Linux / WSL2 ───────────────────────────────────────────────
elif [[ "$OSTYPE" == "linux"* ]]; then

  IS_WSL2=false
  if grep -qi microsoft /proc/version 2>/dev/null; then
    IS_WSL2=true
    echo "Detected: WSL2"
  else
    echo "Detected: Linux"
  fi
  echo ""

  install_dnsmasq_linux
  write_dnsmasq_conf "/etc/dnsmasq.d"

  if command -v systemctl &>/dev/null && \
     systemctl is-active --quiet systemd-resolved 2>/dev/null; then
    echo "Disabling systemd-resolved stub listener (conflicts on port 53)..."
    sudo mkdir -p /etc/systemd/resolved.conf.d
    printf '[Resolve]\nDNSStubListener=no\n' | \
      sudo tee /etc/systemd/resolved.conf.d/no-stub.conf > /dev/null
    sudo systemctl restart systemd-resolved
    echo -e "${GREEN}✓ systemd-resolved stub disabled${NC}"
  fi

  if $IS_WSL2; then
    WSL_CONF="/etc/wsl.conf"
    if ! grep -q "generateResolvConf" "$WSL_CONF" 2>/dev/null; then
      echo "Disabling WSL2 auto-generated resolv.conf..."
      printf '\n[network]\ngenerateResolvConf = false\n' | sudo tee -a "$WSL_CONF" > /dev/null
    fi
    printf 'nameserver 127.0.0.1\nnameserver 1.1.1.1\n' | sudo tee /etc/resolv.conf > /dev/null
    echo -e "${GREEN}✓ resolv.conf set to use local dnsmasq (with 1.1.1.1 fallback)${NC}"

  elif command -v resolvectl &>/dev/null; then
    echo "Configuring systemd-resolved split DNS for *.${TLD}..."
    sudo mkdir -p /etc/systemd/resolved.conf.d
    printf '[Resolve]\nDNS=127.0.0.1\nDomains=~%s\n' "$TLD" | \
      sudo tee /etc/systemd/resolved.conf.d/damp.conf > /dev/null
    sudo systemctl restart systemd-resolved
    echo -e "${GREEN}✓ systemd-resolved split DNS configured${NC}"

  elif command -v nmcli &>/dev/null; then
    write_dnsmasq_conf "/etc/NetworkManager/dnsmasq.d"
    sudo systemctl restart NetworkManager 2>/dev/null || true
    echo -e "${GREEN}✓ NetworkManager restarted${NC}"

  else
    echo -e "${YELLOW}Could not detect DNS manager.${NC}"
    echo "Add individual entries with: damp add-host <domain>"
  fi

  restart_dnsmasq_linux
  echo -e "${GREEN}✓ dnsmasq running${NC}"

  echo ""
  echo -e "${GREEN}${BOLD}Done!${NC} All *.${TLD} domains resolve to ${RESOLVE_IP}."
  if $IS_WSL2; then
    echo -e "${YELLOW}Restart WSL2 (wsl --shutdown) for wsl.conf changes to take effect.${NC}"
  fi

else
  echo -e "${RED}Unsupported OS: $OSTYPE${NC}"
  echo "DAMP supports macOS, Linux, and WSL2."
  exit 1
fi
