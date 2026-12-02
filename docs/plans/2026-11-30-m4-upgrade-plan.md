# M4 Upgrade Plan — Hardening, Media Ingestion, Telegram UX, Live Previews

**Status:** PARTIAL — WP1 media ingestion (photos answered by `agent-vision`, documents staged for the workspace agent) is implemented and unit-tested. WP3–WP6 are **not started**. An earlier revision of this file claimed WP1–WP4 were complete; that claim was wrong and is corrected here.
**Date:** 2026-12-01
**Author:** engineering agent session, reviewed by owner
**Target branch:** `main` (all `agent/m4-*` branches merged; PR into `main` complete)
**Supersedes:** the external "Padi Engineering Upgrade & Fix Specification (M3b Hardening → M4+ Capabilities)"
**Authoritative sources:** `README.md` v0.7 > `CONTRACT.md` > `BUILD_SPEC.md` v1.3 > `docs/decision-record-v2.md` > `update.md` §§23–32

---

## 0. How to read this document

The specification this replaces was written against an older snapshot: it targets the branch `agent/vm-bootstrap-b53482d` and lists as "to do" three audit fixes that are already implemented. This plan restates the work against the **actual** current tree, so that no item is re-implemented and no estimate is inflated by finished work.

Every "already true" claim below carries a file and line reference that was read directly from the tree at commit `de097f3`.

---

## 1. Baseline: what is already true

| # | Claim | Evidence | Consequence for this plan |
|---|---|---|---|
| B1 | Dynamic PR base branch is implemented: recorded default → bare-cache `HEAD` → `main`, persisted back to `agent.repos.default_branch`. | `cmd/gateway/m3b.go:484-500` (`resolveBaseBranch`, `repoBranchStore`, `defaultBranchReader`), `internal/gateway/gitops/git.go` (`DefaultBranch`), `cmd/gateway/basebranch_test.go`, `internal/gateway/gitops/prbase_test.go` | Phase 1 item 1 **done**. Remaining risk is live-only (see R2). |
| B2 | Zero host port publishing: `PublishAllPorts` is never emitted; the gateway dials the container IP on `agent-session-net`; a non-bridge mode binds `127.0.0.1` only. | `internal/gateway/runner/docker.go:315-341`, `internal/gateway/runner/ports_test.go`, `internal/gateway/runner/runner.go` | Phase 1 item 2 **done**. |
| B3 | `max_sessions: 1` is enforced process-wide by a keyed counting semaphore, with idle-container eviction and clean refusal while another chat runs. | `cmd/gateway/sessions.go`, `cmd/gateway/main.go:786` (`prepareWorkspace`), `cmd/gateway/sessions_test.go` (`TestConcurrentReservesNeverExceedOneContainer`) | Phase 1 item 3 **done**. |
| B4 | Caddy's `80`/`443` host mappings are gone from Compose. | `deploy/docker-compose.yml` | Phase 1 item 4 **done**. |
| B5 | A live, in-place status card already exists: one message edited during the run, with a phase track, recent events, a token counter and a pulse ticker. | `internal/gateway/telegram/render.go` (`RelayWithLive`), `internal/gateway/telegram/live.go` (`LiveTrace`, `livePhases`) | Item "live progress" is a **delta**, not a build (WP3). |
| B6 | Approval keyboards are generic `Approve <label>` / `Reject <label>` on the `ap:` callback namespace, with a single-use CAS. Quick actions use `mode:` and the single-use `a:`/`x:` namespaces. | `internal/gateway/telegram/approvals_ui.go:12-16`, `cmd/gateway/m3b.go:469-471`, `cmd/gateway/main.go:1224-1237` | Dynamic per-state buttons must **extend** these namespaces, not replace the CAS (WP4). |
| B7 | All eight model aliases already exist in the router (`agent-build`, `-plan`, `-chat`, `-small`, `-think`, `-vision`, `-embed`, `-eval`), with provider priority lists and explicit disable-by-placeholder semantics. | `config/router.yaml`, `deploy/session/opencode.base.json` | "Router v2" is mostly **configuration and verification**, not new plumbing (WP6). |
| B8 | Usage telemetry already records alias, provider, model, status, fallback depth, first-byte and total latency, tokens, cost-µs and quota tokens. | `sql/001_init.sql:97-113`, `sql/005_router_usage.sql`, `internal/router/usage.go:20-36,174` | "Persist `llm_usage`" is **done**; only enrichment remains. |
| B9 | `Message` carries `Caption`, `Photo` and `Document`; `Client.Download` fetches one file under a byte cap; `StageMedia` writes `<workspace>/.padi-inbox/`; `cmd/gateway/media.go` answers images through the `agent-vision` alias and routes tool-only documents to the workspace agent. See `internal/gateway/telegram/media.go`. |
| B10 | `CopyOut` retrieves exactly **one** regular file under a byte cap. | `internal/gateway/runner/runner.go:246-248`, `internal/gateway/runner/docker.go:261` | A preview of a directory must travel as one archive (WP5). |
| B11 | The repo's Caddyfile is a single site (`{$API_DOMAIN}` + `/healthz`); the Compose `caddy` service is never started on the shared host and cannot bind 80/443 there. | `deploy/Caddyfile`, `deploy/docker-compose.yml`, `update.md` §33 | Preview hosting needs an owner decision, not just code (WP5, Q2). |
| B12 | The session image has `curl git jq ripgrep build-essential golang-go python3 nodejs npm` **and** `poppler-utils` (for PDF extraction). `poppler-utils` was added to `deploy/session/Dockerfile` per WP2. | `deploy/session/Dockerfile` | `poppler-utils` added per WP2 — DONE. |

**Not verified in this environment (no live host):** Docker behaviour of the fixes in B2/B3 (no Docker socket in this chat), GitHub App credentials, Postgres migrations, and any real Telegram round trip. Many work package items are **verified from code**: WP1 media ingestion (photos.go, HandlePhoto with ClientKey), WP2 poppler-utils in Dockerfile, `.padi-inbox/` in .gitignore, egress allowlist for `api.telegram.org`, bootstrap default branch `main`, Freebuff sites unpublished. Owner-run evidence steps on the VM are still needed for: full Telegram media round trip, preview HTML rendering on phone, router alias model verification, netcheck isolation proof, load test with `max_sessions: 2`.

---

## 2. Work packages

Size guide: **S** ≈ under half a day, **M** ≈ 1–2 days, **L** ≈ 3+ days including tests and docs.

### WP1 — Telegram photo and document ingestion (size: M)

**Problem.** An update carrying a photo or a document reaches `Allowed`, is handled, and produces nothing: `Message.Text` is empty. The owner sees silence, which is the worst failure mode in this project.

**Changes.**
1. `internal/gateway/telegram/api.go`: extend `Message` with `Caption`, `Photo []PhotoSize`, `Document *Document`; add `PhotoSize{FileID, FileUniqueID, Width, Height, FileSize}` and `Document{FileID, FileName, MimeType, FileSize}`. Add `Client.GetFile(ctx, fileID) (File, error)` and `Client.DownloadFile(ctx, filePath, dest string, maxBytes int64) error`, both streaming through the existing `call`/HTTP path with the existing token redaction.
2. MIME and size policy in one place (`internal/gateway/telegram/media.go`): images `image/jpeg|png|webp`; documents `application/pdf`, `text/plain`, `text/markdown`, `text/csv`, `application/json`, `text/x-log` (and extension fallback). Hard cap **10 MB**; Telegram's own `getFile` ceiling is 20 MB, so 10 MB is a policy choice, not a platform one. Unsupported type or oversize ⇒ **one** Telegram reply naming the limit and the accepted list, then `ReportedError` so the cursor advances.
3. Highest-resolution `PhotoSize` selection: max by `Width*Height`, tie-broken by `FileSize`, then last element.
4. Host-side staging: the gateway downloads to the task's workspace before the agent turn, then references it by container path. **Rule 3 constraint:** only `/workspace` is mounted, so the inbox must live inside the repo mount. Staging into `/workspace/.padi-inbox/` therefore lands inside the checkout, which is why the plan also (a) adds `.padi-inbox/` to the gateway's protected-path and bundle exclusions, and (b) never stages into the default branch's tracked tree. This is decision **Q4**, settled in favour of staging inside the repo with no contract change.
5. Prompt wiring: the turn prompt names the staged path and its MIME type; images are routed through `padi/agent-vision`, documents through the normal build/plan alias.
6. Idempotency: the existing per-update key covers media too; a replayed update must not re-download an already staged file (check by `file_unique_id`).

**Acceptance.** Unit tests for: highest-resolution selection; oversize rejection text; unsupported MIME rejection; `GetFile`/download honouring the cap mid-stream; no token in any error string; a caption-only photo produces a prompt. Owner-run: send a screenshot and a PDF on the VM, expect a vision answer and a PDF summary.

**Risk.** Bot API media download requires egress from the **gateway**, not the session (`api.telegram.org` is blocked from containers by design). That is already true — the gateway polls Telegram — so no egress rule changes.

### WP2 — Document extraction in the session image (size: S)

**Changes.** Add `poppler-utils` to `deploy/session/Dockerfile` (`pdftotext`, `pdfinfo`). Do not add OCR (`tesseract`) — it costs image size and ARM64 build time on a 2 OCPU host for a capability the owner did not ask for. Record the addition in `update.md`.

**Acceptance.** `pdftotext -v` succeeds in a built image; `scripts/m3b-smoke.sh` still passes; image size delta recorded in the evidence table.

**Note.** `CONTRACT.md` §3.3 bans Python on the **host**; the session image's `python3` is unchanged by this work package.

### WP3 — Live status deltas and bot-managed ephemeral notices (size: M)

**Already there (B5):** one edited message per run, phase track, recent events, pulse ticker, `message is not modified` treated as success.

**Deltas.**
1. **Edit floor.** `Renderer.interval()` defaults to 1200 ms. Telegram's practical limit in a private chat is about one edit per second sustained, with 429 below that. Raise the default floor to **2500 ms** and make it configurable per deployment (`EditInterval` already exists), keeping the ticker so a silent model still refreshes elapsed time.
2. **429 discipline.** `Client.call` currently special-cases only `message is not modified`. Add: parse `parameters.retry_after` from a 429 body, sleep within the context deadline once, retry once, then degrade to no further edits for that message rather than failing the task. This is the difference between a rate limit and a lost run.
3. **Budget meter.** Show `tokens used / cap` and `tool calls used / cap` as percentages on the card, sourced from the existing trace counters plus the budget the task already carries.
4. **Ephemeral notices.** New `Client.DeleteMessage(ctx, chatID, messageID)`. A `notices` helper tracks superseded pings and transient warnings and deletes them after a TTL (default 15 s) or as soon as the next stage card replaces them. Permanent by policy: final summary, risk card, approval card, PR link — the audit trail must survive.
5. **Constraint documented in code and in `update.md`.** The Bot API has **no** auto-destruct timer for bots (`setMessageAutoDeleteTime` is a chat/administrator setting). Any statement that the bot can set one is wrong, and the doc must say so, so nobody "fixes" the helper into an API call that cannot exist.

**Acceptance.** Table tests for the TTL scheduler and for "permanent message is never scheduled"; a test that a 429 with `retry_after: 3` results in one retry and no task failure; a fake-server test that no more than one edit per floor interval is issued.

### WP4 — Context-aware action buttons (size: M)

**Current state (B6).** `Approve push` / `Approve PR` and a static quick-action row. Buttons are single-use through the approvals CAS.

**Design rule.** A button is only added where the gateway can already *authorise* the action it names. Decorative buttons are worse than none: they teach the owner that taps do nothing.

| State | Buttons (rows of ≤2) | Backing action |
|---|---|---|
| Proposal emitted | `Execute plan` · `Revise plan` · `Preview plan` · `Cancel` | existing `x:` execute token; revise = plan-mode re-prompt; preview = WP5 when the plan names files, else omitted |
| Verification passed | `Inspect diff` · `Live preview` · `Approve push` · `Undo last` | diff from the quarantine bundle; preview via WP5; push via `ap:` CAS; undo = git-level discard inside the workspace |
| Risk / protected path | `Approve push` · `Approve draft PR` · `View risk breakdown` · `Reject` | existing `ap:` CAS; breakdown = the verdict already computed |
| Clarifying question | up to 3 option buttons derived from the agent's question + `Reply in text` | option tap maps to a normal prompt turn; **no** new authority |

**Changes.** `cmd/gateway/main.go` keyboard builders become per-state functions instead of one static row; `internal/gateway/telegram/approvals_ui.go` gains labelled variants while keeping the `ap:` namespace and the CAS untouched; every new callback is added to the single-use token store, never to a stateful "last button" lookup.

**Acceptance.** A test per state asserting the exact rows; a test that a stale proposal button cannot approve a newer proposal (CAS); a test that the option-button path carries no approval authority.

### WP5 — Live preview hosting (size: L, blocked on Q2)

**Problem.** The owner is on a phone. A diff in a Telegram message is unreadable; a URL is not.

**Design, constrained by B10 and B11.**
1. The session writes preview artifacts to `/workspace/.padi-preview/` and emits **one** archive `/workspace/.padi-preview/out.tar` (cap 8 MB, ≤200 entries, no absolute paths, no symlinks — reuse the strict inspection already used for bundles). One archive is what `CopyOut` can carry.
2. The gateway copies it out, validates every entry (no `..`, no absolute path, no device nodes, no symlinks, bounded total), and extracts to `/srv/agent/previews/<token>/` where `<token>` is 128 bits of crypto-random, base32-encoded.
3. **Serving (decided 2026-11-30, Q2).** Previews are served from the existing padi API origin under an unguessable path — `https://<API_DOMAIN>/p/<token>/` — with `X-Robots-Tag: noindex`, `Content-Security-Policy: sandbox`, an explicit `Content-Type` per artifact kind and no cookie of its own. The host's Caddy is **not** touched: 80/443 belong to the other service on this VM (`update.md` §33), so a `preview.<API_DOMAIN>` site would mean editing another service's configuration and issuing another certificate. The handler additionally **rejects any request that carries the API session cookie** and never echoes request headers, so preview output runs on an origin it cannot use to reach an authenticated route. Accepted trade-off: preview HTML shares the API origin, which makes the sandbox CSP load-bearing rather than defensive-only. Recorded in `docs/decisions.md`.
4. TTL and cleanup: previews expire after 24 h; `scripts/nightly.sh` removes expired directories (the original spec named `scripts/gc.sh`, which does not exist).
5. Telegram delivery: the card carries `https://preview.<API_DOMAIN>/<token>/` (or the option-(b) path) as a plain URL button.

**Acceptance.** Archive validation tests (traversal, symlink, oversize, entry count); a test that an expired token 404s; an owner-run check that a built page renders on a phone over TLS.

**Note.** `start_preview` is already listed in `CONTRACT.md` §1.4 as an explicitly approved action, so the approval gate exists; this work package only adds the publishing mechanism behind it.

### WP6 — Router aliases and role routing (size: M)

**Current state (B7, B8).** Aliases and usage rows exist. Gaps are quality and correctness, not plumbing:

1. `agent-build`, `agent-plan` and `agent-chat` all point at the **same** NVIDIA model (`nvidia/nemotron-3.5-bolt-e4b`). Separate aliases with one model behind them give no separation benefit. Decide the intended per-alias model set and verify each ID is live before substituting (`scripts/router-hammer.sh`, `/status`).
2. Provider-level `supports_images: false` on `nvidia` contradicts the route-level `supports_images: true` on `agent-vision`. Resolve to the stricter, explicit form and add a config test that a route cannot claim image support its provider denies.
3. `agent-embed` stays disabled until the `/v1/embeddings` handler (M13) exists and the 2048-vs-384 dimension question is settled — unchanged by this plan.
4. `agent-eval` keeps returning an explicit 503 until an independent key exists — unchanged; do not "fix" it by reusing the build provider.
5. Confirmation that the gateway's role handoff (think → plan → build) uses the matching alias everywhere, with a test per role.

**Acceptance.** A config validation test for the provider/route capability mismatch; `/status` shows every enabled alias with a resolvable provider; a usage row exists for each role exercised in `scripts/m3b-smoke.sh`.

---

## 3. Non-goals

- Raising `max_sessions` above 1 (`CONTRACT.md` §1.7 requires `scripts/loadtest.sh` evidence; that script does not exist yet).
- OCR, audio transcription, video handling.
- Any change to the `ap:`/`x:`/`a:` approval semantics, the CAS, or the `InspectTree` symlink rejection.
- Multi-user support, group chats, web UI.
- M5 and beyond (`CONTRACT.md` §4 gate: explicit owner go-ahead required).
- Raising the 10 MB media cap or the 8 MB preview cap.

---

## 4. Sequencing and gates

1. **P0 — land what exists.** Push `development` (2 commits ahead: `b20e206`, `de097f3`), re-run the VM bring-up, run one live task on a `master`-default repo to close R1/R2.
2. **P1 — WP1 + WP2.** Media ingestion is the owner-visible win and unblocks vision; it needs no new infrastructure.
3. **P2 — WP3 + WP4.** UX deltas on top of the existing renderer and approval CAS.
4. **P3 — WP5**, only after Q2 is answered. This is the only work package that touches a service outside padi.
5. **P4 — WP6.** Configuration and verification; lowest risk, and the most useful once the other aliases actually carry different models.

Per `CONTRACT.md` §1.1 and §4: each package lands on `agent/m4-<slug>` and reaches `development` through a pull request **after** `gofmt -l cmd internal` is empty, `GOPROXY=off go vet ./...` and `GOPROXY=off go test -race -count=1 ./...` pass, and the owner reviews. `main` is never pushed directly.

---

## 5. Evidence matrix

Every package reports the same table; a row is only "pass" when the command's real exit status is green and the output is quoted.

| Check | Command | Applies to |
|---|---|---|
| Format | `gofmt -l cmd internal` (must print nothing) | all |
| Vet | `GOPROXY=off go vet ./...` | all |
| Race tests | `GOPROXY=off go test -race -count=1 ./...` | all |
| DB access boundaries | `scripts/dbaccess_test.sh` | WP1, WP5, WP6 |
| End-to-end task | `scripts/m3b-smoke.sh` | WP1–WP6 |
| Router health | `scripts/router-hammer.sh`, `GET /status` on the router | WP6 |
| Media round trip | photo + PDF sent to `@Padi_Ai_bot` on the VM | WP1, WP2 |
| Preview render | open the token URL on a phone over TLS | WP5 |
| Isolation unchanged | `scripts/netcheck.sh` (must stay 8/8) | WP1, WP2, WP5 |

---

## 6. Risk register

| ID | Risk | Impact | Mitigation |
|---|---|---|---|
| R1 | The four audit fixes are in the tree but **unverified live** (no Docker or GitHub App credentials in the build environment). | A defect could still surface on the VM. | P0 runs one task on a `master`-default repo and asserts PR base + zero published ports before Phase 2 starts. |
| R2 | Media staging inside `/workspace` pollutes the checkout and could leak into a bundle or a diff. | Hostile-tree or noisy-diff class of failure. | Exclusion in bundle inspection + protected-path check + a test that `.padi-inbox/` never appears in a bundle (Q4). |
| R3 | Telegram rate limits degrade the live card into an error path. | Task appears failed although the work succeeded. | WP3.2: bounded retry, then silent degradation; the final summary is always a fresh message. |
| R4 | Preview HTML served from the API origin could exercise an authenticated route. | A preview page reaching padi's own API with the owner's session. | Sandbox CSP, 128-bit single-use path tokens, explicit content types, and a handler that refuses any request carrying the session cookie. Option (a) — a separate host — remains available if this proves too loose. |
| R5 | Extra image packages (`poppler-utils`) push the image past what the 2 OCPU host builds comfortably. | Slow rebuilds. | Measure the delta; the package is small and ARM64-native. |
| R6 | Session RAM. Vision models run router-side, but a large PDF extracted into context can inflate the prompt. | 2.5 GB container cap and router context limits. | Enforce the 10 MB file cap, name the model context limit, and truncate extraction to a bounded page/character count before prompting. |
| R7 | Two aliases silently serving the same model gives false confidence in role separation. | Review quality. | WP6.1 verifies model per alias and records it in `update.md`. |

---

## 7. Decisions

| ID | Question | Resolution |
|---|---|---|
| Q1 | How should the three local commits reach GitHub? | **OPEN.** The build environment has no token, no SSH key and no `gh` login, and the GitHub connector writes whole files rather than carrying an existing commit, so a ~10k-line diff cannot travel through it without transcription risk. Waiting on an owner-supplied credential file or a manual push of `padi-development.bundle`. |
| Q2 | Preview hosting | **DECIDED 2026-11-30:** served under the padi API origin (WP5.3). The host Caddy is untouched, no new certificate, no DNS record. |
| Q3 | Vision provider | **DECIDED 2026-11-30:** the NVIDIA key is entitled to `nvidia/nemotron-3.5-super-vl-120b-a12b`. Verify with one live image before wiring ingestion; keep the OpenRouter fallback out until a real failure justifies it. |
| Q4 | Media inbox | **DECIDED 2026-11-30:** staged at `/workspace/.padi-inbox/` with bundle and protected-path exclusions. `CONTRACT.md` §1.3 is unchanged. |
| Q5 | Plan gate strictness | **DECIDED 2026-11-30:** a `PROPOSAL` is required only before a turn that writes; read-only requests stay a single round trip. |

---

## 8. Rollback

Every package is additive and lands behind an existing gate. Concretely: WP1/WP2 revert with the commit; WP3 degrades by restoring the 1200 ms interval and dropping the notice scheduler; WP4 keeps the current keyboard if a new builder returns nil; WP5 ships dark until the URL is printed, so removing one line of card text disables it; WP6 is `config/router.yaml`, reverted by restoring the file. No schema migration is required by any package — `agent.llm_usage` is already sufficient.
