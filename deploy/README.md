# Ridgeline VM deployment & CoreScope cutover

Move Ridgeline onto the VM (`ve7kod@lnuvm159.ubc.bcwarn.net`), replacing CoreScope.

## Target architecture

All public traffic arrives through the VM's existing **Cloudflare Tunnel**
(`cloudflared`, token-managed — routes live in the Cloudflare dashboard, not a
local file). Cloudflare terminates TLS at the edge; the origin serves plain HTTP.

```
ridgeline.ve7kod.ca  → CF edge (TLS) → tunnel → localhost:8088 → caddy → ridgelined:8080
mqtt-dev.ve7kod.ca   → CF edge (TLS) → tunnel → localhost:9101 → mosquitto (websockets, anonymous)
```

Ridgeline binds **8088** (web) and **9101** (broker) so it runs alongside CoreScope
(80/443/1883/9001) with no port clash — a parallel transition, not a hard cut.
CoreScope is torn down only in step 7, after Ridgeline is confirmed healthy.

Compose stack (`docker compose`, this directory): `mosquitto` + `ridgelined` + `caddy`.
- Broker is **open / anonymous** (no observer auth), matching the `ve7kod-dev`
  observer config (websockets, edge TLS, no `[broker.auth]`).
- `ridgelined` runs as **uid 1000** so the bind-mounted DB dir is writable with
  no chown. Confirm the VM user is uid 1000 (`id -u`); adjust `user:` in
  `docker-compose.yml` if not.

## Image build

Multi-stage `Dockerfile` (repo root): node builds the SvelteKit SPA, golang
builds the pure-Go binary (CGO off — modernc sqlite), distroless runtime. Build
context is the repo root. Validated to build + run end-to-end locally.

---

## Cutover runbook

Prep (steps 1–3) is non-destructive. The destructive cut is step 5.

### 1. Get the source onto the VM
From the local repo (excludes git/node_modules/build/secrets via rsync filters):
```bash
rsync -az --delete \
  --exclude '.git' --exclude '**/node_modules' --exclude 'web/build' \
  --exclude 'web/.svelte-kit' --exclude 'data' --exclude '*.db' \
  --exclude '*.db-wal' --exclude '*.db-shm' \
  --exclude 'config.dev.json' --exclude 'config.prod.json' --exclude '/ridgelined' \
  --exclude 'deploy/config.json' --exclude 'deploy/.env' --exclude 'deploy/data' \
  /home/jesse/ridgeline/ ve7kod@lnuvm159.ubc.bcwarn.net:ridgeline/
```
> Two non-obvious excludes, both learned the hard way:
> - `/ridgelined` is anchored (leading slash) so it skips only the root build
>   binary — an unanchored `ridgelined` also matches the `cmd/ridgelined/` dir
>   and breaks the Go build.
> - `deploy/config.json`, `deploy/.env`, `deploy/data` are VM-only runtime files;
>   without excluding them, `--delete` wipes them on every re-sync.

### 2. Create the prod config on the VM
```bash
ssh ve7kod@lnuvm159.ubc.bcwarn.net
cd ~/ridgeline/deploy
cp config.example.json config.json
# fill in the mqtt broker (+ username/password if authenticated). No admin token:
# the first account registered on the site becomes the protected owner/admin.
mkdir -p data
# capture this box's uid/gid so the container can write the bind-mounted DB dir
printf 'RIDGELINE_UID=%s\nRIDGELINE_GID=%s\n' "$(id -u)" "$(id -g)" > .env
```
> The `.env` is required: `ve7kod` is uid **1001**, and the container must run as
> that id to write `./data`. The compose `user:` reads `RIDGELINE_UID/GID` from it.

### 3. Migrate the database safely (no writes during copy)
On the **local** machine — stop the daemon so the WAL checkpoints into the .db,
copy the quiesced files (the -wal/-shm may be absent after a clean stop; copy
whatever exists), then **restart the local daemon** so this box stays an intact,
live fallback:
```bash
systemctl --user stop ridgeline
rsync -az /home/jesse/ridgeline/data/ridgeline.db* \
  ve7kod@lnuvm159.ubc.bcwarn.net:~/ridgeline/deploy/data/
systemctl --user start ridgeline   # local stays a clean rollback copy
```
The copy is read-only against the local DB — the local box is never mutated.

### 4. Build the image on the VM (still safe — old stack keeps running)
```bash
cd ~/ridgeline/deploy
docker compose build
```

### 5. Bring Ridgeline up — alongside CoreScope (no downtime)
Ridgeline's ports (8088/9101) don't clash with CoreScope (80/443/1883/9001), so
both run in parallel. CoreScope keeps serving until you're satisfied (step 7).
```bash
cd ~/ridgeline/deploy && docker compose up -d
docker compose ps
curl -s localhost:8088/api/stats             # expect your migrated node/observer counts
curl -s localhost:8088/ | grep -o '<title>[^<]*</title>'
docker compose logs -f ridgelined            # watch for ingest once the tunnel + observers point here
```

### 6. Add the Cloudflare Tunnel routes — **DASHBOARD (manual)**
Cloudflare dashboard → Zero Trust → Networks → Tunnels → the VM's tunnel →
**Public Hostnames** (these are NEW hostnames, so adding them doesn't disturb the
running CoreScope routes):
- **Add** `ridgeline.ve7kod.ca` → `HTTP` → `localhost:8088`
  (this hostname currently routes to the *local machine's* tunnel — remove it
  there, or it will keep resolving to the old box).
- **Add** `mqtt-dev.ve7kod.ca` → `HTTP` → `localhost:9101`

Then verify publicly: `https://ridgeline.ve7kod.ca` loads, `/api/live` WS connects,
and observers (pointed at `mqtt-dev.ve7kod.ca`) start landing packets in the logs.
Migrate observers to `mqtt-dev.ve7kod.ca` at your own pace — CoreScope's broker
stays up until step 7.

### 7. Decommission CoreScope (after Ridgeline is confirmed healthy)
```bash
cd ~/CoreScope && docker compose down -v      # drop CoreScope volumes (umami db etc.)
docker image rm corescope:latest 2>/dev/null; docker image prune -f
rm -rf ~/CoreScope ~/meshcore-data            # reclaims ~5.5G — only after you're satisfied
```
Cloudflare dashboard: **remove** the retired CoreScope hostnames
(`analyzer.ve7kod.ca`, `mqtt.ve7kod.ca`, `425.ve7kod.ca`).
Local box: keep it intact as a rollback until you're fully confident; when ready,
`systemctl --user disable --now ridgeline` and remove `ridgeline.ve7kod.ca` from
the local cloudflared tunnel.

## Deploying updates later
```bash
# from local: rsync the repo (step 1), then on the VM:
cd ~/ridgeline/deploy && docker compose up -d --build
```

## Rollback (before step 7)
`cd ~/ridgeline/deploy && docker compose down`, `cd ~/CoreScope && docker compose up -d`,
point the tunnel hostnames back, and `systemctl --user start ridgeline` locally.
Nothing is destroyed until step 7.

## Giving a third party the raw packet stream

Downstream consumers get their own read-only account on the authenticated
broker (`mqtt2.ve7kod.ca`). They are not observers — they hold no node key and
present a plain username/password — and they are **not** superusers, so every
topic they touch goes through the ACL check.

Add one to the VM's `deploy/config.json` and restart ridgelined. No broker
change is needed: mosquitto delegates every decision to ridgelined already.

```jsonc
"mqttAuth": {
  "audience": "mqtt2.ve7kod.ca",
  "consumerUsername": "ridgelined",
  "consumerPassword": "…",
  "subscribers": [
    { "username": "somesite",
      "password": "<32 random chars>",
      "topics": ["meshcore/#"] }        // or ["meshcore/YCD/#"] to scope by region
  ]
}
```

```bash
cd ~/ridgeline/deploy && docker compose up -d ridgelined   # picks up config.json
```

Then give them: host `wss://mqtt2.ve7kod.ca:443` (MQTT over WebSocket — the
only externally-reachable listener; 1883 is compose-internal), their username
and password, a **unique client id**, and the topic filter to subscribe to.
`mqtt.js` and paho both speak this.

Verify with `GET /api/admin/mqtt-auth` (admin session), which lists every
configured subscriber and whether it has connected since the daemon started.

Notes on operating this:

- **Never hand out `consumerUsername`/`consumerPassword`.** That account is a
  superuser and is shared with ridgelined's own ingest — it can publish forged
  packets, and revoking it breaks ingestion.
- One credential per consumer, so one can be revoked without disturbing others.
  `config.Load` refuses a subscriber that has no password, uses the `v1_`
  observer prefix, collides with the consumer, or duplicates another.
- A requested filter is allowed only if a configured one fully **covers** it, so
  a subscriber scoped to `meshcore/YCD/#` cannot subscribe to
  `meshcore/+/+/packets`. `$SYS` is refused regardless of scope.
- **Revocation is soft.** Removing the entry and restarting ridgelined denies
  the next ACL check (the auth cache is off, and reads are rechecked per
  delivered message), but it does not tear down the open connection — recreate
  `ridgeline-mosquitto-jwt` to actually kick it.
- **If their site subscribes from the visitor's browser, the credential is
  public.** That is a legitimate choice — it is read-only — but it re-opens
  anonymous read. A backend consumer that re-broadcasts to their visitors keeps
  the credential secret.
- **ACL answers are cached** (`auth_opt_acl_cache_seconds 300` in
  `mosquitto-jwt.conf`, since 2026-10-07), so a revoked or narrowed account
  can keep a cached allow for up to 5 minutes.
- **Watch the load.** `auth_opt_cache false` means every ACL check is an HTTP
  round-trip to ridgelined, including the read check on each message delivered
  to each subscriber. A few consumers on the full firehose multiply that; if it
  starts to show, cache reads with a short TTL rather than turning caching on
  wholesale (a stale *write* allow is a spoofing window, which is why it is off).

### Write-only device accounts (publishers)

Devices that are not MeshCore observers -- first, the TDOA timing receivers --
publish to the same broker under their own topic, which ridgelined never
subscribes to, so nothing they send reaches Ridgeline's database. Whatever
stores that data reads it with an ordinary subscriber account scoped to it.

```jsonc
"mqttAuth": {
  …
  "publishers": [
    { "username": "rx1", "password": "<32 random chars>" }   // topics default to ["tdoa/rx1/#"]
  ],
  "subscribers": [
    …,
    { "username": "tdoa-collector", "password": "<32 random chars>", "topics": ["tdoa/#"] }
  ]
}
```

- A publisher may **only publish**, only inside its own filters, and never
  under `meshcore/` (the observer feed): `config.Load` refuses a filter that is
  empty, a `$` topic, starts with `meshcore` in any case, or starts with a
  wildcard, and the ACL check refuses `meshcore/…` again regardless.
- Publisher and subscriber names share one namespace; `config.Load` refuses a
  publisher with no password, a `v1_` name, `/ + # $` in its name, or a name
  already used by the consumer, a subscriber or another publisher.
- None of the existing subscribers can read `tdoa/…`: their filters only cover
  `meshcore/…`. Keep it that way -- a receiver's status carries its GPS position.
- Devices should not publish **retained** messages: the broker persists them to
  disk (`persistence true`).
- `GET /api/admin/mqtt-auth` lists publishers alongside subscribers.
