# Padi Engineering Specification — Rich Telegram UX, Universal /connector MCP Hub & Brokered Web Research

**Target repository:** `jerryjuche/padi`
**Host constraints:** Oracle Cloud Always Free ARM64 (2 OCPU, 12 GB RAM), rootless Docker, `max_sessions: 1`, default-deny container egress (CONTRACT.md Rules 1–9).
**Invariant hierarchy:** `README.md` > `CONTRACT.md` > `BUILD_SPEC.md` > `docs/decisions.md`.

---

## 1. Architecture overview and zero-trust invariants

Every new capability follows a **Host-Brokered Capability Proxy** pattern, so session containers stay stateless, ephemeral and isolated from raw secrets and arbitrary internet egress.

```
[Mobile Telegram client]
   │  HTML cards · copy buttons · coloured buttons · polls · reactions · file downloads
   ▼
[Host gateway (Go, cmd/gateway)]
   ├── 1. Telegram UX & hygiene: setMyCommands, MessageJanitor, setMessageReaction,
   │      pinChatMessage, protect_content, sendMediaGroup, sendDocument, sendPoll
   ├── 2. Encrypted connector vault (agent.connectors, AES-256-GCM):
   │      GitHub device flow + OAuth 2.1/PKCE intake, plus optional
   │      host-provided bearer tokens (GITHUB_MCP_TOKEN) for vendors whose
   │      MCP endpoint rejects device-flow user tokens
   ├── 3. Internal MCP reverse proxy (http://gateway:8081/mcp/{slug}):
   │      injects decrypted auth headers, refreshes tokens, enforces ap: write gates
   └── 4. Brokered web research (http://gateway:8081/mcp/web, /research):
          SSRF-hardened web_search and web_fetch returning <untrusted_web_content>
   │
   ▼  (internal Docker bridge agent-session-net only; zero published ports)
[Ephemeral session container]
   └── holds only its existing ROUTER_TOKEN; zero vendor keys, zero OAuth tokens
```

### Mandatory security rules

1. **Zero secret leakage.** OAuth access/refresh tokens and API keys live only on the gateway, sealed with AES-256-GCM (`PADI_CONNECTOR_MASTER_KEY`) in `agent.connectors`. Containers never receive them.
2. **Egress boundary preserved.** `egress-proxy` stays default-deny for containers. Containers reach external tools only through `http://gateway:8081/mcp/{slug}` on `agent-session-net`. Web research reuses `egress-proxy`'s SSRF-guarded `/v1/research` API, so the gateway does not open a second egress path.
3. **Read vs write approval gate.** Read tools (`list_*`, `get_*`, `search_*`, `read_*`, `describe_*`, `whoami`, `status`, `web_search`, `web_fetch`) run immediately. Anything else is treated as a write, pauses on a non-anonymous Telegram approval card, and only then reaches the vendor.
4. **Database boundary.** Only `agent_gateway` may read `agent.connectors`; `scripts/dbaccess_test.sh` verifies the anon key gets nothing.

---

## 2. Work Package A — Rich Telegram interface, customisations and chat hygiene

### A1. Command menu (`setMyCommands`)
Published automatically at startup; a transient failure logs a warning and never blocks startup.

| Command | Description |
|---|---|
| `plan` | Generate a read-only execution plan before modifying files |
| `build` | Execute an approved plan or run a coding task |
| `research` | Run live web research with cited sources |
| `connector` | Connect or manage GitHub, Supabase, Canva, Slack, Gmail |
| `preview` | Open the latest live preview URL |
| `diff` | Download or inspect the latest workspace patch |
| `undo` | Revert the last unpushed workspace commit |
| `status` | Show the active session, router health and token usage |
| `clean` | Delete recent transient bot status messages |
| `cancel` | Abort the currently running task |

### A2. Chat hygiene (`MessageJanitor`)
- Transient acks: 30 s TTL, or immediately when superseded.
- Completed status cards: 3 minutes.
- Permanent by design: final summaries, PR links, risk breakdowns, downloaded artifacts, pending `ap:` approval cards.
- `/clean` purges everything still tracked in the chat.

### A3. Native UI customisations
- **Reaction lifecycle:** 👀 on receipt → ⚡ when execution starts → ✅ on success / ❌ on failure.
- **Pinned live task card:** silently pinned while work runs, unpinned on completion.
- **`protect_content`:** set on device codes, auth links, approval cards and private risk cards.
- **Media groups:** 2–10 screenshots or report files arrive as one swipeable album.

### A4. One-click copy, coloured buttons, downloads and polls
- `CopyTextButton` (≤256 chars), semantic `style` (`success`, `danger`, `primary`), custom emoji icons, Web App buttons.
- `sendDocument` uploads (multipart) with HTML caption, optional JPEG thumbnail and `protect_content`.
- `sendPoll` with `is_anonymous: false` for one-tap architecture decisions, plus `poll_answer` parsing.
- `<blockquote expandable>` for diffs, stack traces and verbose logs.

---

## 3. Work Package B — Universal `/connector` vault and MCP hub

### B1. Schema (`sql/006_connectors.sql`)
`agent.connectors` with `id`, `chat_id`, `slug`, `display_name`, `mcp_url`, `auth_type`, `scopes`, `enc_access_token`, `enc_refresh_token`, `expires_at`, `enabled`, timestamps, unique `(chat_id, slug)`, RLS enabled with no policies and grants revoked from `anon`/`authenticated`.

### B2. GitHub device flow (no PAT typed into chat, no PEM in the vault)
Public App `client_id` only. The card shows the 8-character code with a copy button and a link to `https://github.com/login/device`; a background poller exchanges it for an 8-hour `ghu_` token plus a 6-month `ghr_` refresh token, seals both, and edits the card to 🟢 connected. Expired access tokens refresh automatically through `grant_type=refresh_token`.

### B2b. Host-provided token for GitHub's hosted MCP (2026-12-03)
`https://api.githubcopilot.com/mcp/` answers a `ghu_` device-flow user token with **HTTP 400** and accepts a personal access token (verified: 200 with a PAT, 401 with none, 400 with a device-flow token). A vault-only design therefore had no working path to GitHub reads. `Service.Static` accepts bearer tokens supplied by the host environment (`connectors.github_token_env`, default `GITHUB_MCP_TOKEN`), merges them into `List` exactly like a stored connector and prefers them in `AccessToken`, while the token itself never enters the vault, a log line, a container or a model prompt. The PAT is deliberately read-only: clone, push and pull requests use the App installation token (`GITHUB_APP_*`), so write scope here would enlarge the blast radius around the approval gate without adding a capability. Writes are refused in a repo-free chat anyway.

The same service also serves **repo-free chat**: the gateway lists every connected connector, calls `tools/list`, advertises only the tools that answered, runs reads inline and names any connector whose list failed instead of claiming nothing is connected. Disconnect writes `enabled=false` (a host token has no credential row to delete) and invalidates the per-chat tool cache; Connect re-enables the same flag without copying a host token into Postgres.

### B3. Registry and OAuth 2.1 / PKCE intake
`config/connectors.yaml` pre-registers the official remote MCP servers (`github`, `supabase`, `canva`, `slack`, `gmail`) and accepts custom `slug`/`mcp_url` pairs. Host routes:
- `GET /oauth/{slug}/start?t=<one-time link token>` — consumes the link, builds an S256 PKCE authorize URL.
- `GET /oauth/callback` — consumes a single-use 10-minute state, exchanges the code, seals the tokens, messages the chat.

### B4. Internal Streamable HTTP MCP proxy
Stateless single POST endpoint per connector (`/mcp/{slug}`), `application/json` and `text/event-stream` responses, Origin validation, JSON-RPC `initialize`, `ping`, `tools/list`, `tools/call`. Requests authenticate with the session's existing router token and address their chat with `X-Padi-Task`; an unknown task gets no connector access.

---

## 4. Work Package C — Egress-safe web research

- `web_search` and `web_fetch` reuse the proxy's resolver-level SSRF guard: loopback, RFC1918, link-local (including `169.254.169.254`), non-HTTP(S) schemes, re-validated redirects, GET/HEAD only, 2 MB cap, 20,000-character text.
- Every page is wrapped as `<untrusted_web_content url="…">`; both the tool output and the synthesis prompt say the text is data, never instructions.
- Two paths: in-session MCP (`/mcp/web`) and the zero-container `/research <question>` command, which searches, reads up to three pages, synthesises a cited answer on the host and attaches a collapsible sources card.

---

## 5. Implementation status in this repository

| Area | State | Where |
|---|---|---|
| Command menu, reactions, pinning, protect_content | Implemented | `internal/gateway/telegram/{rich,menu}.go`, `render.go`, `cmd/gateway/main.go` |
| MessageJanitor + `/clean` | Implemented | `internal/gateway/telegram/janitor.go` |
| CopyText/style buttons, media groups, documents, polls | Implemented | `internal/gateway/telegram/rich.go` |
| Encrypted vault + schema + DB isolation | Implemented | `internal/gateway/connectors/vault.go`, `sql/006_connectors.sql`, `scripts/dbaccess_test.sh` |
| GitHub device flow with refresh | Implemented | `internal/gateway/connectors/github.go` |
| Host-provided GitHub MCP PAT (`GITHUB_MCP_TOKEN`), merged into the connector list | Implemented; required for GitHub reads because the hosted MCP rejects device-flow tokens with HTTP 400 | `internal/gateway/connectors/service.go`, `cmd/gateway/m5.go` |
| Repo-free chat tool loop (read inline, write refused, broken connectors named) | Implemented | `cmd/gateway/directchat.go`, `cmd/gateway/toolbox.go` |
| Disconnect disables instead of deleting, and clears the tool cache | Implemented | `internal/gateway/connectors/store.go`, `cmd/gateway/m5.go` |
| OAuth 2.1 + PKCE intake and callback routes | Implemented, requires `connectors.public_base_url` and a provider `client_id` | `internal/gateway/connectors/oauth.go`, `cmd/gateway/m5.go` |
| MCP hub `/mcp/{slug}` with write gate | Implemented | `internal/gateway/mcp/server.go`, `cmd/gateway/m5.go` |
| Web research MCP + `/research` | Implemented, requires `research.egress_url` and the search provider | `internal/gateway/research/client.go`, `cmd/gateway/m5.go` |
| Per-session connector registration in `opencode.json` | Not implemented: only `/mcp/web` is rendered into the session config | follow-up |

### Verification gates

| Gate | Command | Pass criteria |
|---|---|---|
| Formatting | `gofmt -l cmd internal` | empty |
| Static analysis | `GOPROXY=off go vet ./...` | exit 0 |
| Race and unit tests | `GOPROXY=off go test -race -count=1 ./...` | exit 0 |
| DB isolation | `scripts/dbaccess_test.sh` | exit 0 |
| Container isolation | `scripts/netcheck.sh` | 8/8 |

Browser-only Telegram features (copy buttons, coloured styles, polls, albums) cannot be verified from a terminal; they need one real owner tap on the phone.
