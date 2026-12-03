#!/bin/sh
# vision-smoke.sh - does the vision model work outside padi?
#
#   sudo sh /srv/agent/src/scripts/vision-smoke.sh
#
# Calls the provider directly with one small image, so a failure is either the
# model/key (this script) or the router's routing and timeouts (padi logs).
# Reads NVIDIA_API_KEY from deploy/.env and never prints it.
set -eu

SRC=${AGENT_SRC:-/srv/agent/src}
ENVF=${PADI_ENV:-$SRC/deploy/.env}
MODEL=${VISION_MODEL:-nvidia/nemotron-3.5-super-vl-120b-a12b}
BASE=${VISION_BASE:-https://integrate.api.nvidia.com/v1}
OUT=${TMPDIR:-/tmp}

if [ ! -f "$ENVF" ]; then
  echo "vision-smoke: no $ENVF" >&2
  exit 1
fi
# Load the .env into this shell only. Nothing below echoes it.
set -a
. "$ENVF"
set +a
if [ -z "${NVIDIA_API_KEY:-}" ]; then
  echo "vision-smoke: NVIDIA_API_KEY is empty in $ENVF" >&2
  exit 1
fi
if ! command -v curl >/dev/null 2>&1; then
  echo "vision-smoke: curl is required" >&2
  exit 1
fi

echo "== 1. is this model offered to this key? =="
code=$(curl -sS -o "$OUT/padi-models.json" -w '%{http_code}' \
  "$BASE/models" -H "Authorization: Bearer $NVIDIA_API_KEY" || echo 000)
echo "GET /models -> HTTP $code"
if grep -Fq "\"$MODEL\"" "$OUT/padi-models.json"; then
  echo "  $MODEL is present"
else
  echo "  $MODEL is NOT in the list. Vision-ish models this key can use:"
  grep -o '"id"[[:space:]]*:[[:space:]]*"[^"]*"' "$OUT/padi-models.json" 2>/dev/null |
    sed 's/.*"\([^"]*\)"$/    \1/' | grep -Ei 'vl|vision|llava|vila|multimodal' || echo "    (none found)"
fi

echo ""
echo "== 2. one 64x64 image, non-streaming =="
REQ="$OUT/padi-vision-request.json"
python3 - "$MODEL" "$REQ" <<'PY'
import base64, json, struct, sys, zlib

model, path = sys.argv[1], sys.argv[2]
w = h = 64
raw = b"".join(b"\x00" + bytes([200, 30, 30]) * w for _ in range(h))


def chunk(tag, data):
    return (struct.pack(">I", len(data)) + tag + data +
            struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF))


png = (b"\x89PNG\r\n\x1a\n" +
       chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) +
       chunk(b"IDAT", zlib.compress(raw)) +
       chunk(b"IEND", b""))
url = "data:image/png;base64," + base64.b64encode(png).decode()
body = {
    "model": model,
    "max_tokens": 24,
    "messages": [{
        "role": "user",
        "content": [
            {"type": "text", "text": "What colour fills this image? One word."},
            {"type": "image_url", "image_url": {"url": url}},
        ],
    }],
}
open(path, "w").write(json.dumps(body))
PY

curl -sS -o "$OUT/padi-vision-response.json" -w 'HTTP %{http_code} after %{time_total}s\n' \
  "$BASE/chat/completions" \
  -H "Authorization: Bearer $NVIDIA_API_KEY" \
  -H 'Content-Type: application/json' \
  --data-binary "@$REQ" || echo "  curl failed (network or TLS)"
echo "  body (first 500 bytes, key redacted):"
head -c 500 "$OUT/padi-vision-response.json" 2>/dev/null | sed "s/$NVIDIA_API_KEY/<redacted>/g" | sed 's/^/    /'
echo ""

echo "== how to read this =="
echo "  HTTP 200                -> model and key are fine; the problem is padi's"
echo "                             routing or timeouts (raise first_byte_timeout"
echo "                             in config/router.yaml, it is 15s today)."
echo "  HTTP 404 / 400          -> the model id is wrong or not enabled for this key."
echo "  HTTP 401 / 403          -> NVIDIA_API_KEY lacks access to that model."
echo "  HTTP 429                -> provider rate limit; rpm is 20 in router.yaml."
echo "  HTTP 5xx / curl failure -> provider-side outage or the request timed out."
