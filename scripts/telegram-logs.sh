#!/bin/sh
# telegram-logs.sh - Show Telegram bot logs and events from padi VM/server
# Run as root or with access to the padi user and Docker socket
#
# Usage: sudo sh telegram-logs.sh
#        sh telegram-logs.sh (if running as padi user with docker group)

set -eu

echo "========================================="
echo "  PADI Telegram Bot Logs & Events"
echo "========================================="
echo ""

# ---- 1. Check Docker and containers ----
echo "--- Docker Status ---"
if [ -S /var/run/docker.sock ] || [ -S /run/user/*/docker.sock ]; then
  echo "Docker socket found"
  docker ps --filter "name=padi-gateway" --filter "name=padi-router" --filter "name=padi-egress" --format "table {{.Name}}\t{{.Status}}" 2>/dev/null || echo "  (docker ps failed, checking via docker compose...)"
else
  echo "WARNING: No Docker socket accessible"
fi
echo ""

# ---- 2. Show docker compose status ----
echo "--- Docker Compose Services ---"
if [ -f deploy/docker-compose.yml ]; then
  cd /workspace/chats/687b64b19c1561b2da5abaae/padi-repo
  docker compose -f deploy/docker-compose.yml ps 2>/dev/null || echo "  (docker compose failed - containers may not be running)"
else
  echo "  No deploy/docker-compose.yml found"
fi
echo ""

# ---- 3. Show gateway container logs (Telegram poller) ----
echo "--- Gateway Container Telegram Logs ---"
if [ -S /var/run/docker.sock ] || [ -S /run/user/*/docker.sock ]; then
  # Get the gateway container name/ID
  GW_CONTAINER=$(docker ps -q -f name=padi-gateway 2>/dev/null) || GW_CONTAINER=""
  if [ -n "$GW_CONTAINER" ]; then
    # Show the last 50 lines of gateway logs (includes Telegram getUpdates, handle updates, etc.)
    docker logs --tail 50 "$GW_CONTAINER" 2>/dev/null | head -100 || echo "  (could not retrieve logs)"
  else
    echo "  No gateway container running. Showing docker compose logs instead:"
    docker compose -f deploy/docker-compose.yml logs gateway 2>/dev/null | tail -50 || echo "  (no gateway logs available)"
  fi
else
  echo "  (skip - no Docker socket)"
fi
echo ""

# ---- 4. Show .padi-inbox/ contents (staged Telegram photos) ----
echo "--- .padi-inbox/ Quarantine Directory ---"
PADI_INBOX="/srv/agent/.padi-inbox"
if [ -d "$PADI_INBOX" ]; then
  echo "Contents of $PADI_INBOX:"
  ls -la "$PADI_INBOX" 2>/dev/null
  # Count files
  FILE_COUNT=$(find "$PADI_INBOX" -type f 2>/dev/null | wc -l)
  echo "  Total files: $FILE_COUNT"
  # Show recent files with sizes
  if [ "$FILE_COUNT" -gt 0 ]; then
    echo "  Recent files:"
    find "$PADI_INBOX" -type f -printf "%T+ %f %s\n" 2>/dev/null | sort -r | head -10 | while read line; do
      echo "    $line"
    done
  fi
else
  # Check relative to current source
  if [ -d ".padi-inbox" ]; then
    echo "Contents of ./ .padi-inbox/:"
    ls -la .padi-inbox/ 2>/dev/null
    FILE_COUNT=$(find .padi-inbox -type f 2>/dev/null | wc -l)
    echo "  Total files: $FILE_COUNT"
  else
    echo "  .padi-inbox/ not found (it is gitignored per CONTRACT.md §1.3)"
  fi
fi
echo ""

# ---- 5. Show deployment .env status ----
echo "--- Deployment Configuration (.env) ---"
ENVF="/srv/agent/deploy/.env"
if [ -f "$ENVF" ]; then
  echo "Contents of $ENVF:"
  grep -v '^#' "$ENVF" | grep -v '^$' || echo "  (file empty or only comments)"
  # Check Telegram-specific vars
  echo ""
  echo "Telegram config check:"
  grep -i 'TELEGRAM' "$ENVF" 2>/dev/null || echo "  (no TELEGRAM vars found)"
else
  echo "  No $ENVF found (run 'sudo sh scripts/padi-bootstrap.sh' to initialize)"
fi
echo ""

# ---- 6. Show netcheck isolation status ----
echo "--- Network Isolation Check ---"
if [ -f scripts/netcheck.sh ]; then
  echo "Run 'sh scripts/netcheck.sh inside' to check network zones from inside a session container"
fi
echo ""

echo "========================================="
echo "  End of Telegram Logs"
echo "========================================="