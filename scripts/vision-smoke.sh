#!/bin/sh
# vision-smoke.sh - can padi read a photo, and if not, whose fault is it?
#
#   sudo sh /srv/agent/src/scripts/vision-smoke.sh
#
# Uses a photo-sized image, not a 64x64 postage stamp, so the timing is real.
#   1. does the key list this model at all?
#   2. the request straight to the provider (padi is not involved)
#   3. the same request through padi's router from a throwaway container on the
#      session network - this is the path a Telegram photo actually takes
# Reads deploy/.env and never prints a key. Changes nothing: no rebuild, no
# restart; the probe container is removed when it exits.
set -eu

SRC=${AGENT_SRC:-/srv/agent/src}
ENVF=${PADI_ENV:-$SRC/deploy/.env}
MODEL=${VISION_MODEL:-nvidia/nemotron-3.5-super-vl-120b-a12b}
ALIAS=${VISION_ALIAS:-padi/agent-vision}
BASE=${VISION_BASE:-https://integrate.api.nvidia.com/v1}
IMAGE=${PADI_SESSION_IMAGE:-sandbox-agent-session:latest}
PU=${PADI_USER:-padi}

command -v curl >/dev/null 2>&1 || { echo "vision-smoke: curl is required" >&2; exit 1; }
command -v python3 >/dev/null 2>&1 || { echo "vision-smoke: python3 is required" >&2; exit 1; }
if [ ! -f "$ENVF" ]; then
  echo "vision-smoke: no $ENVF" >&2
  exit 1
fi

OUT=$(mktemp -d "${TMPDIR:-/tmp}/padi-vision.XXXXXX")
chmod 700 "$OUT"
trap 'rm -rf "$OUT"' EXIT
# The docker client runs as padi, so its mounts must be readable by that user.
chown "$PU" "$OUT" 2>/dev/null || true

UP=$(id -u "$PU" 2>/dev/null || echo "")
SOCK=${DOCKER_SOCK:-/run/user/${UP:-0}/docker.sock}
dk() { runuser -u "$PU" -- env DOCKER_HOST="unix://$SOCK" docker "$@"; }

# Load the .env into this shell only. Nothing below echoes it.
set -a
. "$ENVF"
set +a
if [ -z "${NVIDIA_API_KEY:-}" ]; then
  echo "vision-smoke: NVIDIA_API_KEY is empty in $ENVF" >&2
  exit 1
fi

# One parser for both response bodies, so 200 never reads as "fine" on its own.
cat > "$OUT/summary.py" <<'PY'
import json, sys
try:
    d = json.load(open(sys.argv[1]))
except Exception:
    print("  body is not JSON (see above)"); sys.exit(0)
if isinstance(d.get("error"), dict):
    print("  error: %s" % json.dumps(d["error"])[:300])
ch = (d.get("choices") or [{}])[0]
msg = ch.get("message") or {}
content = (msg.get("content") or "")
reasoning = (msg.get("reasoning_content") or "")
print("  finish_reason: %s" % ch.get("finish_reason"))
print("  content:       %d chars" % len(content))
print("  reasoning:     %d chars" % len(reasoning))
if content.strip():
    print("  answer:        %s" % content.strip().replace("\n", " ")[:200])
elif reasoning.strip():
    print("  (reasoning only: the token budget ended before the answer was written)")
PY

echo "== 1. is this model offered to this key? =="
code=$(curl -sS -o "$OUT/models.json" -w '%{http_code}' \
  "$BASE/models" -H "Authorization: Bearer $NVIDIA_API_KEY" || echo 000)
echo "GET /models -> HTTP $code"
if grep -Fq "\"$MODEL\"" "$OUT/models.json"; then
  echo "  $MODEL is present"
else
  echo "  $MODEL is NOT in the list. Vision-ish models this key can use:"
  grep -o '"id"[[:space:]]*:[[:space:]]*"[^"]*"' "$OUT/models.json" 2>/dev/null |
    sed 's/.*"\([^"]*\)"$/    \1/' | grep -Ei 'vl|vision|llava|vila|multimodal' || echo "    (none found)"
fi

echo ""
echo "== 2. one photo-sized image (640x480) direct to the provider =="
python3 - "$MODEL" "$ALIAS" "$OUT" <<'PY'
import base64, json, random, struct, sys, zlib

model, alias, out = sys.argv[1], sys.argv[2], sys.argv[3]
w, h = 640, 480
# Incompressible pixels: a flat PNG packs into a few KB and would hide the
# preload cost that a real photograph carries.
random.seed(7)
raw = b"".join(b"\x00" + bytes(random.getrandbits(8) for _ in range(w * 3))
               for _ in range(h))


def chunk(tag, data):
    return (struct.pack(">I", len(data)) + tag + data +
            struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF))


png = (b"\x89PNG\r\n\x1a\n" +
       chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) +
       chunk(b"IDAT", zlib.compress(raw)) +
       chunk(b"IEND", b""))
url = "data:image/png;base64," + base64.b64encode(png).decode()
print("  image in body: %.2f MB of base64" % (len(url) / 1048576.0))

messages = [{
    "role": "user",
    "content": [
        {"type": "text", "text": "Describe this image in one sentence."},
        {"type": "image_url", "image_url": {"url": url}},
    ],
}]
for name, target in (("req-provider.json", model), ("req-router.json", alias)):
    body = {"model": target, "max_tokens": 256, "messages": messages}
    open(out + "/" + name, "w").write(json.dumps(body))
PY

curl -sS -o "$OUT/provider.json" -w '  HTTP %{http_code} after %{time_total}s\n' \
  "$BASE/chat/completions" \
  -H "Authorization: Bearer $NVIDIA_API_KEY" \
  -H 'Content-Type: application/json' \
  --data-binary "@$OUT/req-provider.json" --max-time 300 || echo "  curl failed (network or TLS)"
python3 "$OUT/summary.py" "$OUT/provider.json"

echo ""
echo "== 3. the same photo through padi's router (the Telegram path) =="
cat > "$OUT/probe.py" <<'PY'
import sys, time, urllib.error, urllib.request
token = open("/token").read().strip()
body = open("/req.json", "rb").read()
req = urllib.request.Request(
    "http://router:8090/v1/chat/completions",
    data=body,
    headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"},
)
start = time.time()
try:
    with urllib.request.urlopen(req, timeout=300) as r:
        code, data = r.status, r.read()
except urllib.error.HTTPError as e:
    code, data = e.code, e.read()
except Exception as e:
    print("  transport failure: %s" % e)
    sys.exit(0)
text = data.decode("utf-8", "replace")
print("  HTTP %d after %.1fs" % (code, time.time() - start))
print("  body (first 700 bytes):")
for line in text[:700].splitlines():
    print("    " + line)
open("/tmp/router-response.json", "w").write(text)
PY
chmod 644 "$OUT/probe.py"

if [ -z "$UP" ] || [ ! -S "$SOCK" ]; then
  echo "  skipped: no docker socket at $SOCK (run this with sudo on the padi host)"
elif [ -z "${ROUTER_TOKEN:-}" ]; then
  echo "  skipped: ROUTER_TOKEN is empty in $ENVF"
else
  NET=$(dk network ls --format '{{.Name}}' 2>/dev/null | grep 'agent-session-net$' | head -n 1 || true)
  if [ -z "$NET" ]; then
    echo "  skipped: no *agent-session-net network, so the stack is not up"
  else
    printf '%s' "$ROUTER_TOKEN" > "$OUT/token"
    chmod 644 "$OUT/token"
    chown "$PU" "$OUT/token" 2>/dev/null || true
    dk run --rm --network "$NET" \
      -v "$OUT/probe.py:/probe.py:ro" \
      -v "$OUT/req-router.json:/req.json:ro" \
      -v "$OUT/token:/token:ro" \
      --entrypoint python3 "$IMAGE" /probe.py || echo "  probe container failed to start"
  fi
fi

echo ""
echo "== how to read this =="
echo "  2 and 3 both HTTP 200     -> the whole photo path works; send a photo."
echo "  2 HTTP 200, 3 HTTP 503    -> padi's routing. The body names why:"
echo "                               retryable_no_response = timed out before the"
echo "                                 first byte (first_byte_timeout is 45s now)"
echo "                               retryable_5xx         = the provider failed"
echo "                               queue_timeout         = busy session lane"
echo "  finish_reason=length      -> max_tokens ran out before the answer; padi"
echo "                               asks for 1024 on the vision route."
echo "  2 HTTP 404 / 400          -> wrong model id for this key."
echo "  2 HTTP 401 / 403          -> the key lacks that model."
echo "  2 HTTP 429                -> provider rate limit; rpm is 20 in router.yaml."
