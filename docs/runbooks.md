# Operations & Recovery Runbooks

Reference: `README.md` §11.8, §11.9, §14 and `BUILD_SPEC.md` §2.4 (M0), §3.7[cite: 2, 4]; local implementation evidence in `update.md` §§23–32.

## 1. Growing the OCI Boot Volume (50 GB to ~100 GB)

1. In the Oracle Cloud Console: **Compute -> Instances -> [VM] -> Boot Volume -> Edit**, increase size from `50 GB` to `100 GB` and save.
2. SSH into the VM and rescan the block device:
   ```bash
   sudo dd iflag=direct if=/dev/oracleoci/oraclevda of=/dev/null count=1
   echo "1" | sudo tee /sys/class/block/sda/device/rescan

```
3. Grow the partition and filesystem:
```bash
sudo growpart /dev/sda 1
sudo resize2fs /dev/sda1
df -h /

```



## 2. VM Reclaimed or Reinstalled (Full Rebuild from Backup)

Supabase Postgres holds all authoritative state; the VM holds only disposable caches/workspaces and manually re-entered secrets.

1. Provision a fresh `VM.Standard.A1.Flex` Ubuntu 24.04 ARM64 instance (2 OCPU, 12 GB RAM) and attach the same VCN security list (TCP 22, 80, 443 inbound).

2. Grow the boot volume to ~100 GB (Runbook 1).

3. Clone this repository to `/srv/agent/src` and run the idempotent rebuild script:
```bash
sudo bash /srv/agent/src/scripts/rebuild.sh

```

4. Re-create `/srv/agent/secrets/` owned by `padi` (`chown -R padi:padi`, `chmod 700` dir, `chmod 600` files) from your password manager (`gateway.env`, `router.env`, `egress.env`, `github-app.pem`, `key_seal.key`, `preview_signing.key`). `github-app.pem` must stay `padi`-owned: the gateway runs as container uid 0, which maps to the `padi` host user, so a root-owned 600 file is unreadable to it. Runbook 6 has the copy recipe.

5. Start services and verify end-to-end health:
```bash
sudo systemctl enable --now keepalive.service agent-nightly.timer
bash /srv/agent/src/scripts/smoke.sh

```



## 3. Restoring Database from Nightly Backup

1. Download the desired `agent-YYYYMMDDTHHMMSSZ.sql.gz` dump from Object Storage (or `/srv/agent/backups/`).

2. Test against a throwaway container first using `scripts/restore-test.sh`.

3. To restore into Supabase Postgres (caution: overwrites schema `agent`):
```bash
gunzip -c agent-YYYYMMDDTHHMMSSZ.sql.gz | psql "$DATABASE_URL"

```

## 4. Silent or Stalled Task (No Model Output)

Use when a task stays `EXECUTING` with no visible progress. Evidence: `update.md` §28–§29.

1. Send `/options` (or tap **Options** on `/status`). The rolling trace shows phases `QUEUED → CONTRACT → CLONE → SANDBOX → EXECUTE → VERIFY → PUBLISH → DONE`; for active work expect `Thinking → Agent planning → Agent executing`. A finished/failed task rebuilds the last 18 events from `agent.events`, so the trace survives container closure.
2. Look for `♥ alive` from the 15 s activity probe, the retry count, and the last transport error. No model output plus retries is a transport failure, not a slow model.
3. Check the failure reason: after 6 retries the gateway fails the task instead of waiting. In `update.md` §29, stale `EXECUTING` tasks were marked `FAILED` with reason `model unreachable: router DNS alias missing`; remove any orphan container before retrying with a fresh contract.
4. Verify the host-bridge aliases: `PADI_ROUTER_HOST_IP=172.20.0.1` in the gateway environment and Docker `ExtraHosts` `router:172.20.0.1` on the session container. If this host has no `egress-proxy` listener, `PADI_PROXY_URL` must be empty; a leftover `HTTP_PROXY=http://egress-proxy:3128` makes the model client fail DNS before it reaches the router. Check the network is still internal:
   ```bash
   docker network inspect agent-session-net --format 'internal={{.Internal}} gateway={{range .IPAM.Config}}{{.Gateway}}{{end}}'
   docker inspect <container> --format '{{json .HostConfig.ExtraHosts}}'
   ```
5. Check router health from a container on `agent-session-net` (`http://router:8090/healthz`). Compose deployments have a real `router` container and use Docker DNS; the `ExtraHosts` mapping is only for the local host-bridge runtime. Do not open egress or set `internal=false` to work around a DNS miss.

## 5. Shared-Host Bring-Up and Triage (dedicated user, rootless daemon)

Use when padi runs beside another service on the same VM: padi gets its own user, its own rootless Docker daemon and its own tree under `/srv/agent`, and publishes no host ports. Evidence: `update.md` §33.

1. Run the idempotent bootstrap as root. It creates the user and `/srv/agent`, clones the branch to `/srv/agent/src`, installs and starts rootless Docker, builds `sandbox-agent-session:latest`, creates `deploy/.env` (mode 600) when missing, starts only `router egress-proxy gateway`, and finishes with `scripts/netcheck.sh`:
   ```bash
   curl -fsSL https://raw.githubusercontent.com/jerryjuche/padi/main/scripts/padi-bootstrap.sh -o /tmp/padi-bootstrap.sh
   sudo sh /tmp/padi-bootstrap.sh
   ```
   If the repo is private, give the `padi` user read access first: store a fine-grained PAT with **Contents: Read** at `/srv/agent/secrets/github-pat` (`chown padi:padi`, `chmod 600`), then configure a credential helper that reads it:
   ```bash
   sudo -u padi git config --global credential.helper \
     '!f(){ echo username=x-access-token; echo password=$(cat /srv/agent/secrets/github-pat); }; f'
   ```
   The token stays out of the clone URL and shell history. Use `BRANCH=development REPO=<url> sudo -E sh /tmp/padi-bootstrap.sh` to override.
2. As the padi user, fill `deploy/.env` (never paste secrets into chat; keep the file 600): `DATABASE_URL`, `TELEGRAM_BOT_TOKEN`, `TELEGRAM_OWNER_ID`, `ROUTER_TOKEN`, `NVIDIA_API_KEY`, then `GITHUB_APP_ID` / `GITHUB_APP_INSTALLATION_ID` for clone and push, `GITHUB_MCP_TOKEN` (read-only PAT) for GitHub tools in chat, and `PADI_CONNECTOR_MASTER_KEY` for the connector vault. The key file itself goes to `/srv/agent/secrets/github-app.pem` (Runbook 6); only its path is fixed in Compose.
3. Re-run the bootstrap after editing `.env`; it restarts padi's stack and leaves the other service alone. Never start the `caddy` compose service on this host: ports 80/443 belong to the other app.

Triage for the failures seen on first bring-up:

| Symptom in the gateway log | Cause | Fix |
|---|---|---|
| `read config/policies.yaml: permission denied` | the container's working directory is not the repo root, so the relative `policies_file` misses | `policies_file: "/etc/padi/policies.yaml"` plus the `policies.yaml:/etc/padi/policies.yaml:ro` mount |
| `dial unix /var/run/docker.sock: connect: permission denied` | the container runs as a non-root uid, but the rootless socket is owned by the padi host user, who is container uid 0 | run the gateway as `PADI_UID=0 PADI_GID=0`; the bootstrap does this automatically for `/run/user/*` sockets |
| `chat status 401 ... unauthorized` | the router requires `ROUTER_TOKEN`, but Compose passed it only to the gateway and egress-proxy | `ROUTER_TOKEN: ${ROUTER_TOKEN}` in the router environment |
| `gitops: GitHub App env not set (GITHUB_APP_ID, GITHUB_APP_INSTALLATION_ID, GITHUB_APP_PRIVATE_KEY_PATH)` | a plain chat reply never clones; only a repo task needs App credentials | create the App (README §8.8), `sudo install -o padi -g padi -m 600 github-app.pem /srv/agent/secrets/github-app.pem`, add both IDs to `deploy/.env`, restart `gateway` |
| `fatal: detected dubious ownership in repository` | git runs as root against a tree owned by padi | run it through `runuser -u padi -- ...`, as the bootstrap does |
| `Permission denied` on `/srv/agent/secrets` (or on the `cd` into it) | the directory is mode 700 and owned by `padi`, so any other login (root web console, `ubuntu`, an SFTP user) is refused | use `sudo` for that path, or `sudo -u padi -i`; never `chmod 755` the directory. Runbook 6 has the copy recipe |
| `/connector` shows GitHub 🟢 again right after tapping **Disconnect** | on builds before 2026-12-04 the tap deleted a vault row, and the host's `GITHUB_MCP_TOKEN` put the connector straight back | update to `main` and rebuild. The tap now writes `enabled=false` and drops the cached tool list |
| GitHub is connected but chat answers "needs reconnecting in /connector" | the hosted MCP rejected the token: `api.githubcopilot.com/mcp/` answers a device-flow user token with **HTTP 400** | set `GITHUB_MCP_TOKEN` to a fine-grained PAT (**Contents: read**, **Metadata: read**), rebuild, then `/connector` shows GitHub 🟢 **BEARER_TOKEN**. Runbook 7 |

Two Telegram gotchas: a message that already failed keeps its idempotency key (`tg-CHATID-MESSAGEID`), so resending identical text answers "I already handled that message" — send new wording; and the bot looks silent when `agent.telegram_state.last_update_id` is ahead of real update IDs (reset it to `0`).

Health checks (replace `1002` with `id -u padi`):

```bash
sudo -u padi env DOCKER_HOST=unix:///run/user/1002/docker.sock docker ps
sudo -u padi env DOCKER_HOST=unix:///run/user/1002/docker.sock \
  docker compose -f /srv/agent/src/deploy/docker-compose.yml logs --tail=20 gateway
```

Expected: `gateway: ready (chat=..., build=..., plan=..., network=agent-session-net)` with no `401`; `docker ps` shows only padi's own containers.

## 6. Putting a secret file in place from a phone (no upload, no SFTP)

Use when `GITHUB_APP_PRIVATE_KEY_PATH` has nothing behind it. `/srv/agent/secrets` is deliberately mode 700 owned by `padi`, so a root web console, the `ubuntu` login or an SFTP client is refused — that is the rule working, not a broken upload. Two supported routes, both run with `sudo`:

1. Copy from a file that is already on the VM (a download in another user's home):
   ```bash
   sudo sh -c '
     install -d -o padi -g padi -m 700 /srv/agent/secrets
     install -o padi -g padi -m 600 /home/ubuntu/github-app.pem /srv/agent/secrets/github-app.pem
     chown -R padi:padi /srv/agent/secrets
     head -1 /srv/agent/secrets/github-app.pem; wc -l < /srv/agent/secrets/github-app.pem'
   ```
2. Paste the key text straight into the shell (nothing is uploaded):
   ```bash
   sudo tee /srv/agent/secrets/github-app.pem >/dev/null <<'PEM'
   -----BEGIN RSA PRIVATE KEY-----
   ... paste here ...
   PEM
   sudo chown padi:padi /srv/agent/secrets/github-app.pem
   sudo chmod 600 /srv/agent/secrets/github-app.pem
   ```
   If the phone's SSH client mangles multi-line paste, base64 is one line:
   ```bash
   echo 'BASE64_ONE_LINE' | sudo base64 -d | sudo tee /srv/agent/secrets/github-app.pem >/dev/null \
     && sudo chown padi:padi /srv/agent/secrets/github-app.pem \
     && sudo chmod 600 /srv/agent/secrets/github-app.pem \
     && sudo head -1 /srv/agent/secrets/github-app.pem
   ```
   Only produce the base64 locally (Termux, a text editor). Never run a private key through an online converter.

Verify: first line `-----BEGIN RSA PRIVATE KEY-----` (or `BEGIN PRIVATE KEY`) and about 28 lines. Then add `GITHUB_APP_ID` and `GITHUB_APP_INSTALLATION_ID` to `deploy/.env` and re-run the bootstrap.

## 7. GitHub tools in chat: which credential to check

Use when `/connector` shows GitHub connected but a repository question is refused, or when tools fail with a vendor error. Send `/connector` first: it now calls `tools/list` for every connected entry and prints 🟢 with a tool count or ⚠️ with the vendor's error, which is usually the whole diagnosis. The gateway log now carries the vendor's response body, so the first line usually names the cause:

```bash
sudo -u padi env DOCKER_HOST=unix:///run/user/$(id -u padi)/docker.sock \
  docker compose -f /srv/agent/src/deploy/docker-compose.yml logs --tail=40 gateway \
  | grep -i github
```

| Log line | Meaning | Fix |
|---|---|---|
| `github tools/list: connectors: github HTTP 400 ...` | the connector holds a device-flow user token, which the hosted MCP rejects | set `GITHUB_MCP_TOKEN` to a read-only PAT and rebuild (README §8.8) |
| `github tools/list: connectors: github HTTP 401 ...` | the PAT is missing, revoked or expired | issue a new fine-grained PAT, update `deploy/.env`, rebuild |
| `github tools/list: connectors: github MCP endpoint is empty` | the registry entry has no `mcp_url` | restore `https://api.githubcopilot.com/mcp/` in `config/connectors.yaml` |
| `gitops: GitHub App env not set` | a repo task tried to clone without the App triple | Runbook 5: App key plus both IDs. Chat reads do not need it |

Check which reads are live: send `/connector` (GitHub 🟢 **BEARER_TOKEN** means the host PAT is loaded), then ask `read jerryjuche/padi, what is the project about`. That path clones nothing and runs no container; only edits, tests, builds and pushes open a workspace. The MCP token is read-only on purpose — pushes use the App installation token, so widening the PAT would add blast radius without adding capability.
