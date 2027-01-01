# WeddingDB developer documentation

Chinese wedding seating and reservation management system. This document covers deployment, local development, configuration, and the HTTP API.

- **Frontend:** SvelteKit SPA (Svelte 5 runes, Tailwind CSS v4, TypeScript)
- **Backend:** Go REST API (Fuego, GORM, PostgreSQL)
- **Realtime:** Redis (DragonflyDB) pub/sub and SSE

New here? The [root README](../../README.md) explains what the product does.

## Where to go

| You want to | Start at |
|---|---|
| Run it on a server | [Deployment](#deployment-docker-compose) |
| Change code on your machine | [Local development](#local-development) |
| Look up an env var | [Configuration](#configuration) |
| Call the API | [API endpoints](#api-endpoints) |

## Project structure

```
├── frontend/       # SvelteKit SPA (SSR disabled, client-only SPA)
├── backend/        # Go REST API (Fuego + GORM + PostgreSQL)
├── docs/dev/       # Developer documentation
└── ui-prototype/   # HTML/CSS/JS design preview (gitignored)
```

## Tech stack

### Frontend
- **Framework:** SvelteKit (SSR disabled, client-only SPA)
- **UI:** Svelte 5 (runes), Tailwind CSS v4, TypeScript
- **Validation:** Zod v4
- **Hall map:** Konva + svelte-konva (interactive banquet hall editor)
- **Data fetching:** TanStack Query, dayjs, lucide-svelte, CVA + tailwind-merge
- **Fonts:** Inter + Noto Serif SC (Google Fonts)
- **Theme:** Deep Red (#A11217), Gold (#D4AF37), White, Light Beige

### Backend
- **Language:** Go 1.27
- **HTTP:** Fuego
- **ORM:** GORM + PostgreSQL
- **Cache/Pub-Sub:** Redis (nonce/replay prevention, token revocation, SSE cross-instance broadcasting)
- **Auth:** JWT HS256 + bcrypt + refresh token rotation + Redis token blacklisting

### Deployment
- Docker Compose (`docker-compose.yml`; the `redis` service runs DragonflyDB), distroless image, timezone set.
- The Release workflow publishes images to GitHub Container Registry (`ghcr.io/darknesskiller/weddingdb`) on `v*` tags (multi-arch: amd64 + arm64). The compose file pulls `ghcr.io/darknesskiller/weddingdb:latest`, so nothing builds locally.
- CI (`ci.yml`) runs on push and PR to `master`: backend `golangci-lint`, `go test -race` (against the same Dragonfly image as production), `govulncheck`; frontend `npm audit`, `npm run check`, tests, and build; a no-push Docker image build; and shellcheck plus a backup/restore test of `backup-db.sh` against a disposable Postgres.

## Deployment (Docker Compose)

The compose stack runs three services: `app` (the WeddingDB image), `postgres`, and `redis` (DragonflyDB). CI builds and publishes the app image on `v*` tags, so there is no local build step.

### Quick start

```sh
export JWT_SECRET=$(openssl rand -hex 32)
export POSTGRES_PASSWORD=$(openssl rand -hex 32)
export REDIS_PASSWORD=$(openssl rand -hex 32)
export ADMIN_BOOTSTRAP_PASSWORD='a-strong-one-time-password'

docker compose up -d
```

- App: `http://localhost:8080` (serves the SPA + API)
- Postgres: `localhost:5432` (user and database `weddingdb`; password is `POSTGRES_PASSWORD`, bound to loopback only)
- Redis: internal to the compose network (no host port published)

`POSTGRES_PASSWORD`, `REDIS_PASSWORD`, and `JWT_SECRET` are required; Compose refuses to start without them. `ADMIN_BOOTSTRAP_PASSWORD` is required on first boot: without it the app exits instead of seeding the admin account. See [Configuration](#configuration).

### Upload limits

`POST /api/upload` accepts images up to 5 MiB, and rejects anything larger. Uploads have no request deadline, so set a reverse-proxy limit at or above the app cap and raise the read timeout for slow connections:

```nginx
client_max_body_size 6m;             # nginx
proxy_read_timeout 300s;
```

```caddy
reverse_proxy localhost:8080 {
    request_body max_size 6MB        # Caddy
}
```

### First login (bootstrap admin)

On first start with an empty database, the app seeds a default admin:

- **Email:** `admin@weddingdb.local`
- **Password:** whatever you set in `ADMIN_BOOTSTRAP_PASSWORD` (required on first boot; `log.Fatal` if missing or equal to the `.env.example` placeholder)
- The seeded account is flagged `ForcePasswordChange`, so the first login asks for a new password.

The bootstrap only runs when the admin table is empty. After the first admin exists, `ADMIN_BOOTSTRAP_PASSWORD` is ignored.

### Configuration

| Env var (on `app`) | Default | Notes |
|---|---|---|
| `PORT` | `8080` | App listen port |
| `DATABASE_URL` | compose-provided | Compose default points at the `postgres` service; export `DATABASE_URL` before `docker compose up` to use an external DB |
| `REDIS_URL` | compose-provided | Compose default points at the `redis` service; export `REDIS_URL` before `docker compose up` to use external Redis |
| `PUBLIC_URL` | app default | Passed through to the app if `PUBLIC_URL` is exported |
| `CORS_ORIGIN` | app default | Passed through to the app if `CORS_ORIGIN` is exported |
| `JWT_SECRET` | none | **Required**. Compose fails fast if unset; values shipped in `.env.example` are rejected at boot |
| `POSTGRES_PASSWORD` | none | **Required**. Used by Postgres and the app connection URL; must be URL-safe (use `openssl rand -hex 32`) |
| `REDIS_PASSWORD` | none | **Required**. Dragonfly uses `--requirepass`; the app authenticates via `REDIS_URL`. Must be URL-safe. No Redis host port is published |
| `ADMIN_BOOTSTRAP_PASSWORD` | none | First-boot admin password (required when the database is empty) |
| `TZ` | `Asia/Kuala_Lumpur` | Report timestamps follow this |

### Building locally instead

The compose file references the published image and has no `build:` section, so
`docker compose build app` alone cannot work. Create a `docker-compose.override.yml`
in the repository root (Compose loads it automatically; do not commit it) to build
the app and migrate services from source:

```yaml
services:
  app:
    build: .
  migrate:
    build: .
```

Then build and start the stack:

```sh
docker compose build app
docker compose up -d
```

### Data and persistence

- `weddingdb_pgdata` volume: PostgreSQL data. Survives `down`, removed by `down -v`.
- `weddingdb_uploads` volume: uploaded kiosk logos and backgrounds, mounted at `/app/uploads`.

### Backup

Run from the repository root. The script discovers Postgres with `docker compose ps -q postgres`; `CONTAINER` is the fallback when Compose is unavailable. `DB_USER` defaults to `weddingdb`.

```sh
./backup-db.sh
```

Each run writes two files with the same timestamp: `weddingdb_<timestamp>.sql.gz` (the Postgres dump) and `uploads_<timestamp>.tar.gz` (the whole `weddingdb_uploads` volume, including `.hash-index`). The uploads volume is archived read-only, so the index stays consistent with the database snapshot. Backups use private permissions and publish only after a nonempty, valid gzip/tar completes. If the `weddingdb_uploads` volume does not exist the script fails before dumping rather than writing a database-only backup; set `UPLOADS_VOLUME` to name another volume, or `SKIP_UPLOADS=1` when uploads live elsewhere.

Retention defaults to `BACKUP_KEEP_DAYS=30`: `weddingdb_*.sql.gz` and `uploads_*.tar.gz` archives older than that are deleted after a successful run, and the files just written are never deleted in the same run. Set `BACKUP_KEEP_DAYS=0` to keep them indefinitely. Override `BACKUP_DIR` or `DB_NAME` if needed.

Store backups off-host and rehearse restores before relying on them.

### Restoring

Restore by hand with the app stopped. Load into a fresh database first; only swap it in after the dump applies cleanly and the row counts look right. Restore the database and uploads from the same `<timestamp>` so `.hash-index` stays consistent with the restored rows.

```sh
docker compose stop app
docker compose exec postgres createdb -U weddingdb weddingdb_restore
gzip -dc backups/weddingdb_<timestamp>.sql.gz | docker compose exec -T postgres psql -X -U weddingdb -d weddingdb_restore -v ON_ERROR_STOP=1 --single-transaction
docker compose exec postgres psql -U weddingdb -d weddingdb_restore -c "SELECT count(*) FROM guest_records;"
```

Restore the matching uploads archive into the volume (this clears the volume first):

```sh
docker run --rm -i -v weddingdb_uploads:/uploads alpine:3.21 sh -c 'rm -rf /uploads/* /uploads/.[!.]* /uploads/..?*; tar -C /uploads -xzf -' < backups/uploads_<timestamp>.tar.gz
```

To replace the live database, keep the old one aside until the new one is verified:

```sh
docker compose exec postgres psql -U weddingdb -d postgres -c 'ALTER DATABASE weddingdb RENAME TO weddingdb_prev'
docker compose exec postgres psql -U weddingdb -d postgres -c 'ALTER DATABASE weddingdb_restore RENAME TO weddingdb'
docker compose start app
# once the app works: docker compose exec postgres dropdb -U weddingdb weddingdb_prev
```

### Pruning orphaned uploads

A crash between saving a file and appending its index line can leave files in the uploads volume that no `.hash-index` line names, and nothing reclaims them. `cmd/prune-uploads` lists or deletes them, and it is built into the runtime image. Stop the app, then run it against the mounted volume:

```sh
docker compose stop app
docker compose run --rm --no-deps app /app/prune-uploads -dir /app/uploads           # dry run, prints candidates and a count
docker compose run --rm --no-deps app /app/prune-uploads -dir /app/uploads -delete   # removes them
```

For a local (non-Docker) backend run, use `cd backend && go run ./cmd/prune-uploads -dir ./uploads [-delete]`.

It reads `<dir>/.hash-index` and only considers regular files directly in the directory, skipping dotfiles, symlinks and subdirectories. A missing index is an error and deletes nothing, and a failed delete makes the command exit non-zero. `-older` defaults to `24h`: younger files are never candidates, so an upload still being written is safe. Do not run it when the index may be missing or stale relative to the volume, such as after restoring database and uploads from different snapshots.

### Updating

```sh
docker compose pull migrate app && docker compose stop app && docker compose up -d
```

Stop the app before `up`: the migrate job can apply destructive schema changes (a re-keyed primary key, a dropped legacy column) that an old app instance still running against the schema cannot serve safely. With the app stopped, `migrate` finishes before the new `app` starts.

New releases are tagged `v*`, and `latest` tracks the newest tag. Images are published without the `v` (tag `v0.14.6` publishes `:0.14.6`). To pin a version, use `ghcr.io/darknesskiller/weddingdb:0.14.6`. Do not upgrade on an event day.

The compose network is pinned to `172.30.255.0/28` so `TRUSTED_PROXIES` can trust only its gateway. A stack created before that pin keeps its old network, and Compose stops with a network config error. Run `docker compose down` and then `docker compose up -d` once to recreate it. Named volumes survive `down`; never add `-v`, which deletes the database.

## Local development

### Frontend

```sh
cd frontend
npm install
npm run dev
```

Server runs at `http://localhost:5173`. Vite proxies `/api` and `/uploads` to `http://localhost:8080`, so a backend must be running.

### Backend

```sh
cd backend
# Copy and configure .env
cp .env.example .env
# Edit .env with your database credentials

# The migrate job creates the schema; it needs only DATABASE_URL.
go run ./cmd/migrate/
go run ./cmd/server/
```

Server runs at `http://localhost:8080`.

### Environment variables

| Variable | Description | Default |
|----------|-------------|---------|
| `DATABASE_URL` | PostgreSQL connection string | none |
| `REDIS_URL` | Redis connection string | `redis://localhost:6379` |
| `JWT_SECRET` | Secret for JWT signing (required) | none |
| `PORT` | Server port | `8080` |
| `PUBLIC_URL` | Public server URL (used in OpenAPI spec) | `http://localhost:{PORT}` |
| `CORS_ORIGIN` | Allowed CORS origin (credentials allowed only for this origin; unset reflects request origin without credentials) | `http://localhost:5173` |
| `TRUSTED_PROXIES` | Comma-separated IPs/CIDRs of reverse proxies whose `X-Forwarded-For` is trusted. List proxy hops only: a client inside a trusted range can forge its address and bypass rate limits | unset (header ignored); compose sets `127.0.0.1/32,172.30.255.1/32` (loopback and the pinned `172.30.255.0/28` network gateway) |
| `OTEL_ENABLED` | Enable OpenTelemetry tracing | `false` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | OTLP HTTP endpoint | `http://localhost:4318/v1/traces` |
| `OTEL_LOG_SQL` | `all` records SQL text on `gorm.query` spans (may contain PII) | off |
| `OTEL_LOG_BODY` | `all` records JSON request/response bodies on request spans (passwords masked) | off |

### Lint hook

`.githooks/pre-commit` lints `backend/` before every commit; enable it once per clone:

```sh
git config core.hooksPath .githooks
```

Needs `golangci-lint` v2 on `PATH` and a C compiler (the backend builds cgo SQLite).

### Background dev server

```sh
nohup sh -c 'cd frontend && npm run dev -- --host 0.0.0.0 --port 5173' > /tmp/weddingdb-dev.log 2>&1 & disown
```

## Observability

### Tracing (Jaeger)

Opt-in tracing with a local Jaeger. The compose file ships a `jaeger` service behind the `tracing` profile, plus a one-shot `jaeger-init` container that hands the `weddingdb_jgdata` volume to Jaeger's UID 10001 before it starts. Compose passes `OTEL_ENABLED`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_LOG_BODY`, and `OTEL_LOG_SQL` through from the environment:

```sh
OTEL_ENABLED=true OTEL_EXPORTER_OTLP_ENDPOINT=http://jaeger:4318/v1/traces \
  docker compose --profile tracing up -d jaeger app
```

Jaeger UI at `http://localhost:16686`. Request spans record the route pattern, the status code, and optionally bodies as span events. Every DB query gets a `gorm.query` span with the rows returned, and with `OTEL_LOG_SQL=all` the SQL text as an event. Bodies mask passwords as `***`. The Badger storage backend keeps traces in the `weddingdb_jgdata` volume.

## Pages

| Route | Description |
|-------|-------------|
| `/dashboard` | Stats overview, recent activity, table occupancy |
| `/guests` | Guest list with search, filter, status badges |
| `/seating` | Interactive banquet hall map (most important page) |
| `/search` | Guest search with check-in workflow |
| `/reservation` | Guest registration with seat picker |
| `/tables` | Table overview with capacity bars |
| `/users` | Admin user management |
| `/settings` | Kiosk settings: branding, background, logo placement, idle reset |
| `/change-password` | Change password (post-login for forced changes) |
| `/kiosk` | Standalone guest self-service kiosk |
| `/reports` | Report exports (CSV/XLSX) for angpao data |

## API endpoints

### Auth

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/auth/login` | Login, returns access + refresh tokens |
| POST | `/api/auth/register` | Register new user account |
| POST | `/api/auth/refresh` | Refresh access token |
| POST | `/api/auth/logout` | Revoke refresh + blacklist access token |
| POST | `/api/auth/select-wedding` | Select wedding context |
| POST | `/api/auth/change-password` | Change password |

### Admin and users

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/users` | List admin users |
| POST | `/api/users` | Create admin user |
| DELETE | `/api/users/{id}` | Delete admin user |
| GET | `/api/users/{id}/weddings` | Get user wedding assignments |
| PUT | `/api/users/{id}/weddings` | Assign weddings to user |
| PUT | `/api/users/{id}/role` | Update user role |
| POST | `/api/users/{id}/reset-password` | Reset user password |
| PUT | `/api/users/{id}/revoke` | Revoke all user tokens (admin only) |

### Weddings

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/weddings` | List weddings |
| POST | `/api/weddings` | Create wedding |
| GET | `/api/weddings/{id}` | Get wedding |
| PUT | `/api/weddings/{id}` | Update wedding |
| PUT | `/api/weddings/{id}/kiosk` | Update kiosk settings |
| DELETE | `/api/weddings/{id}` | Delete wedding |
| POST | `/api/upload` | Upload image (multipart; 5 MiB cap) |

### Tables, guests and seating

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/weddings/{wid}/tables` | List tables |
| POST | `/api/weddings/{wid}/tables` | Create table |
| PUT | `/api/weddings/{wid}/tables/{id}` | Update table |
| DELETE | `/api/weddings/{wid}/tables/{id}` | Delete table |
| GET | `/api/weddings/{wid}/guests` | List guests (cursor pagination: `?cursor=&limit=`, returns `nextCursor`) |
| POST | `/api/weddings/{wid}/guests` | Create guest |
| GET | `/api/weddings/{wid}/guests/{id}` | Get guest |
| PUT | `/api/weddings/{wid}/guests/{id}` | Update guest |
| DELETE | `/api/weddings/{wid}/guests/{id}` | Delete guest |
| POST | `/api/weddings/{wid}/guests/{id}/checkin` | Check in guest |
| POST | `/api/weddings/{wid}/guests/{id}/checkout` | Check out guest |
| POST | `/api/weddings/{wid}/guests/{id}/seat` | Assign seat |
| DELETE | `/api/weddings/{wid}/guests/{id}/seat` | Unassign seat |
| POST | `/api/weddings/{wid}/guests/sync` | Replay queued offline mutations (batch, per-item result) |
| POST | `/api/weddings/{wid}/guests/import` | Bulk import guests (1,000 guests per wedding, counted per person) |
| GET | `/api/weddings/{wid}/guests/search?q=` | Search guests |
| GET | `/api/weddings/{wid}/occupancy` | Table occupancy |
| GET | `/api/weddings/{wid}/layout` | Get hall layout (tables + elements with positions) |
| PATCH | `/api/weddings/{wid}/layout` | Save hall layout (atomic replace) |

Guest limit: 1,000 guests per wedding, counted per person. A guest entry for a couple counts as two.

Bulk import is strict per row, matching single create: a blank name or an `rsvp` outside confirmed/pending/declined/no_response rejects the whole request with 400, and no rows are imported.

The server search endpoints (`/guests/search`) exist for external clients. The SPA does not call them for type-ahead: it ranks guest and pinyin matches in the browser (`frontend/src/lib/utils/guestSearch.ts`) so search works offline. The two orderings are not identical by design.

### Reports and realtime

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/weddings/{wid}/reports/angpao?format=csv\|xlsx` | Export angpao report (CSV or Excel) |
| GET | `/api/weddings/{wid}/events` | SSE stream for real-time guest events (auth via `Authorization: Bearer <jwt>`; a `?token=` query parameter is rejected with 401) |

### Public endpoints (no auth required)

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/public/weddings/{wid}/guests` | List guests (public view; includes `pinyin`, no contact fields or attendance status) |
| GET | `/api/public/weddings/{wid}/guests/search?q=` | Search guests (public) |
| GET | `/api/public/weddings/{wid}/tables` | List tables (public) |
| GET | `/api/public/weddings/{wid}/kiosk` | Get kiosk settings (includes `kioskIdleResetSeconds`, 0 = off) |
| GET | `/api/public/weddings/{wid}/layout` | Get hall layout (public view) |

### Offline and kiosk behavior

- Guest mutations, including check-in with an optional note, queue in `localStorage` (`offline_queue_{wid}`) and replay through `/guests/sync`.
- Staff and kiosk guest lists cache in `localStorage` (`offline_cache_{wid}`). A failed fetch falls back to the cache; the kiosk labels it "Offline copy".
- Kiosk and staff search run in the browser over the synced guest list. Public guest JSON includes `pinyin` so Chinese names match romanized input. No request is made while typing.
- `kioskIdleResetSeconds` is opt-in per wedding and defaults to 0 (off). Set it through `PUT /api/weddings/{id}/kiosk`; the kiosk clears the query and selected guest after that much inactivity.
- Cold offline start is not supported yet: there is no service worker, so the SPA shell must be loaded once before the network drops.

## Operations notes

### Compose credentials and network exposure

Set `POSTGRES_PASSWORD`, `REDIS_PASSWORD`, and `JWT_SECRET` in the root `.env` before starting Compose. Compose interpolates `POSTGRES_PASSWORD` and `REDIS_PASSWORD` verbatim into the app's `DATABASE_URL` and `REDIS_URL`, so both must be URL-safe: generate them with `openssl rand -hex 32` (hex needs no URL encoding; passwords containing `/`, `#`, or `?` break URL parsing and the app exits at startup). For local backend runs, keep `DATABASE_URL` and `REDIS_URL` credentials in sync with these passwords.

The app binds to `127.0.0.1:8080`. Put a reverse proxy with TLS in front before exposing it publicly. Redis is available only on the Compose network. Compose caps the json-file logs of `app`, `postgres`, `redis`, and `jaeger` at 10 MB x 5 files, and sets CPU/memory limits on those services; Dragonfly is additionally capped with `--maxmemory=256mb` and one proactor thread.

Existing Postgres volumes keep their old password: changing `.env` does not update the database role. Open `docker compose exec postgres psql -U weddingdb -d postgres` and run `ALTER ROLE weddingdb WITH PASSWORD 'your-new-password';`, matching `POSTGRES_PASSWORD`. Then recreate the app with `docker compose up -d app`. Do not delete the volume to rotate credentials.

To rotate `REDIS_PASSWORD`: update `.env`, then recreate `redis` and `app` together with `docker compose up -d redis app`. Dragonfly reads the password from `--requirepass` at start and the app from `REDIS_URL`; recreating only one side leaves them disagreeing, so Redis authentication fails closed (auth and rate limits return 503 and SSE breaks) until both are recreated. Expect a brief outage; the Redis data holds rate-limit, token-revocation, and SSE-lease state.

To rotate `JWT_SECRET`: update `.env` and recreate the app with `docker compose up -d app`. Existing access tokens become invalid immediately and users must refresh or sign in again. Opaque refresh tokens are stored in Postgres and keep working, and revoked tokens stay revoked.

## Reference docs

- [`CODING_STANDARDS.md`](../../CODING_STANDARDS.md): rules and behaviour for offline sync, auth and token revocation, pagination, and input limits
- [`docs/adr/001-offline-sync.md`](../adr/001-offline-sync.md): local-first door operations and offline sync
- [`docs/adr/002-otel-tracing.md`](../adr/002-otel-tracing.md): OpenTelemetry tracing design
- [`docs/adr/003-per-column-lww.md`](../adr/003-per-column-lww.md): per-column last-write-wins for guest edits
