#!/bin/bash
# =============================================================
#  DAMP — Trust Local HTTPS CA & Enable Clean Port-Free 80/443
#  Supports both Zero-Docker Native FrankenPHP/Caddy and Docker Caddy
#  on macOS, Linux (Debian/Ubuntu, RHEL/Fedora), and WSL2.
# =============================================================
set -euo pipefail

GREEN="\033[0;32m"
YELLOW="\033[0;33m"
RED="\033[0;31m"
DIM="\033[2m"
BOLD="\033[1m"
NC="\033[0m"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [ -f "$SCRIPT_DIR/../.env" ]; then
  set -a
  source "$SCRIPT_DIR/../.env"
  set +a
fi
DAMP_TLD="${DAMP_TLD:-test}"

CERT_PATH="/tmp/damp-caddy-root-ca.crt"
NATIVE_CA="${HOME}/.damp/caddy-data/caddy/pki/authorities/local/root.crt"

echo -e "${BOLD}DAMP — Local SSL Trust & Port-Free HTTPS Setup${NC}"
echo ""

# 1. Locate Root CA from Native FrankenPHP/Caddy first, then Docker fallback
if [ -f "$NATIVE_CA" ]; then
  echo -e "${GREEN}Found Native FrankenPHP/Caddy Root CA:${NC} $NATIVE_CA"
  cp "$NATIVE_CA" "$CERT_PATH"
elif command -v docker &>/dev/null && docker cp "damp-caddy:/data/caddy/pki/authorities/local/root.crt" "$CERT_PATH" 2>/dev/null; then
  echo "Extracted Root CA from Docker damp-caddy."
else
  echo -e "${RED}Could not locate DAMP Root CA yet.${NC}"
  echo -e "Run ${BOLD}damp up${NC} first so FrankenPHP/Caddy generates its local certificate, then re-run ${BOLD}damp trust${NC}."
  exit 1
fi

openssl x509 -in "$CERT_PATH" -noout -subject -dates 2>/dev/null || true
echo ""

# ── macOS: System Keychain Trust + Loopback pf 80->8480 / 443->8443 ──
if [[ "$OSTYPE" == "darwin"* ]]; then
  echo "1/2 Installing CA in macOS System Keychain (requires sudo once)..."
  sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain "$CERT_PATH"

  echo "2/2 Configuring loopback port forwarding (80 → 8480, 443 → 8443) so servers run unprivileged..."
  sudo tee /etc/pf.anchors/com.damp >/dev/null <<'PFEOF'
rdr pass on lo0 inet proto tcp from any to 127.0.0.1 port 80 -> 127.0.0.1 port 8480
rdr pass on lo0 inet proto tcp from any to 127.0.0.1 port 443 -> 127.0.0.1 port 8443
PFEOF

  if ! grep -q 'com.damp' /etc/pf.conf 2>/dev/null; then
    sudo cp /etc/pf.conf /etc/pf.conf.damp.bak
    sudo python3 - <<'PYEOF'
path = "/etc/pf.conf"
with open(path, "r") as f:
    lines = f.readlines()

out = []
inserted_rdr = False
for ln in lines:
    out.append(ln)
    if not inserted_rdr and ln.strip().startswith('rdr-anchor "com.apple/*"'):
        out.append('rdr-anchor "com.damp"\n')
        inserted_rdr = True
    if ln.strip().startswith('load anchor "com.apple"'):
        out.append('load anchor "com.damp" from "/etc/pf.anchors/com.damp"\n')

if not inserted_rdr:
    out.append('\nrdr-anchor "com.damp"\nload anchor "com.damp" from "/etc/pf.anchors/com.damp"\n')

with open(path, "w") as f:
    f.writelines(out)
PYEOF
  fi

  sudo pfctl -ef /etc/pf.conf >/dev/null 2>&1 || sudo pfctl -f /etc/pf.conf >/dev/null 2>&1 || true

  sudo tee /Library/LaunchDaemons/com.sistematlan.damp.pf.plist >/dev/null <<'PLISTEOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.sistematlan.damp.pf</string>
  <key>ProgramArguments</key>
  <array>
    <string>/sbin/pfctl</string>
    <string>-ef</string>
    <string>/etc/pf.conf</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
</dict>
</plist>
PLISTEOF
  sudo chmod 644 /Library/LaunchDaemons/com.sistematlan.damp.pf.plist

# ── Linux / WSL2 ───────────────────────────────────────
elif [[ "$OSTYPE" == "linux"* ]]; then
  echo "Installing CA system-wide (requires sudo)..."
  if [ -d /usr/local/share/ca-certificates ]; then
    sudo cp "$CERT_PATH" /usr/local/share/ca-certificates/caddy-local.crt
    sudo update-ca-certificates
  elif [ -d /etc/pki/ca-trust/source/anchors ]; then
    sudo cp "$CERT_PATH" /etc/pki/ca-trust/source/anchors/caddy-local.crt
    sudo update-ca-trust
  fi

  if command -v setcap &>/dev/null; then
    for bin in "${HOME}/.damp/runtimes/bin/frankenphp" "${HOME}/.damp/runtimes/bin/caddy" "/usr/local/bin/frankenphp" "/usr/bin/caddy"; do
      if [ -f "$bin" ]; then
        sudo setcap 'cap_net_bind_service=+ep' "$bin" 2>/dev/null || true
      fi
    done
  fi

  if grep -qi microsoft /proc/version 2>/dev/null; then
    CP_CERT="/home/$(whoami)/damp-caddy-root-ca.crt"
    cp "$CERT_PATH" "$CP_CERT"
    WIN_CERT=$(wslpath -w "$CP_CERT" 2>/dev/null || echo "")
    if [ -n "$WIN_CERT" ]; then
      powershell.exe -NoProfile -Command "Start-Process powershell -ArgumentList '-NoProfile', '-Command', \"Import-Certificate -FilePath '$WIN_CERT' -CertStoreLocation 'Cert:\\LocalMachine\\Root'\" -Verb RunAs -Wait" 2>/dev/null || true
    fi
    rm -f "$CP_CERT"
  fi
fi

rm -f "$CERT_PATH"

# Ensure Docker service hostnames (damp-db, damp-redis, damp-postgres, damp-mailpit)
# also resolve to 127.0.0.1 on the host so existing .env files work natively with zero edits.
if [ -f /etc/hosts ] && ! grep -q 'damp-db' /etc/hosts 2>/dev/null; then
  echo "Adding local loopback aliases (damp-db, damp-redis, damp-postgres, damp-mailpit) to /etc/hosts..."
  echo "127.0.0.1 damp-db damp-redis damp-postgres damp-mailpit # DAMP Native Zero-Docker compatibility" | sudo tee -a /etc/hosts >/dev/null || true
fi

echo ""
echo -e "${GREEN}✔ Done! Clean port-free https://<app>.localhost and https://<app>.${DAMP_TLD} are now trusted.${NC}"
