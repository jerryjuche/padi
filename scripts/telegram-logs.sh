#!/bin/sh
# telegram-logs.sh - one snapshot of the running padi stack.
#
#   sudo sh /srv/agent/src/scripts/telegram-logs.sh
#
# Prints: container state, the tail of the gateway log, every staged upload in
# the workspaces, and which settings are present in deploy/.env. It never
# prints a secret value, only whether a key is set (CONTRACT.md: secrets stay
# in mode-600 files and out of logs).
set -eu

SRC=${AGENT_SRC:-/srv/agent/src}
PU=${PADI_USER:-padi}
ENVF=${PADI_ENV:-$SRC/deploy/.env}
COMPOSE_FILE="$SRC/deploy/docker-compose.yml"

echo "========================================="
echo "  PADI runtime snapshot"
echo "========================================="

# ---- docker socket (rootless first: that is how padi runs) ----
SOCK=""
PU_UID=$(id -u "$PU" 2>/dev/null || echo "")
if [ -n "$PU_UID" ] && [ -S "/run/user/$PU_UID/docker.sock" ]; then
  SOCK="/run/user/$PU_UID/docker.sock"
else
  for candidate in /run/user/*/docker.sock /var/run/docker.sock; do
    if [ -S "$candidate" ]; then
      SOCK=$candidate
      break
    fi
  done
fi

if [ -z "$SOCK" ]; then
  echo "WARNING: no Docker socket found; start padi with scripts/padi-bootstrap.sh" >&2
  exit 1
fi
echo "socket:  $SOCK"

if [ "$(id -u)" -eq 0 ] && [ -n "$PU_UID" ] && id -u "$PU" >/dev/null 2>&1; then
  dk() { runuser -u "$PU" -- env DOCKER_HOST="unix://$SOCK" docker "$@"; }
else
  dk() { DOCKER_HOST="unix://$SOCK" docker "$@"; }
fi

# ---- 1. containers ----
echo ""
echo "--- containers ---"
if [ -f "$COMPOSE_FILE" ]; then
  dk compose -f "$COMPOSE_FILE" ps 2>/dev/null || echo "  (compose ps failed)"
else
  echo "  missing $COMPOSE_FILE"
fi

# ---- 2. gateway log ----
echo ""
echo "--- gateway log (last 60 lines) ---"
if [ -f "$COMPOSE_FILE" ]; then
  dk compose -f "$COMPOSE_FILE" logs --tail=60 gateway 2>/dev/null ||
    echo "  (no gateway log yet)"
else
  echo "  (no compose file)"
fi

# ---- 3. staged uploads ----
echo ""
echo "--- staged uploads (.padi-inbox in each workspace) ---"
found=0
for inbox in /srv/agent/workspaces/*/*/.padi-inbox; do
  [ -d "$inbox" ] || continue
  found=1
  echo "  $inbox"
  ls -l "$inbox" 2>/dev/null | sed 's/^/    /'
done
if [ "$found" -eq 0 ]; then
  echo "  none yet (a photo or document is staged here the first time one arrives"
  echo "  while a repository is open)"
fi

# ---- 4. configuration presence (never values) ----
echo ""
echo "--- deploy/.env keys ---"
if [ -f "$ENVF" ]; then
  stat -c '  file: %n (%a, %U)' "$ENVF"
  while IFS='=' read -r key value; do
    case "$key" in
      ''|'#'*) continue ;;
    esac
    if [ -n "$value" ]; then
      echo "  $key = set"
    else
      echo "  $key = EMPTY"
    fi
  done < "$ENVF"
else
  echo "  missing $ENVF (run scripts/padi-bootstrap.sh)"
fi

# ---- 5. what to run next ----
echo ""
echo "--- next steps ---"
echo "  live gateway log:  sudo -u $PU env DOCKER_HOST=unix://$SOCK docker compose -f $COMPOSE_FILE logs -f --tail=50 gateway"
echo "  vision model test: sudo sh $SRC/scripts/vision-smoke.sh"
echo "========================================="
