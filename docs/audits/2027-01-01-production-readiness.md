# Production-readiness audit — 2027-01-01

Commit 6005733 (master). Scope: security, UI/UX, reliability. 6 finder agents + adversarial verification per batch (16 agents). Result: 68 confirmed, 4 plausible, 1 refuted.

Baseline: frontend `svelte-check` 0 errors, 365/365 vitest pass; backend `go vet` clean, `go test -p 1 ./...` all 11 packages pass (DB/Redis integration tests skip without TEST_DATABASE_URL/TEST_REDIS_ADDR).

## Confirmed (code-verified)

### [high] restore-db.sh silently drops existing <db>_restore and <db>_prev databases
*Dimension: ops-deployment — `restore-db.sh:27` — verdict: CONFIRMED*

**Evidence:** restore-db.sh:22-23 defines `SCRATCH="${DB_NAME}_restore"` and `PREV="${DB_NAME}_prev"`; line 27 runs `docker exec "$CONTAINER" dropdb -U "$DB_USER" --if-exists -- "$SCRATCH"` before the target-exists check at line 37, and line 45 runs `dropdb ... --if-exists -- "$PREV"`. docs/dev/README.md:133 recommends restoring into a fresh database literally named `weddingdb_restore`, which is the SCRATCH name used for the normal target `weddingdb`.

**Failure scenario:** Operator follows docs/dev/README.md:133 and keeps a restored copy in `weddingdb_restore`. Later they run `./restore-db.sh backups/next.sql.gz weddingdb` (even without --force, because line 27 runs before the refusal at line 37). The script silently drops the kept `weddingdb_restore` database before loading or refusing. A pre-existing `weddingdb_prev` rollback copy is likewise dropped at line 45.

**Fix:** Use a unique scratch/prev name (timestamp/PID/random), refuse to drop a database not created by this run, and only drop PREV after the rename succeeds.

**Verifier:** restore-db.sh:27 drops $SCRATCH before the exists check at :37 and even when :39 refuses (trap at :26 also drops $SCRATCH). docs/dev/README.md:133 names the kept copy `weddingdb_restore`, which is exactly SCRATCH when DB_NAME=weddingdb (the documented --force target at :149), so a later restore to weddingdb silently deletes the kept copy even without --force. The PREV clause is real but narrower: :45 runs only in the --force branch, and a normal successful restore drops PREV at :53, so a lingering PREV only exists after a failed rollout/rollback.

### [high] Offline/queued/sync-error banners render behind the fixed header; count and Sync now/Retry are unreadable and unclickable
*Dimension: ux-accessibility — `frontend/src/routes/[wid]/+layout.svelte:286` — verdict: CONFIRMED*

**Evidence:** Banners are the first in-flow children of `.main-area`, BEFORE `<Header />`: `{#if offline}<div class="offline-banner" role="status">Offline — changes queued...` / `{:else if queued}<div class="offline-banner queued">... <button onclick={() => syncNow?.()}>Sync now</button>` / `{#if stale ... Retry}` / `{#if loadError ... Retry}` / `{#if syncError ...}` (+layout.svelte:286-299). `.offline-banner` has no `position` (`z-index: 40` only, line 392-397). Header is `position: fixed; top: 0; left: 0; right: 0; z-index: 50; height: 3.5rem` with `material-glass` background (Header.svelte:109-122). `.main-content { padding-top: 3.5rem }` (layout:372-380). So the ~28px banners paint at y=0-28 under the 56px header (z-50 > z-40), while `.main-content` starts after the banner and pushes page content down 28px. This contradicts the documented recovery UX (CODING_STANDARDS: 'the header shows the queued count', Retry/Sync controls).

**Failure scenario:** Receptionist loses WiFi on the phone; the red 'Offline — changes queued (3)' bar, and on reconnect '3 queued — syncing on reconnect | Sync now', 'Showing saved guests — Retry', 'Could not load guests | Retry' and 'Could not sync changes' all sit behind the translucent fixed header: text is blurred/illegible and the 'Sync now'/'Retry' buttons are hit-tested by the header, so the user sees no reliable offline/queued state (only an unexplained 28px gap/content shift) and cannot trigger manual sync or retry.

**Fix:** Render the banners below the fixed header (after `<Header />` inside `.main-content`, or fixed at `top: calc(3.5rem + env(safe-area-inset-top))` with z-index > 50), and keep them in the scroll flow so their presence is visible and buttons clickable.

**Verifier:** Verified in +layout.svelte:286-299: the offline/queued/stale/loadError/syncError banners are static-positioned in-flow children of `.main-area` starting at y=0, before `<Header/>`. Header is `position:fixed; top:0; left:0; right:0; z-index:50; height:3.5rem` with `.material-glass` translucent background (Header.svelte:81,109-122; app.css:103-107). Banners have `z-index:40` on a static element (no effect) and paint under the fixed header; their Sync now/Retry buttons are hit-tested by the header. `.main-content { padding-top: 3.5rem }` starts after the banner, producing the 28px gap. No accepted-design excuse in CODING_STANDARDS/ADR. Core offline recovery controls are unreadable/unclickable → high.

### [medium] Unbounded refresh-token row growth via uncapped successful Login/Refresh
*Dimension: backend-security — `backend/internal/services/auth_service.go:118` — verdict: CONFIRMED*

**Evidence:** `Login` unconditionally persists a fresh 7-day refresh token: `if err := s.tokenRepo.Save(ctx, refresh); err != nil {` (auth_service.go:118); `Refresh` creates another row on every rotation via `replacement, err := s.buildRefreshToken(admin.ID, weddingID, tv)` (auth_service.go:260) and `tx.Create(replacement)` (repository/token_repo.go:43). Expiry is `ExpiresAt: time.Now().Add(7 * 24 * time.Hour)` (auth_service.go:763), and the cleanup only removes rows past expiry plus 7 days: `tokenRepo.DeleteExpired(context.Background(), time.Now().Add(-tokenRetention))` with `tokenRetention = 7 * 24 * time.Hour` (bootstrap.go:213,223). There is no per-user session/token cap. Successful logins and refreshes are not counted by the IP failure cap (`CheckLoginIPRate` only reads the failure counter, auth_service.go:391-401; `RecordLoginIPFailure` is only called on `ErrInvalidCredentials`, handlers/auth.go:136-138), so only the 25/s per-IP `CheckAuthRate` bucket applies. Any self-registered account (public `POST /api/auth/register`) can therefore grow `refresh_tokens` without bound and drive DB writes on every request.

**Failure scenario:** Attacker calls public `/api/auth/register`, logs in once, then loops `POST /api/auth/refresh` at 25 req/s from one IP. Rate checks pass (successful auth is not in the failure counter); every call rotates the token, inserts a new `refresh_tokens` row (7-day expiry, retained up to 14 days by cleanup) and performs several DB/Redis operations. One IP sustains ~2.1M rows/day and ~5-7 GB of accumulated rows over the 14-day retention window, plus DB load, without any elevated privilege.

**Fix:** Cap active/retained refresh-token rows per user (revoke oldest sessions beyond a small limit), rate-limit successful Login/Refresh per account as well as per IP, and/or shorten the rotated-row retention; restrict or gate public self-registration.

**Verifier:** Verified in /home/itsgoyoung/Projects/WeddingDB/backend/internal/services/auth_service.go: Login always builds and saves a 7-day refresh row (114-120), Refresh mints a replacement (260) and TokenRepo.Rotate inserts it while keeping the consumed row (/home/itsgoyoung/Projects/WeddingDB/backend/internal/repository/token_repo.go:29-44). Only DeleteExpired prunes rows, with cutoff now-7d against +7d expiry (/home/itsgoyoung/Projects/WeddingDB/backend/internal/bootstrap/bootstrap.go:213,223,382), so rows created by successful auth live ~14-15 days; no per-user/session cap or rotation-row pruning exists. Successful login/refresh bypass the failure counters: CheckLoginIPRate only reads cred:ip failures (auth_service.go:391-401), RecordLoginIPFailure runs only on wrong credentials (/home/itsgoyoung/Projects/WeddingDB/backend/internal/handlers/auth.go:136-138), and Refresh only hits CheckAuthRate (25/s/IP). Public registration gives any attacker an account. CODING_STANDARDS.md:533-534 notes expired rows pile up between cleanups but does not excuse attacker-driven unbounded growth; scenario holds (25 req/s sequential/parallel rotation chains; 2.1M rows/day/IP, ~14-day retention).

### [medium] Default Swagger UI loads unpinned third-party script on the app origin that holds session tokens
*Dimension: backend-security — `backend/internal/config/server.go:54` — verdict: CONFIRMED*

**Evidence:** OpenAPI UI stays enabled: `UIHandler: func(specURL string) http.Handler { return fuego.DefaultOpenAPIHandler(specURL) }` (config/server.go:54-56) with neither `Disabled` nor `DisableSwaggerUI` set. Fuego's `RegisterOpenAPIRoutes` registers `/swagger/` and `/swagger/openapi.json` publicly (fuego v0.20.0 openapi.go:121-132, server.go:150-156). `DefaultOpenAPIHTML` loads `<script src="https://unpkg.com/@stoplight/elements/web-components.min.js"></script>` with no version and no integrity attribute. `SetSecurityHeaders` sets `Content-Security-Policy: object-src 'none'; base-uri 'self'; frame-ancestors 'none'` (middleware/headers.go:12) with no `script-src`, so external scripts are allowed. Per CODING_STANDARDS the SPA stores the access and refresh JWTs in `sessionStorage` under the app origin.

**Failure scenario:** A staff user opens `https://<app>/swagger/`. Any compromise of unpkg.com, the unpinned `@stoplight/elements` package, or the unpkg TLS/DNS path executes arbitrary JavaScript in the app origin; that script reads `sessionStorage` (`weddingdb_session` refresh token, valid 7 days) and calls the API to exfiltrate all wedding/guest data. The public `/swagger/openapi.json` also exposes the full admin API schema to unauthenticated callers.

**Fix:** Disable Swagger UI in production (`DisableSwaggerUI: true`, optionally `Disabled: true`) or self-host a pinned Swagger UI build with SRI and a route-specific strict CSP (`script-src 'self'`).

**Verifier:** Verified: /home/itsgoyoung/Projects/WeddingDB/backend/internal/config/server.go:48-57 passes only Info and UIHandler and leaves Disabled/DisableSwaggerUI false, so fuego defaults SpecURL=/swagger/openapi.json and SwaggerURL=/swagger remain (fuego engine.go:83-99; openapi.go:121-132; server.go:149-157 register them publicly at server root). DefaultOpenAPIHTML loads unpinned https://unpkg.com/@stoplight/elements/web-components.min.js with no integrity (fuego openapi_handler.go:12-22). SetSecurityHeaders sets CSP without script-src (/home/itsgoyoung/Projects/WeddingDB/backend/internal/middleware/headers.go:12), so the external script is allowed; same-origin script can read sessionStorage weddingdb_session (CODING_STANDARDS.md:551-555) when staff navigate to /swagger/ in the logged-in tab. Caveat: a fresh tab has empty sessionStorage, so token theft needs same-tab navigation, but supply-chain XSS on the app origin and public schema exposure are real. Medium appropriate.

### [medium] Bootstrap admin password is not validated against the password policy
*Dimension: backend-security — `backend/internal/bootstrap/bootstrap.go:175` — verdict: CONFIRMED*

**Evidence:** First-boot seeding only checks non-empty and one literal placeholder: `password := os.Getenv("ADMIN_BOOTSTRAP_PASSWORD"); if password == "" { log.Fatal(...) } if password == "replace-with-a-strong-one-time-password" { log.Fatal(...) }` (bootstrap.go:171-177), then hashes and stores it for fixed email `admin@weddingdb.local` with `ForcePasswordChange: true` (bootstrap.go:182-189). The policy used for every other password (`validatePassword`, handlers/auth.go:24-53: ASCII printable, 8-72 chars, letter+digit+symbol) is not applied; the bootstrap package cannot call the handler helper. The account lockout is keyed by email+IP (`loginFailKey`, auth_service.go:375-377), so distributed guessing of the known bootstrap email is not bounded per account.

**Failure scenario:** Operator sets `ADMIN_BOOTSTRAP_PASSWORD=changeme` (passes the only two checks). A distributed attacker guesses the known fixed account `admin@weddingdb.local` (each IP gets 10 failures/min and 25 reservations/15min). On login the token has `fpc=true`; the attacker calls `POST /api/auth/change-password`, which skips the current-password proof because both the DB flag and `fpc` claim are set (handlers/auth.go:259-269), sets their own password, and obtains full admin access.

**Fix:** Apply the same password policy used by `validatePassword` to `ADMIN_BOOTSTRAP_PASSWORD` (move the policy into `services` so bootstrap can call it), and consider rejecting weak/short bootstrap secrets at boot as is done for `JWT_SECRET`.

**Verifier:** Verified: /home/itsgoyoung/Projects/WeddingDB/backend/internal/bootstrap/bootstrap.go:171-189 rejects only empty and the literal placeholder, then bcrypt-hashes whatever ADMIN_BOOTSTRAP_PASSWORD is and seeds fixed admin@weddingdb.local with ForcePasswordChange. validatePassword (/home/itsgoyoung/Projects/WeddingDB/backend/internal/handlers/auth.go:24-53) is called only from Register/ChangePassword/Admin create/reset (admin.go:94,291); nothing checks bootstrap min length/charset/complexity (only bcrypt's 72-byte error incidentally rejects very long values). docs/dev/README.md:93 says 'whatever you set' with placeholder rejection and instructs a strong one-time password; README.md:50,54 likewise. That documents the flow but does not accept weak admin passwords, and lockout key is email+IP (auth_service.go:375-377), so distributed guessing is bounded only per IP; fixed email is documented. Login still mints fpc=true tokens; AuthMiddleware allows /api/auth/change-password (/home/itsgoyoung/Projects/WeddingDB/backend/internal/middleware/auth.go:16,46-54), and ChangePassword skips current-password proof when both DB flag and fpc claim are set (handlers/auth.go:259-269). Scenario follows if operator config is weak; medium defensible.

### [medium] Lock-timeout (55P03) is converted to a generic 500 by several write handlers, bypassing the documented 503 retry contract
*Dimension: backend-reliability — `backend/internal/handlers/layout.go:229` — verdict: CONFIRMED*

**Evidence:** CODING_STANDARDS.md:88-91 and config/server.go:42-44 promise that the global error handler maps Postgres 55P03 to HTTP 503 "Busy saving another change, please retry". That only works when handlers return the error unchanged. Several wedding-row-locking write handlers swallow it into a typed 500 instead: layout.go:228-229 `log.Printf("layout save error: %v", err); return nil, fuego.InternalServerError{Title: "Failed to save layout"}`; table.go:87-88 (`LockWedding` in TableService.Create -> "Failed to create table"); table.go:145-146 (`LockWedding`/`lockTable` -> "Failed to update table"); wedding.go:293-294 (`WeddingRepo.Update` -> "Failed to update kiosk settings"); guest.go:429-430 (BulkCreate -> "Bulk import failed"). Compare wedding.go:137-139 which returns `weddingUpdateError(err)`, i.e. the raw error, for the exact same `WeddingRepo.Update` call and therefore does get the 503.

**Failure scenario:** Two admins save large layouts concurrently (SaveLayout updates up to 1000 tables under the wedding row lock): the waiter exceeds `SET LOCAL lock_timeout = '5s'`, Postgres returns 55P03, LayoutHandler.Save logs it and returns fuego.InternalServerError -> HTTP 500 "Failed to save layout" instead of HTTP 503 "Busy saving another change, please retry". Same for an import of 800 guests racing a kiosk-settings save, or two concurrent bulk imports: the client sees a permanent-looking 500 and is not told to retry a transient conflict.

**Fix:** Return the raw error from these handlers (or map 55P03 explicitly, e.g. with a shared helper wrapping the global handler's check) so the documented 503 reaches the client.

**Verifier:** The global error handler only maps *pgconn.PgError 55P03 when the handler returns the raw/wrapped error (config/server.go:42-44). layout.go:228-229, table.go:87-88 and 145-146, wedding.go:293-294, guest.go:429-430 all replace the error with fuego.InternalServerError, discarding the PgError before the global handler sees it. Every cited path does set lock_timeout: LayoutRepo.SaveLayout calls setLockTimeout (layout_repo.go:56), TableService.Create/Update call LockWedding (table_service.go:37,69), WeddingRepo.Update calls setLockTimeout (wedding_repo.go:54), BulkCreate calls guestCountLocked -> LockWedding (guest_service.go:68). wedding.go:137-139 returns weddingUpdateError(err) raw for the same Update and does get 503. CODING_STANDARDS.md:88-91 states the 503 contract; TestLockTimeoutIsRetryable only tests the global handler. Confirmed; medium is fair.

### [medium] postgres and redis have no restart policy; host reboot leaves the stack down
*Dimension: ops-deployment — `docker-compose.yml:53` — verdict: CONFIRMED*

**Evidence:** Only `app` sets `restart: unless-stopped` (docker-compose.yml:40). `postgres` (lines 53-67) and `redis` (lines 69-76) define no `restart:` key, so Docker's default policy `no` applies; `jaeger` (lines 78-92) also has none.

**Failure scenario:** Host reboot or Docker daemon restart: only the app container is restarted (restart: unless-stopped); postgres and redis stay stopped. bootstrap.Init then calls `log.Fatal("Failed to connect to database...")` or the Redis ping log.Fatal (bootstrap.go:59-86), the app exits and enters a restart loop, and the deployment stays unavailable until someone manually runs `docker compose up -d`.

**Fix:** Add `restart: unless-stopped` to postgres and redis (and jaeger if kept running), or ensure a boot service runs `docker compose up -d`.

**Verifier:** docker-compose.yml sets restart only for app (:40); postgres (:53-67), redis (:69-76), and jaeger have no restart key, so Docker's default `no` applies (migrate's `no` at :51 is intentional). After a host/daemon restart the app restarts and loops on bootstrap.go:61/:85 log.Fatal while DB/Redis stay down. Availability loss only, recovered by manual `docker compose up -d`; no data loss, so medium rather than high.

### [medium] restore-db.sh --force cannot restore while app is running and drops PREV first
*Dimension: ops-deployment — `restore-db.sh:46` — verdict: CONFIRMED*

**Evidence:** restore-db.sh:45-46 runs `dropdb ... --if-exists -- "$PREV"` and then `psql ... -c "ALTER DATABASE \"$DB_NAME\" RENAME TO \"$PREV\""`. PostgreSQL refuses ALTER DATABASE RENAME while other sessions are connected; the app keeps a pool of up to 20 connections (`bootstrap.go:65 sqlDB.SetMaxOpenConns(20)`). docs/dev/README.md:149 gives the --force restore command without saying to stop the app (contrast line 155 for prune-uploads: 'with the app stopped').

**Failure scenario:** With the stack running, operator runs `./restore-db.sh backups/file.sql.gz weddingdb --force` as documented. The scratch import and row counts succeed, then `ALTER DATABASE "weddingdb" RENAME TO "weddingdb_prev"` fails with `database "weddingdb" is being accessed by other users`; the script aborts (target intact) but the existing `weddingdb_prev` was already deleted at line 45.

**Fix:** Document stopping the app (or deliberately terminate connections) before --force restore; do not drop PREV until the rename succeeds; use a unique PREV name.

**Verifier:** ALTER DATABASE RENAME cannot run while any session is connected to the database; the running app keeps pooled connections (bootstrap.go:61,65; healthcheck ping every 15s), so --force while running fails at restore-db.sh:46, which docs/dev/README.md:149 documents without saying to stop the app (contrast :155). Line 45 drops PREV before the rename, so an existing rollback copy (only present after a previously failed rollback/swap) is lost while the target is untouched. Medium: target is safe and stopping the app fixes it.

### [medium] Release workflow always moves :latest without ordering/concurrency guards
*Dimension: ops-deployment — `.github/workflows/release.yml:59` — verdict: CONFIRMED*

**Evidence:** release.yml:59-61 unconditionally tags every `v*` push as `:${version}` and `:latest`; there is no top-level `concurrency:` group and no comparison against the previous latest semver. docker-compose.yml:3 and :44 pull `ghcr.io/darknesskiller/weddingdb:latest` for app and migrate.

**Failure scenario:** After v0.15.0 is released, a maintenance tag such as v0.14.7 (on master, or an out-of-order/parallel tag whose slower arm64 build finishes last) completes Release and moves `:latest` to the older image. Operators following README.md:64 `docker compose pull migrate app && docker compose up -d` deploy the older app; against the already migrated schema (e.g., guest_tombstones PK re-keyed at bootstrap.go:415) old-code deletes fail with 42P10.

**Fix:** Add a concurrency group for Release and only move `:latest` after confirming the tag is newer than the current latest (or stop publishing latest automatically).

**Verifier:** release.yml:59-61 unconditionally pushes both :version and :latest on every v* tag; there is no top-level concurrency and the only guard (:27-30) verifies the tag commit is an ancestor of master, which admits older master commits and out-of-order/parallel runs. README:171 says latest tracks the newest tag, so backward movement violates documented intent. Downgrade is harmful: 34a4c5d (in v0.14.9, not v0.14.6) re-keys guest_tombstones at bootstrap.go:415, and bootstrap.go:293-298 documents old code failing deletes with ON CONFLICT (guest_id) / 42P10. Trigger requires an out-of-order or concurrent tag push (current tag history is monotonic), so medium.

### [medium] Open redirect: decoded [wid] route param interpolated unvalidated into anchor hrefs and API paths
*Dimension: frontend-security — `frontend/src/lib/components/layout/Sidebar.svelte:25` — verdict: CONFIRMED*

**Evidence:** Sidebar builds every nav URL from the raw route param: line 25 `{ href: `/${wid}/dashboard`, ... }` (also lines 26-49) and line 82 `<a href={item.href} ...>`. `wid` comes from `frontend/src/routes/[wid]/+layout.svelte:22` (`let wid = $derived(page.params.wid ?? '')`) and `frontend/src/routes/[wid]/+layout.ts:3-7` returns `params.wid` with no validation. Same pattern in anchors: `frontend/src/routes/[wid]/reservation/+page.svelte:407` `<a href="/{wid}/tables">`, `frontend/src/routes/[wid]/guests/+page.svelte:981,985`, `frontend/src/routes/[wid]/dashboard/+page.svelte:252`, `frontend/src/lib/components/ui/MoveGuestDrawer.svelte:148`. SvelteKit decodes route params with `decodeURIComponent` (`node_modules/@sveltejs/kit/src/utils/routing.js:224`) after `decode_pathname` (`decodeURI`, which leaves `%2F`; `utils/url.js:92`). Verified with node against the kit's own parse_route_id/exec: route `/[wid]/dashboard` matched `/%2F%2Fevil.com/dashboard` -> `params.wid = "//evil.com"`; template built `///evil.com/dashboard`; `new URL('///evil.com/dashboard','https://app.example').href` = `https://evil.com/dashboard`. SvelteKit's click handler (`runtime/client/utils.js:133-148`) resolves `a.href` off-origin, marks it external and lets the browser follow it. The same decoded `wid` is interpolated unencoded into `/api/weddings/${wid}/...` calls (`frontend/src/lib/api/guests.ts:121`, `tables.ts:4`, `dashboard.ts:15`, `reports.ts:40`), so the path can normalize to another same-origin API path.

**Failure scenario:** Logged-in staff opens `https://app.example/%2F%2Fevil.com/seating`. SvelteKit matches `[wid]/seating` with `params.wid = //evil.com`; the layout's `validateToken` (`fetch('/api/weddings')`) succeeds, so `authChecked=true` and the app shell renders with Sidebar hrefs `///evil.com/dashboard`, `///evil.com/guests`, etc. Staff clicks "Guests": the browser resolves the anchor to `https://evil.com/guests` and performs an off-origin navigation (a protocol-relative open redirect; also bypasses SvelteKit route guards). On pages such as guests, `listTables('//evil.com')` fails, and the error-state links `/\{wid}/tables` are also off-origin.

**Fix:** Validate `wid` to the server id charset (RawURL-encoded UUID `^[A-Za-z0-9_-]+$` or UUID form; see `backend/internal/utils/encoding.go`) in `frontend/src/routes/[wid]/+layout.ts` (and kiosk layout) and reject invalid params before rendering; never interpolate a raw decoded param into href/goto/API paths. Encoding alone is not sufficient for internal links because SvelteKit decodes params back; rejecting non-id values or using a lookup/redirect is required.

**Verifier:** Decoded route param is unvalidated: SvelteKit decode_pathname+decodeURIComponent turns %2F%2Fevil.com into wid='//evil.com', Sidebar hrefs become '///evil.com/...' which node resolves to https://evil.com, and the client link handler treats those anchors as external. Caveat: on the stock Go spaHandler bootstrap.go:430-436, direct single-encoded '/%2F%2Fevil.com/seating' yields PathValue '//evil.com/seating' and 404s, so that exact first step needs the double-encoded variant ('/%252F%252Fevil.com/seating' loads the shell with wid '%2F%2Fevil.com'; clicking a sidebar link client-navigates to decoded wid '//evil.com', after which sidebar anchors are off-origin) or the kiosk localStorage chain. Code flaw and reachable open redirect confirmed.

### [medium] weddingId store reads/writes localStorage unguarded: throws during boot and aborts the wedding layout effect
*Dimension: frontend-reliability — `frontend/src/lib/stores/weddingId.ts:16` — verdict: CONFIRMED*

**Evidence:** Module init `return localStorage.getItem('weddingdb_wedding_id') ?? '';` (line 5) and `setWeddingId`: `localStorage.setItem('weddingdb_wedding_id', id);` (line 16) have no try/catch, unlike every other storage path in scope (`guestEvents.ts:199-207` catches QuotaExceededError and toasts, `queue.ts:28-34` wraps setItem, `stores/index.ts:49-55` and 99-104 catch). Call sites run synchronously in critical setup: `routes/[wid]/+layout.svelte:70` `setWeddingId(forWid);` is the first statement after `if (!forWid) return;` in the `$effect`, BEFORE the async IIFE (line 197) that sets `authChecked = true` and registers listeners; `routes/kiosk/[wid]/+page.svelte:298` calls `setWeddingId(wid)` at the top of `onMount` before `loadGuests`/`loadLayout`/`loadKioskConfig`; `routes/login/+page.svelte:152` calls it before `claimQueues`/`goto`.

**Failure scenario:** Device storage is full (a precondition the code already expects: `seedGuests` catches the cache quota error and toasts 'Offline copy not saved (device storage full)', and `queue.ts` throws 'Offline storage is full' near the 500 cap) or the browser blocks site data (SecurityError on localStorage). (1) Blocked: importing `weddingId.ts` throws inside `getInitialWeddingId` during module evaluation (imported by root `+page.svelte`, the `[wid]` layout, login, kiosk, weddings) -> app fails to boot, blank screen instead of login/kiosk. (2) Quota full: opening `/wid/dashboard` throws at layout line 70; the rest of the `$effect` never runs, `authChecked` stays false, template renders `{#if !authChecked}` spinner forever; kiosk `onMount` throws at line 298 before any fetch -> stuck on 'Loading guests...' even though public endpoints need no storage.

**Fix:** Wrap getItem/setItem/removeItem in try/catch and keep the in-memory store value when storage is unavailable, as `setShowSeatNumbers` and `writeStoredAuth` already do.

**Verifier:** weddingId.ts:5 and :16 lack any try/catch, and getInitialWeddingId runs at module eval (line 10); route chunks for /, /login, /kiosk/[wid], /[wid] transitively import it (client.ts, utils/auth.ts, queue.ts), so SecurityError on blocked site storage aborts route import (kiosk included, though it needs no storage). Under storage that allows reads but throws on writes (zero-quota/private or full quota), setWeddingId at [wid]/+layout.svelte:70 throws before the async IIFE at :197 that sets authChecked=true, leaving the spinner; kiosk onMount :298 throws before loadGuests. Note the quota-full path via overwriting an existing same-length key is narrower than claimed, but the unguarded access is real and inconsistent with guarded storage elsewhere (guestEvents.ts:199-207, queue.ts:28-34, stores/index.ts:52-54,102-104). No ADR/CODING_STANDARDS acceptance covers storage-less boot.

### [medium] Unlocked read-modify-write in enqueue/enqueueBatch overwrites another tab's queued edit; the re-read merge and Web Lock only check the caller's own mutationId
*Dimension: frontend-reliability — `frontend/src/lib/offline/queue.ts:67` — verdict: CONFIRMED*

**Evidence:** `const write = () => { const q = getQueue(wid); foldIntoCreate(q, m); q.push(m); setQueue(wid, q); // ... Re-read and merge by mutationId so its edit survives ours.\n const persisted = getQueue(wid); if (!persisted.some((x) => x.mutationId === m.mutationId)) { ... } ... }; write();` (lines 61-75). The re-read at line 67 happens AFTER `setQueue` at line 64, so any mutation another tab wrote between line 61 and 64 has already been clobbered and is absent from both `q` and `persisted`; `persisted` necessarily contains `m` (we just wrote it), so the merge branch at 68 is skipped and the other tab's write is never restored. The Web Lock callback (lines 80-94) likewise only tests `q.some((x) => x.mutationId === m.mutationId)` and never reconciles the pre-write snapshot. `enqueueBatch` repeats the same pattern: `write(ms)` does unlocked `getQueue`/`setQueue` (113-122) and the locked retry only filters `ms` against the queue (135-136).

**Failure scenario:** Two tabs on the same wedding. Tab A enqueues m1: reads `[m0]`. Before A's `setQueue`, tab B's unlocked write stores `[m0,m2]` and B's `navigator.locks` callback runs, finds m2 present and returns. A's `setQueue` writes `[m0,m1]`, deleting m2. A's lock callback reads `[m0,m1]`, sees m1, returns without restoring m2. B's offline edit is silently lost; after reload/drain only m1 syncs. Same loss between two concurrent `enqueueBatch` calls, and unlocked writes racing `dequeueByIds`/`discardQueued` can resurrect already-applied mutations (replayed idempotently, causing repeat drains/toasts).

**Fix:** Do the read-modify-write inside the Web Lock only (no unlocked fast write), or track the snapshot's mutationIds before writing and under the lock restore every snapshot id that is missing from storage plus add the new one; enforce QUEUE_CAP inside the lock too.

**Verifier:** queue.ts enqueue write() reads at :61, pushes, writes at :64, then re-reads :67 but only tests whether the caller's own mutationId is present; it is always present from :64, so the merge branch is inert for a mutation another tab wrote between :61 and :64 (already overwritten). Web Lock callback :81-93 has no pre-write snapshot and only checks its own mutationId, so it cannot restore the clobbered edit. enqueueBatch :113-136 repeats the same pattern (:135 filters only own ms). Existing test queue.test.ts:678 covers only a write landing after ours (injected inside setItem), not the :61→:64 window. ADR 001/003 amend guest-merge semantics only; the queue comment :416 shortcut is scoped to discardQueued, not enqueue. Multi-tab use is documented/supported, so silent loss of one tab's offline edit is real.

### [medium] iOS standalone safe-area top ignored: header height is border-box with padding-top env(), and ≥640px shorthand resets it; content offset ignores the inset
*Dimension: ux-accessibility — `frontend/src/lib/components/layout/Header.svelte:109` — verdict: CONFIRMED*

**Evidence:** `.app-header { height: 3.5rem; display:flex; align-items:center; padding: 0 1rem; padding-top: env(safe-area-inset-top); ... position: fixed; top: 0 }` and `@media (min-width: 640px) { .app-header { height: 4rem; padding: 0 1.75rem; } }` (Header.svelte:109-138). Global `* { box-sizing: border-box }` (app.css:55) means the 56px height INCLUDES the env() padding, leaving only 56-inset px for the 44px buttons (min-height 44px, Header.svelte:144-152). The 640px shorthand `padding: 0 1.75rem` drops the top inset entirely. `+layout.svelte:372-380` sets `.main-content { padding-top: 3.5rem }` / `4rem` with no env(safe-area-inset-top). app.html:5-8 sets `viewport-fit=cover`, `apple-mobile-web-app-capable=yes`, `black-translucent` so standalone mode has a 47-59px inset on notched iPhones (and ~24px on standalone iPad).

**Failure scenario:** Installed PWA on notched iPhone: safe-area-inset-top=47px, header content box is 56-47=9px tall so the 44px menu/logout buttons overflow to roughly y=29..73, overlapping the top of page content; main-content starts at 56px and does not add the inset. Standalone iPad (width ≥640): padding shorthand wipes padding-top, so header buttons and title sit under the status bar, and content starts under the status-bar area.

**Fix:** Give the header content-driven height: `padding-top: env(safe-area-inset-top)` with no fixed border-box height (or `height: calc(3.5rem + env(safe-area-inset-top))`), keep the inset in the ≥640 media query, and set `.main-content { padding-top: calc(3.5rem + env(safe-area-inset-top)) }` (4rem at ≥640).

**Verifier:** Header.svelte:109-129: `.app-header { height:3.5rem; padding:0 1rem; padding-top:env(safe-area-inset-top) }` with global `* { box-sizing: border-box }` (app.css:56) makes the inset part of the 56px height, leaving 56-inset px for the 44px `min-height` buttons; and the ≥640px `padding: 0 1.75rem` shorthand resets padding-top to 0. `.main-content` padding-top is `3.5rem`/`4rem` with no env() (layout:379,392). app.html sets viewport-fit=cover + apple-mobile-web-app-capable + black-translucent, so standalone mode has a ~47-59px inset. Real layout bug in the declared PWA mode; medium.

### [medium] Keyboard focus indicators on form inputs are suppressed or below contrast/thickness thresholds
*Dimension: ux-accessibility — `frontend/src/routes/[wid]/reservation/+page.svelte:332` — verdict: CONFIRMED*

**Evidence:** The global `:focus-visible { outline: 2px solid var(--color-red); outline-offset: 2px }` is in `@layer base` (app.css:69-73) so Tailwind's `outline-none` utility (utilities layer) wins. 23 inputs/selects/textareas use `outline-none` with only faint rings: e.g. reservation `class={cn("w-full px-4 py-2.5 border rounded-xl text-sm bg-white outline-none transition-all", ... "border-gray-200 focus:border-gold focus:ring-2 focus:ring-gold/15")}` (reservation:332-334, 354-356, 377-379, 394, 492); CheckInModal `focus:outline-none focus:ring-2 focus:ring-red/20 focus:border-red` (CheckInModal:105); guests:818,1000; search:202; settings:229,240,251,262,297; users:298,412,416,420,426,434,518,525; ImageEditor:163. Gold #D4AF37 is ~1.9:1 against white and the 10-20% alpha rings composite to ~1.05-1.2:1; border changes are 1px/1.5px, below WCAG 2.4.11 focus-area thickness.

**Failure scenario:** Keyboard user tabs through New Reservation or the guests/search inputs: the red outline never appears; the only cue is a 1.5px gold border (≈1.9:1) plus a gold/15 or red/10 ring that is essentially invisible on white, so the user loses track of which field is focused (WCAG 2.4.7/2.4.11/1.4.11 fail).

**Fix:** Remove `outline-none` from these controls so the global red :focus-visible outline applies, or add an explicit high-contrast `focus-visible:outline-2 focus-visible:outline-red` / 2px ring in #A11217 instead of /10-/20 alpha and gold borders.

**Verifier:** app.css:30 imports Tailwind v4; `:focus-visible { outline:2px solid var(--color-red) }` sits in `@layer base` (app.css:69-73), while the 23 `outline-none` utilities on form controls (verified across reservation, CheckInModal, ImageEditor, guests, search, settings, users) sit in the utilities layer and win. Surviving cues are 1px/1.5px border switches to gold (#D4AF37, ~2.1:1 vs white) plus gold/15 or red/20 rings (near-invisible, ~1.1:1) — fails WCAG 1.4.11 3:1 non-text contrast. Confirmed medium.

### [medium] Checked-in state encoded by color only on the HallMap canvas and mobile seating panel
*Dimension: ux-accessibility — `frontend/src/lib/components/seating/BanquetTable.svelte:103` — verdict: CONFIRMED*

**Evidence:** Seat rendering distinguishes states only via fill/stroke: `if (guest.checkedIn) return { fill: ... '#ECFDF5', stroke: '#059669' }; if (guest.isVip) ... stroke: '#D4AF37'; return { fill: ... '#FDEAEA', stroke: '#A11217' }` (BanquetTable.svelte:103-108). The map legend only pairs colored dots with words (HallMap.svelte:991-996). The mobile seating panel renders `guest?.checkedIn ? "bg-emerald-50 border-emerald-400 text-emerald-700" : guest ? "bg-red-50 border-red text-red" : ...` with no icon/text (seating/+page.svelte:542-548), while only the desktop panel adds a text 'In' badge (seating/+page.svelte:395-399).

**Failure scenario:** A red-green color-blind receptionist on a phone opens a table on the seating map: a checked-in guest's seat circle and the mobile panel row differ from a merely seated guest only by green vs red border/fill, with no icon or word; they cannot tell who has arrived. On the canvas map the same state is color-only (legend names colors, seats carry only initials).

**Fix:** Add a non-color indicator: a check glyph/badge on checked-in seat nodes (Konva Text or ring style), show a '✓ In' label on mobile seat rows like the desktop 'In' badge, and use shape/dash/pattern differences in addition to color.

**Verifier:** BanquetTable.svelte:103-108 encodes checked-in vs seated only by fill/stroke colors (#ECFDF5/#059669 vs #FDEAEA/#A11217); seats render initials only, and the HallMap legend (HallMap.svelte:991-996) only labels colored dots. The mobile seating panel (seating/+page.svelte:542-548) uses emerald vs red classes with no icon/text, while the desktop panel adds a text 'In' badge (395-401). Red-green color-blind users cannot distinguish states → WCAG 1.4.1 failure. Confirmed medium.

### [medium] Sort state is invisible in the guests table headers and direction is not indicated on the check-in list
*Dimension: ux-accessibility — `frontend/src/routes/[wid]/guests/+page.svelte:899` — verdict: CONFIRMED*

**Evidence:** Every sortable `<th>` renders the same static button: `class="inline-flex items-center gap-1 text-[12px] font-semibold uppercase tracking-wider text-gray-500 cursor-pointer select-none hover:text-gray-700"` with `<ArrowUpDown class="w-3 h-3" />` (guests/+page.svelte:899-905); neither `sortCol` nor `sortDir` appears in the class or icon, and `<th>` has no `aria-sort`. `toggleSort` silently flips asc/desc (lines 158-172, 230-233). The check-in list colors the active column red but still shows no direction (search/+page.svelte:279-281, 52-55).

**Failure scenario:** Receptionist on the guests page taps 'Name' to flip the list to descending, or taps 'Table': the header looks identical in every state, so there is no way to tell which column is sorted or whether the order is ascending or descending; a screen-reader user gets no aria-sort information.

**Fix:** Put `aria-sort="ascending|descending"` on the sorted `<th>`, style/highlight the active column, and swap the icon (ArrowUp/ArrowDown) with the current direction; do the same on search/+page.svelte.

**Verifier:** guests/+page.svelte:897-907: every sortable `<th>` renders the identical static button with `<ArrowUpDown>` and no aria-sort; `sortCol`/`sortDir` (set by toggleSort, 230-234) never affect markup. search/+page.svelte:278-282 colors the active column red/bold but gives no direction indicator despite toggleSort flipping asc/desc (52-55). Confirmed medium.

### [medium] Seat-assignment search ignores pinyin/ranking and reports 'No unassigned guests' when a query simply misses
*Dimension: ux-accessibility — `frontend/src/routes/[wid]/seating/+page.svelte:162` — verdict: CONFIRMED*

**Evidence:** `let filteredUnassignedGuests = $derived(guestSearch.trim() ? unassignedGuests.filter(g => g.name.toLowerCase().includes(guestSearch.toLowerCase())) : unassignedGuests);` (seating/+page.svelte:162-168) — no `rankGuests`, no pinyin, no NFKC/space normalization, unlike guests, search and kiosk pages (`rankGuests` in guestSearch.ts supports pinyin prefix/substring; `Guest` carries `pinyin`, types/index.ts:6). The list's empty branch prints `<p ...>No unassigned guests</p>` regardless of whether the query or the data is empty (seating:456-472 desktop, 604-620 mobile).

**Failure scenario:** Staff clicks an empty seat on the seating map and types pinyin 'wang' or 'xiaoming' for 王伟/王小明; the panel shows zero rows and the message 'No unassigned guests' even though dozens of unassigned guests exist — staff must switch to a Chinese IME to assign the seat.

**Fix:** Rank with `rankGuests(unassignedGuests, guestSearch)` (pinyin-aware), and when the query is non-empty and unmatched show 'No unassigned guest matches “…”' instead of 'No unassigned guests'.

**Verifier:** seating/+page.svelte:162-168 filters unassigned guests with raw `g.name.toLowerCase().includes(...)` — no rankGuests/pinyin/NFKC, unlike guests/search/kiosk (guestSearch.ts:18 defines rankGuests with pinyin; Guest has pinyin, types/index.ts:6). Both empty branches (desktop 469-471, mobile 617-619) unconditionally print 'No unassigned guests' even when the data is non-empty and only the query missed. Confirmed medium.

### [medium] New Reservation accessibility: VIP checkbox has no accessible name, RSVP/dietary toggles expose no selected state, validation errors are not associated or announced
*Dimension: ux-accessibility — `frontend/src/routes/[wid]/reservation/+page.svelte:478` — verdict: CONFIRMED*

**Evidence:** VIP checkbox is `sr-only` inside a `<label>` that wraps only the input and the empty toggle `<div>`; the text `<span class="text-sm font-semibold text-gray-700">VIP Guest</span>` is OUTSIDE the label (reservation:476-482), leaving an empty accessible name. RSVP option buttons have no `aria-pressed`/radiogroup and encode selection only via color/border classes (reservation:435-449); dietary buttons likewise (458-469). Name/pax/seat errors are placed with no `aria-invalid`/`aria-describedby`/`role=alert` (name 327-339, pax 365-383, seat 421-423); `validate()` (217-245) sets `errors` with no focus move or live announcement.

**Failure scenario:** A screen-reader user on New Reservation hears an unnamed checkbox next to 'VIP Guest', hears three plain buttons ('Confirmed', 'Pending', 'Declined') with no indication which is selected, and on Save with a missing name or over-capacity seat gets no announcement or focus move — the errors are only visible red text, and the name input has no aria-invalid/describedby.

**Fix:** Include 'VIP Guest' text inside the label (or aria-label on the checkbox); wrap RSVP in a radiogroup (or use aria-pressed on the buttons); add aria-invalid/aria-describedby + id on error paragraphs, an error live region, and focus the first invalid field on failed submit; same for dietary chips.

**Verifier:** reservation/+page.svelte:476-482: the sr-only VIP checkbox's `<label>` contains only the input and an empty toggle div; the 'VIP Guest' span is outside → empty accessible name. RSVP buttons (435-449) and dietary buttons (458-469) carry no aria-pressed/radiogroup/checkbox role, selection encoded by color only. Only the email field has aria-invalid/aria-describedby (352-353); name (327-338), pax (365-383) and seatNumbers (421-423) errors are plain `<p>` with no id/role=alert, and validate() (217-245) sets errors with no focus move or live region. Confirmed medium.

### [medium] Mobile touch targets under 44px across staff toolbars, bulk actions, role editor and map zoom
*Dimension: ux-accessibility — `frontend/src/routes/[wid]/guests/+page.svelte:830` — verdict: CONFIRMED*

**Evidence:** Primary mobile controls are ~22-32px tall: guests Import/Export/Add buttons `px-2 sm:px-3 py-1.5 sm:py-2.5 ... text-xs sm:text-sm` (guests:829-839; ~28px at <640px); bulk selection buttons `px-3 py-1.5 ... text-xs` (guests:846-847); tables toolbar Layout/Add/Seating `py-1.5 sm:py-2.5 ... text-xs` (tables:425-434); users mobile role Save/Cancel icon buttons `p-1` (~22px) (users:358-365); sidebar nav rows padding .625rem + 14px text ≈ 41px (Sidebar.svelte:175-188); HallMap zoom buttons `w-8 h-8` = 32px (HallMap.svelte:977-985); EditToolbar buttons `px-2 py-1` ≈ 26px (EditToolbar.svelte:115-121); kiosk top-bar `.retry-btn { min-height: 2.25rem }` = 36px (kiosk:1537-1542).

**Failure scenario:** Stressed receptionist on a 360px phone taps Export instead of Add Guest or Move Table instead of Delete on the adjacent ~28px-high buttons; a mis-tap on the users mobile role editor hits Save/Cancel (~22px) or Delete; guests at the kiosk miss the 36px header Retry while offline.

**Fix:** Apply `min-h-11`/`min-w-11` (44px) to these controls on mobile (keep the compact `sm:` sizes for pointer/desktop), including toolbar, bulk bar, users role buttons, HallMap zoom, EditToolbar, sidebar rows, kiosk Retry.

**Verifier:** Verified sizes as claimed: guests toolbar/bulk buttons ~28px (guests:829-847, no min-h), tables toolbar ~28px (tables:425-434), users role Save/Cancel `p-1` + 14px icon ≈22px (users:358-365), Sidebar nav rows ~41px (padding .625rem + 14px text, Sidebar:160-188), HallMap zoom 32px (HallMap:980-985), EditToolbar ~24-26px (EditToolbar:115-121), kiosk top-bar Retry 36px (kiosk:1537-1542). No global 44px rule; many peers already use min-h-11. However most targets meet WCAG 2.2 AA 2.5.8 (24px); 44px is enhanced/mobile guidance and only the ~22px users buttons clearly fail AA → downgrade to low.

### [low] Public self-registration lets an attacker create unbounded admin_users rows and makes GET /api/users load them all
*Dimension: backend-security — `backend/internal/handlers/auth.go:338` — verdict: CONFIRMED*

**Evidence:** `POST /api/auth/register` is public and always inserts an `AdminUser` with `Role: "user"` (`h.adminRepo.Create(ctx, admin)`, handlers/auth.go:332-343); its only limit is `CheckCredentialIPRate` at 10/min per IP (handlers/auth.go:318-320; auth_service.go:382-384) with no email verification, global cap or cleanup. `AdminHandler.List` returns `h.adminRepo.List(ctx)` (handlers/admin.go:65-70), and `AdminRepo.List` does `r.db.WithContext(ctx).Find(&admins)` with no pagination (repository/admin_repo.go:57-61).

**Failure scenario:** An unauthenticated attacker registers 10 accounts/min/IP (14,400 rows/day/IP, millions after a few days). The `admin_users` table grows without bound; when an admin opens the users page, `GET /api/users` loads every row into memory and serializes them in one response, causing high latency/memory use.

**Fix:** Gate registration behind an admin/invite flow or add a global account cap and stale-unverified-account cleanup; paginate `GET /api/users`.

**Verifier:** Verified: POST /api/auth/register is public and always inserts an AdminUser with Role=user (/home/itsgoyoung/Projects/WeddingDB/backend/internal/handlers/auth.go:332-343), limited only by CheckAuthRate (25/s/IP) and CheckCredentialIPRate (10/min/IP; auth_service.go:379-384); there is no email verification, global cap, or cleanup of admin_users. GET /api/users is admin-only but AdminHandler.List returns AdminRepo.List's unpaginated Find(&admins) (/home/itsgoyoung/Projects/WeddingDB/backend/internal/handlers/admin.go:65-70; /home/itsgoyoung/Projects/WeddingDB/backend/internal/repository/admin_repo.go:57-61), so all rows load/serialize on the users page. Unbounded growth across IPs is real; low severity fits resource exhaustion requiring sustained distributed registration and an admin opening the page; no documented accepted design caps self-registration.

### [low] Public auth endpoints parse/validate request bodies before rate limiting
*Dimension: backend-security — `backend/internal/handlers/auth.go:299` — verdict: CONFIRMED*

**Evidence:** Login decodes the body first (`body, err := c.Body()`, handlers/auth.go:113) and only then calls `CheckAuthRate` (line 118); the same order holds in Refresh (lines 184-190), SelectWedding (155-159), Logout (208-213) and ChangePassword (233-238). Register runs all validation (including `services.ValidGuestEmail`, which calls `mail.ParseAddress`, and `validatePassword` over the whole body) at lines 299-313 before either `CheckAuthRate` (315) and `CheckCredentialIPRate` (318). The global body-limit middleware in RegisterRoutes (handlers/register.go:27-47) buffers up to 1 MiB for every non-multipart request before the handler, so the 25/s and 10/min limits only reject after a full read/decode/validation.

**Failure scenario:** An attacker sends 1 MiB JSON bodies to `/api/auth/register` (or login/refresh) from one IP at high rate. Every request is fully read and JSON-decoded (Register additionally runs `mail.ParseAddress` and a rune loop over the body) before the rate limiter returns 429, so a single IP can consume memory/CPU/bandwidth well beyond what the documented per-IP limits are meant to bound.

**Fix:** Run the auth rate limit in middleware (like `PublicRateMiddleware`) before the body-buffer middleware and before validation, and move Register's validation after the rate checks.

**Verifier:** Verified ordering: Login reads c.Body at auth.go:113 before CheckAuthRate at 118; SelectWedding 155->159; Refresh 184->190; Logout 208->213; ChangePassword 233->238. Register runs body decode plus ValidGuestEmail/validatePassword/ValidateAdminText at 299-313 before CheckAuthRate at 315 and CheckCredentialIPRate at 318. /home/itsgoyoung/Projects/WeddingDB/backend/internal/handlers/register.go:27-47 buffers up to 1 MiB for every non-multipart request before the handler, so over-limit or invalid requests still pay full read/parse/validation before 400/429, and malformed JSON returns before any rate counter increments. The buffering comment only justifies producing 413 before the handler, not bypassing the documented limits. Low severity fits the 1 MiB per-request cap plus other limits.

### [low] select-wedding maps Redis/DB errors to 500 instead of the documented 503
*Dimension: backend-security — `backend/internal/handlers/auth.go:178` — verdict: CONFIRMED*

**Evidence:** `SelectWedding` handles only sentinels (`ErrNoWeddingAccess`, `ErrAdminNotFound`, `ErrTokenRejected`) and returns `slog.Error("select wedding failed", ...); return SelectWeddingResponse{}, fuego.InternalServerError{Title: "Internal error"}` (handlers/auth.go:177-178) for every other error. CODING_STANDARDS 'Auth and token revocation' Rules say: "Token rejections ... return 401 with a fixed title. Any other Redis or DB error returns 503, never 401, so an outage does not log staff out." `mintTokenVersion`, `FindByID`, `HasWeddingAccess` and `UpdateWeddingScope` failures therefore surface as 500.

**Failure scenario:** Redis or PostgreSQL fails after AuthMiddleware has validated the access token (e.g., during `mintTokenVersion` or `UpdateWeddingScope`). The client receives HTTP 500 instead of 503, contradicting the documented retry/outage contract used by the frontend (`refreshIfNeeded` treats non-401 refresh errors as temporary outage and keeps the session).

**Fix:** Map non-sentinel errors the same way as `authError` (503 'service temporarily unavailable') in SelectWedding, keeping ErrTokenRejected/ErrAdminNotFound as 401 and ErrNoWeddingAccess as 403.

**Verifier:** Verified: SelectWedding handler maps only ErrNoWeddingAccess, ErrAdminNotFound and ErrTokenRejected, and returns 500 for all other errors (/home/itsgoyoung/Projects/WeddingDB/backend/internal/handlers/auth.go:167-179). AuthService.SelectWedding can return wrapped non-sentinel Redis/DB errors from mintTokenVersion, FindByID, HasWeddingAccess or UpdateWeddingScope (/home/itsgoyoung/Projects/WeddingDB/backend/internal/services/auth_service.go:152-197). CODING_STANDARDS.md:544-547 states token rejections are 401 and 'any other Redis or DB error returns 503', implemented via authError for Login/Refresh (handlers/auth.go:363-371), but SelectWedding omits it. Caveat: the cited refreshIfNeeded contract applies to /api/auth/refresh, and frontend select-wedding callers only show an error toast for any non-ok response and preserve the session, so the concrete impact is a status-contract mismatch rather than logout; low severity.

### [low] JWT verification accepts any HMAC algorithm, not just HS256 as claimed
*Dimension: backend-security — `backend/internal/services/auth_service.go:501` — verdict: CONFIRMED*

**Evidence:** `ValidateToken` (and `parseTokenClaims` at line 714) checks `// Reject anything that isn't HMAC-SHA256` followed by `if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok { return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"]) }` (auth_service.go:500-505, 713-718). `*jwt.SigningMethodHMAC` matches HS256, HS384 and HS512, and no `jwt.WithValidMethods([]string{"HS256"})` option is passed to `jwt.ParseWithClaims`.

**Failure scenario:** A token signed with HS384 or HS512 using the same `JWT_SECRET` (e.g., minted by another service or tool sharing the secret, or a future key-confusion scenario) is accepted by ValidateToken despite the stated HS256-only policy. This does not allow forgery without the secret, but the algorithm is not pinned as intended.

**Fix:** Pass `jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()})` or compare `t.Method == jwt.SigningMethodHS256` in both ValidateToken and parseTokenClaims.

**Verifier:** Verified: ValidateToken checks only `_, ok := t.Method.(*jwt.SigningMethodHMAC)` (/home/itsgoyoung/Projects/WeddingDB/backend/internal/services/auth_service.go:498-505) and parseTokenClaims repeats it (712-718); neither passes jwt.WithValidMethods. In golang-jwt v5 (hmac.go:18-39), SigningMethodHS256, HS384 and HS512 are all *SigningMethodHMAC, so HS384/HS512 tokens signed with JWT_SECRET validate, contradicting the inline comment 'Reject anything that isn't HMAC-SHA256' and docs/dev/README.md:45 (JWT HS256). No forgery without the secret and no RSA/none confusion; algorithm is not pinned. Low severity as stated.

### [low] DatabaseURL fallback defaults Postgres to sslmode=disable
*Dimension: backend-security — `backend/internal/bootstrap/bootstrap.go:44` — verdict: CONFIRMED*

**Evidence:** When `DATABASE_URL` is unset, `DatabaseURL` builds the DSN from `DB_*` variables with `sslmode := cmp.Or(os.Getenv("DB_SSLMODE"), "disable")` (bootstrap.go:44-47). The compose deployment's internal connections also use `sslmode=disable`, and no warning or requirement is issued if the fallback DSN points at a non-local database.

**Failure scenario:** An operator configures an external/cloud PostgreSQL through `DB_HOST`/`DB_USER`/`DB_PASSWORD` without setting `DB_SSLMODE`; the app silently connects with `sslmode=disable`, sending the DB password and all guest PII in plaintext over the network, where an on-path attacker can capture or tamper with it.

**Fix:** Default the fallback to `require` (or fail when the host is non-local and sslmode is disable), and document that external databases need TLS.

**Verifier:** bootstrap.go:36-48 builds the DSN from DB_* with sslmode defaulting to "disable"; compose also uses sslmode=disable for its internal postgres. No ADR (only 001-003) or CODING_STANDARDS section requires TLS or warns on a non-local fallback host. Failure needs an operator using the DB_* fallback against an external DB without setting the undocumented DB_SSLMODE; docs/dev/README points external DBs at DATABASE_URL instead. Real insecure-by-default, low.

### [low] Sync mutationId is never checked for storable text (NUL byte) so one malformed mutation permanently fails retryably and never leaves the offline queue
*Dimension: backend-reliability — `backend/internal/services/guest_service.go:892` — verdict: CONFIRMED*

**Evidence:** guest_service.go:892-894 only checks length (`if len(m.MutationID) > maxMutationIDLen ...`) before guest_service.go:897-902 runs `Where("wedding_id = ? AND mutation_id = ?", weddingID, m.MutationID).Count(&seen)`; markApplied (guest_service.go:1340-1346) likewise only checks length/empty before inserting MutationID into applied_mutations. limits.go:72-74 documents that Postgres rejects a NUL byte / invalid UTF-8 in text parameters with SQLSTATE 22021 (`// validText reports text the database can store: Postgres rejects a NUL byte or invalid UTF-8 with SQLSTATE 22021, which would turn a fixable client write into a 500 and make an offline mutation retry forever.`), but `m.MutationID` is never passed to `validText`. The error is then not in syncErrorKnown (guest_service.go:821-827), so failedSync returns `failed` with `Retryable` omitted (retryable=true).

**Failure scenario:** An offline queue entry with mutationId containing a JSON NUL escape (`"mutationId":"a\u0000b"`) hits the Count query, Postgres raises 22021, the rollout returns `{status:"failed", reason:"Internal error"}` without `retryable:false`; per Offline sync invariant 8 the client keeps retryable failures queued, so every future drain re-sends and re-fails that mutation forever (and logs a server error each time). On an online handler with `X-Mutation-Id` containing invalid UTF-8 bytes (legal in HTTP header values), markApplied's insert raises 22021 inside the write transaction, rolling back the committed-looking edit and returning 500. In addition, an online `X-Mutation-Id` longer than 64 is silently not recorded (guest_service.go:1341 returns nil), while sync rejects >64 as failed non-retryable, so a queued fallback replay cannot be recognised as already applied.

**Fix:** Reject `!validText(m.MutationID)` (and non-ASCII / control chars for the header) as `failed` with `Retryable: new(false)` before the seen-Count, and validate the header id in mutationOf/online write paths instead of silently skipping >64 in markApplied.

**Verifier:** No validText check exists on MutationID: applySyncMutation only checks len > 64 (guest_service.go:892-894) then runs the Count query with the raw string (897-902); markApplied checks empty/len > 64 only (1341-1345) before inserting into applied_mutations. Postgres rejects NUL/invalid UTF-8 in a text parameter with 22021; 22021 is not in syncErrorKnown (821-827), so failedSync returns failed with Retryable omitted (retryable=true), and queue.ts:338-343 keeps retryable failures queued indefinitely. On the online path Go net/http rejects NUL in header values but allows obs-text (invalid UTF-8 bytes), which markApplied would pass to Postgres and roll the edit transaction back as 500; >64 header ids are silently not recorded (markApplied returns nil) while sync rejects them non-retryably. All reachable only from a malformed/custom client; shipped client emits 22-char ids. Mechanism confirmed; lower to low.

### [low] Sync silently drops seatNum < 1 (wrapper around ErrSeatRange) and reports applied, while online rejects it with 400
*Dimension: backend-reliability — `backend/internal/services/guest_service.go:852` — verdict: CONFIRMED*

**Evidence:** guest_service.go:851-853 `func seatGone(err error) bool { return errors.Is(err, ErrTableNotFound) || errors.Is(err, ErrSeatRange) && !errors.Is(err, ErrTableFull) }` treats every ErrSeatRange as a stale-table/shrink conflict; both sync retry paths then unseat the guest and re-apply: create at guest_service.go:1030-1033 (`if seatGone(err) { g.TableID, g.SeatNum = nil, nil; err = s.createGuestTx(...) }`) and update at guest_service.go:1312-1315 (`if seatGone(err) && payload.carries("tableId") { unseated := *payload; unseated.TableID = nil; ... }`). But tableSeats.check (guest_service.go:414) returns ErrSeatRange for `*seatNum < 1` as well as for capacity overflow, and online handlers map ErrSeatRange to 400 (handlers/guest.go:207-213, 482; AssignSeat). CODING_STANDARDS.md:407-414 (invariant 7) says "Offline validates like online. A field the online API refuses fails the mutation without retry." and only carves out "a seat whose table is gone, or that no longer fits it".

**Failure scenario:** Offline payload `{op:"update", payload:{name:"A", pax:1, tableId:"<existing table>", seatNum:0}}` (or the same on create): Sync returns status "applied" and stores the guest unseated, quietly discarding the seat field. The identical online PUT/POST returns 400 and writes nothing. A client with a malformed seat number is told its write succeeded and never retries/fixes it.

**Fix:** Distinguish invalid seat input from stale table range: return a separate sentinel (or ErrGuestPatchInvalid) for `*seatNum < 1` in tableSeats.check so seatGone does not match it, and let sync return failed with Retryable:false like online.

**Verifier:** tableSeats.check returns ErrSeatRange for *seatNum < 1 (guest_service.go:414), not only for capacity overflow. seatGone (851-853) treats every ErrSeatRange except ErrTableFull as a stale/shrunk table, so sync create (1030-1033) and update (1312-1315) clear the table/seat and apply successfully, while online create/update/assign map ErrSeatRange to 400 (handlers/guest.go:184-188, 207-213, 482; seatAssignmentError). CODING_STANDARDS.md invariant 7 (407-414) only carves out a table that is gone or no longer fits. Shipped frontend enforces seat >= 1 (MoveGuestDrawer.svelte:86), so only a malformed/custom payload reaches it. Mechanism confirmed; lower to low.

### [low] SSE boot readiness assumes a successful Ping write confirms the subscription; a drop between PSubscribe and its reply skips CloseStreams on first resubscribe
*Dimension: backend-reliability — `backend/internal/services/sse.go:191` — verdict: CONFIRMED*

**Evidence:** subscribeRedis does `h.pubsub.PSubscribe(...)`; `pingErr := h.pubsub.Ping(h.ctx)`; `close(h.ready)`; only then `ChannelWithSubscriptions()` (sse.go:170-186). In go-redis v9.22 both PSubscribe and Ping only write the command (pubsub.go `_subscribe`/`Ping`/`writeCmd` return after the write) and never read the reply, so `pingErr == nil` only proves the bytes were written. `confirmed := pingErr != nil` (sse.go:191) then treats the first `*redis.Subscription` as "this hub's own PSubscribe" and skips `CloseStreams` (sse.go:200-206). Meanwhile NewSSEHub returns to the caller as soon as `ready` closes (sse.go:161-166), before any Subscription is consumed, so clients can already be subscribed.

**Failure scenario:** Redis is reachable for the PSUBSCRIBE/PING writes at process start, then the subscriber connection drops before Redis confirms the subscription (or the PSubscribe write fails and the Ping write succeeds on a reconnected conn). NewSSEHub returns, clients subscribe, go-redis reconnects and re-subscribes, and the first *redis.Subscription arrives late; because Ping returned nil, `confirmed` is false and CloseStreams is not called, so events published by other replicas during the gap are never delivered and affected streams stay stale until another resync event.

**Fix:** Base `confirmed` on whether the first subscription was actually observed before ready closes (e.g. confirm the first Subscription in subscribeRedis before closing ready, or treat any Subscription received after clients could have joined as needing CloseStreams / always CloseStreams on the first Subscription when Subscribed clients exist).

**Verifier:** Verified in go-redis v9.22.0: _subscribe just calls writeCmd (pubsub.go:146-156), subscribe writes and releases the connection (334-343), and PubSub.Ping only writes the PING (345-363) - neither reads a reply. sse.go:190 sets confirmed := pingErr != nil, so a nil Ping error marks the first *redis.Subscription as this hub's own and skips CloseStreams (200-206), while ready is closed at 181 before ChannelWithSubscriptions is even created and NewSSEHub returns at 161-166. The logic gap is clear; exploitation needs a connection drop between the PSUBSCRIBE write and its confirmation (or a PSubscribe write failure with a subsequent successful Ping), a narrow runtime race. Low.

### [low] SelectWedding maps Redis/DB outage errors to 500 instead of the documented 503
*Dimension: backend-reliability — `backend/internal/handlers/auth.go:178` — verdict: CONFIRMED*

**Evidence:** handlers/auth.go:169-178 handles ErrNoWeddingAccess, ErrAdminNotFound, ErrTokenRejected, then `slog.Error("select wedding failed", ...); return SelectWeddingResponse{}, fuego.InternalServerError{Title: "Internal error"}`. AuthService.SelectWedding returns raw Redis/DB errors from mintTokenVersion, FindByID, HasWeddingAccess, UpdateWeddingScope (auth_service.go:160-194). CODING_STANDARDS.md:544-547 says any non-token Redis or DB error returns 503 ("so an outage does not log staff out"), and handlers/auth.go:365-371 `authError` implements exactly that mapping for Login/Refresh.

**Failure scenario:** During a Redis outage an authenticated user calls POST /api/auth/select-wedding: mintTokenVersion's raiseTVScript fails and SelectWedding returns HTTP 500 "Internal error" instead of 503 "service temporarily unavailable" (unlike /api/auth/refresh and /api/auth/login). Clients/proxies distinguishing 503 from 500 treat the outage as an application error.

**Fix:** Return `authError(err)` (401 only for ErrTokenRejected, 503 otherwise) after the SelectWedding sentinel switch.

**Verifier:** handlers/auth.go:168-178 handles ErrNoWeddingAccess, ErrAdminNotFound and ErrTokenRejected, then maps every other error to fuego.InternalServerError 500. AuthService.SelectWedding returns wrapped raw Redis/DB errors from mintTokenVersion, FindByID, HasWeddingAccess and UpdateWeddingScope (auth_service.go:160-194). CODING_STANDARDS.md:544-547 requires any non-token Redis or DB error to answer 503, and authError (auth.go:363-371) implements that for Login/Refresh. Confirmed; low (wrong status title on outage, no data loss).

### [low] Bulk import and large table delete block the HTTP response on a synchronous 2s Redis resync publish
*Dimension: backend-reliability — `backend/internal/services/guest_service.go:700` — verdict: CONFIRMED*

**Evidence:** guest_service.go:699-700 (`s.sseHub.reconnectWedding(weddingID); s.sseHub.broadcastResync(context.Background(), weddingID)`) and table_service.go:139-140 call broadcastResync synchronously on the request goroutine after commit; broadcastResync sets a 2s timeout and calls h.Publish (guest_service.go:748-762). The sibling queue-full path does `go h.broadcastResync(...)` (guest_service.go:742, table_service.go? publishGuest) explicitly "so a slow Redis cannot block the write".

**Failure scenario:** Redis is slow/unreachable (TCP stalls) while an admin imports 60+ guests or deletes a table with 50+ seated guests: the DB commit succeeds, then Publish waits for its 2s context timeout before the 200/204 response is written, delaying the request by up to 2s and holding its connection/goroutine. Smaller batches and ordinary writes return immediately.

**Fix:** Run the post-commit resync publish off the request path (`go s.sseHub.broadcastResync(context.Background(), weddingID)`) like publishGuest's queue-full branch does.

**Verifier:** BulkCreate (guest_service.go:696-700) and TableService.Delete (table_service.go:136-140) call sseHub.broadcastResync(context.Background(), weddingID) synchronously on the request goroutine once >50 rows are affected. broadcastResync takes a 2s timeout and calls h.Publish (guest_service.go:748-762), a blocking Redis Publish (sse.go:396-418). The queue-full sibling paths use go h.broadcastResync explicitly so slow Redis cannot block the write (guest_service.go:742, sse.go:391). The DB commit is done, so a stalled Redis delays the 200/204 response by up to 2s. Confirmed; low.

### [low] Jaeger tracing profile cannot write /badger on a fresh named volume (runs as UID 10001)
*Dimension: ops-deployment — `docker-compose.yml:92` — verdict: CONFIRMED*

**Evidence:** docker-compose.yml:84-92 sets `BADGER_EPHEMERAL: false`, `BADGER_DIRECTORY_VALUE: /badger/data`, `BADGER_DIRECTORY_SPAN: /badger/state`, and mounts `jgdata:/badger`. The pinned `jaegertracing/all-in-one:1.57` image runs as `USER 10001` and its Dockerfile declares only `VOLUME ["/tmp"]`; it does not create or chown `/badger`. A fresh named volume mounted at a path absent from the image is root:root 0755.

**Failure scenario:** `docker compose --profile tracing up -d jaeger` on a fresh deployment: the nonroot Jaeger process cannot create `/badger/data` or `/badger/state` (permission denied), the Badger span store fails to initialize, and Jaeger exits, so the tracing profile and documented Badger persistence do not work.

**Fix:** Chown the volume to 10001:10001 in an init container sharing `jgdata` before jaeger starts (depends_on service_completed_successfully), or run jaeger as root.

**Verifier:** Upstream jaegertracing/all-in-one:v1.57 Dockerfile (verified) runs USER 10001 and declares only VOLUME /tmp; its base image is alpine plus certs, with no /badger directory. Badger factory's initializeDir ignores MkdirAll errors and then badger.Open fails, so a fresh root:root 0755 named volume mounted at /badger (/badger/data, /badger/state per docker-compose.yml:84-92) is unwritable and Jaeger exits. ADR-002 documents persistence intent, not an excuse. Opt-in tracing profile only, so low.

### [low] Database backup excludes the uploads volume and no uploads restore procedure exists
*Dimension: ops-deployment — `backup-db.sh:21` — verdict: CONFIRMED*

**Evidence:** backup-db.sh:21 only runs `docker exec "$CONTAINER" pg_dump -U "$DB_USER" "$DB_NAME" | gzip > "$TEMP_FILE"`. Uploads live in the separate named volume `weddingdb_uploads` (docker-compose.yml:26-27,105-106). docs/dev/README.md:140-145 only gives a manual one-liner to back up uploads ('Back them up separately'); restore-db.sh restores Postgres only and no uploads restore command is documented.

**Failure scenario:** Operator runs `./backup-db.sh` and assumes the backup is complete. After a disaster and database restore, rows reference `/uploads/<hash>-<uuid>.<ext>` files that are absent from the new volume (kiosk logos/backgrounds 404). Restoring DB and uploads from independent snapshots can also mismatch `.hash-index`, which docs/dev/README.md:163 warns makes prune-uploads unsafe.

**Fix:** Extend backup-db.sh (or add a wrapper) to archive `weddingdb_uploads` including `.hash-index` with the same timestamp, and document/make a matching restore command.

**Verifier:** backup-db.sh:21 dumps only Postgres; uploads live in the separate weddingdb_uploads volume (docker-compose.yml:26-27,105-106), and no uploads restore command/procedure exists (only a backup one-liner at README:144; :163 warns about mismatched index but gives no restore steps). However the separation is explicitly documented (README:140 'Back them up separately'), so an operator reading the docs is not silently misled; the real residual gap is the missing restore runbook and snapshot mismatch risk, affecting only kiosk logos/backgrounds. Low.

### [low] prune-uploads is not runnable in the documented Docker Compose deployment
*Dimension: ops-deployment — `docs/dev/README.md:155` — verdict: CONFIRMED*

**Evidence:** docs/dev/README.md:155-160 instructs `cd backend` then `go run ./cmd/prune-uploads -dir ./uploads [-delete]` with the app stopped. In the Compose deployment uploads are in named volume `weddingdb_uploads` mounted at `/app/uploads` (docker-compose.yml:27,105-106); host `./uploads` is not that volume. Dockerfile:16-17 builds only `server` and `migrate`, and runtime is distroless (no shell/Go), so the binary is not in the image either.

**Failure scenario:** Operator on the Compose deployment tries the documented command: `./uploads` does not exist or is a wrong local directory (missing `.hash-index` error or no-op), so the actual volume is never pruned. Orphaned uploads accumulate until free space falls below `minUploadFreeBytes` (1 GiB, upload.go:49), after which uploads return HTTP 507.

**Fix:** Build prune-uploads into the image and document a compose one-shot (e.g., `docker compose run --rm --entrypoint ./prune-uploads app -dir /app/uploads -delete` with app stopped), or document running it from a tooling container with the volume mounted.

**Verifier:** docs/dev/README.md:155-160 sits under Deployment (Docker Compose) and tells the operator to run `go run ./cmd/prune-uploads -dir ./uploads` from backend, but the compose deployment stores uploads in the named volume weddingdb_uploads mounted only at /app/uploads (docker-compose.yml:27,105-106); host ./uploads is unrelated or absent, and Dockerfile:16-17,22-33 builds only server and migrate into distroless (no Go, no prune binary). The documented procedure cannot prune the deployment volume; impact is slow orphan accumulation/disk pressure, and the command fails visibly. Low.

### [low] No Docker log size/rotation limits; per-request Info logs grow unbounded
*Dimension: ops-deployment — `docker-compose.yml:2` — verdict: CONFIRMED*

**Evidence:** docker-compose.yml defines no `logging:` block (max-size/max-file) for any service. The app uses Fuego's default middleware, which logs every outgoing response at Info (`fuego@v0.20.0/default_middlewares.go:118-126 slog.Info("outgoing response", ...)`); backend/internal/config/server.go:21-59 does not disable it. Docker's default json-file driver has no size cap.

**Failure scenario:** Over a long-lived deployment/multi-wedding season, every API request appends a JSON log line to the container's json-file under /var/lib/docker; with no max-size/max-file the file grows until the host disk fills, after which Postgres writes, uploads, and backups fail.

**Fix:** Add `logging: options: {max-size: "10m", max-file: "5"}` (json-file) to app/postgres/redis/jaeger, or document daemon-level log rotation.

**Verifier:** fuego v0.20.0 defaultLoggingConfig leaves request/response logging enabled; NewServer appends defaultLogger (server.go:142-143), every registered route inherits s.middlewares (net_http_mux.go:90), and logResponse calls slog.Info per response (default_middlewares.go:118-126). The app never calls WithLoggingMiddleware, and docker-compose.yml sets no logging limits, so Docker's default json-file has no cap. Raw mux routes (uploads/static/SSE/health/reports) bypass it and app request volume is modest, so disk exhaustion is slow; standard hardening, low.

### [low] Compose hardcodes DATABASE_URL/REDIS_URL and does not forward documented app env vars
*Dimension: ops-deployment — `docker-compose.yml:9` — verdict: CONFIRMED*

**Evidence:** docker-compose.yml:9-10 sets literal `DATABASE_URL: "postgresql://weddingdb:${POSTGRES_PASSWORD...}@postgres:5432/weddingdb?sslmode=disable"` and `REDIS_URL: "redis://:${REDIS_PASSWORD...}@redis:6379"`; `PUBLIC_URL`, `CORS_ORIGIN`, and OTEL vars are not in `environment` (only commented examples). docs/dev/README.md:103-104 says DATABASE_URL/REDIS_URL can be overridden to use an external DB/Redis, and the configuration table lists PUBLIC_URL/CORS_ORIGIN/OTEL vars as app env.

**Failure scenario:** Operator exports `DATABASE_URL=postgresql://user:pass@external:5432/db` and `CORS_ORIGIN=https://app.example.com` per the docs and runs `docker compose up -d`: the app still connects to the compose postgres service (possibly an empty database) and CORS_ORIGIN stays empty (any Origin reflected without credentials); both documented overrides are silently ignored.

**Fix:** Reference `${DATABASE_URL:-postgresql://...}` and `${REDIS_URL:-...}` and forward optional vars (`${PUBLIC_URL:-}`, `${CORS_ORIGIN:-}`, etc.), or document that overrides require a compose override file/edit.

**Verifier:** docker-compose.yml:7-25 uses literal `environment:` values, so shell-exported DATABASE_URL/REDIS_URL/PUBLIC_URL/CORS_ORIGIN/OTEL_* are not passed into the container (Compose only interpolates `${...}`). docs/dev/README.md:103-104 tells operators to override DATABASE_URL/REDIS_URL, and :100-110/:210-216 lists PUBLIC_URL/CORS_ORIGIN/OTEL as app env. Exporting them then `docker compose up -d` is silently ignored; CORS_ORIGIN stays empty and middleware/cors.go:14-17 reflects Origin without credentials (documented default, so no token theft since auth is Bearer-in-localStorage). Real config/doc mismatch, minor impact; tracing vars being commented is documented donate-by-uncommenting.

### [low] Compose interpolates raw secrets into connection URLs; documented URL-encoding is impossible
*Dimension: ops-deployment — `docker-compose.yml:9` — verdict: CONFIRMED*

**Evidence:** docker-compose.yml:9-10 embeds `${POSTGRES_PASSWORD}` and `${REDIS_PASSWORD}` verbatim in DATABASE_URL/REDIS_URL while the same variables are the literal Postgres/Dragonfly passwords (lines 57, 72). docs/dev/README.md:363 says 'Generate URL-safe passwords with openssl rand -hex 32; other passwords must be URL-encoded in connection URLs', but Compose exposes only the one unencoded variable for both uses.

**Failure scenario:** Operator picks a strong password containing URL-significant characters, e.g. POSTGRES_PASSWORD='abc/def#123'. Postgres receives that literal, while the generated URL `postgresql://weddingdb:abc/def#123@postgres:5432/...` ends the authority at `/` and parses the wrong host/path (same class of failure for `#` in REDIS_URL); the app exits with 'Failed to connect to database' or Redis auth errors. URL-encoding the variable instead makes the DB/Redis password differ from the URL-decoded value.

**Fix:** Pass separate URL-safe components (DB_HOST/DB_USER/DB_PASSWORD/DB_NAME as bootstrap.DatabaseURL supports, and separate Redis host/password vars) or document/enforce hex-only passwords.

**Verifier:** docker-compose.yml:9-10 embeds `${POSTGRES_PASSWORD}`/`${REDIS_PASSWORD}` verbatim in connection URLs while lines 57/72 pass the same value literally to Postgres/Dragonfly. A password containing `/`, `#`, `?` breaks URL parsing in pgx/redis.ParseURL (fails closed at bootstrap.go:59-61 or :79-85). docs/dev/README.md:363 acknowledges this by instructing URL-safe `openssl rand -hex 32`, but its secondary instruction ('other passwords must be URL-encoded in connection URLs') is unimplementable with Compose's single variable: encoding it makes the literal DB/Redis password differ from the decoded URL value. Operator-avoidable via documented primary instruction; fails at startup, no data loss.

### [low] restore-db.sh allows DB_NAME lengths that overflow PostgreSQL's 63-byte identifier limit
*Dimension: ops-deployment — `restore-db.sh:12` — verdict: CONFIRMED*

**Evidence:** restore-db.sh:12 permits names up to 63 chars (`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`); lines 22-23 append `_restore` (8 chars) and `_prev` (5 chars); line 28 `createdb ... -- "$SCRATCH"` creates a 63-byte-truncated identifier while line 31 connects with the full >63-char `psql ... -d "$SCRATCH"` name.

**Failure scenario:** With a valid DB_NAME of 56-63 characters, PostgreSQL truncates the created scratch database name to 63 bytes, but the later psql connection uses the untruncated startup name and fails with `FATAL: database "..." does not exist`, aborting the restore.

**Fix:** Limit DB_NAME to 55 bytes or derive scratch/prev names via truncation/hash and connect using the exact created name.

**Verifier:** restore-db.sh:12 accepts 1-63 char names (`{0,62}`), then lines 22-23 append `_restore` (8) and `_prev` (5). PostgreSQL truncates identifiers >63 bytes in CREATE DATABASE (line 28 creates a 63-byte name) but does not truncate the startup-packet database name in `psql -d` (line 31), so with DB_NAME >=56 chars the load fails with FATAL: database "..." does not exist and the trap cleans up. Also `_prev` overflows for DB_NAME >=59 chars. Edge case (long db names), fails safely.

### [low] Compose default 10s stop grace is shorter than the app's 20s shutdown budget
*Dimension: ops-deployment — `docker-compose.yml:40` — verdict: CONFIRMED*

**Evidence:** docker-compose.yml has no `stop_grace_period` for app. backend/cmd/server/main.go:42 gives `Server.Shutdown` a 10s context, :47 gives `SSEHub.Shutdown` 5s, and :63 gives tracing shutdown 5s (up to 20s total); Docker's default stop timeout is 10s.

**Failure scenario:** `docker compose up -d --force-recreate app` while an import/report/upload is in flight (uploads are allowed up to the 5m ReadTimeout): SIGTERM starts shutdown, Server.Shutdown uses up to 10s, and Docker sends SIGKILL at t+10s before SSEHub.Shutdown and tracing flush run, dropping queued SSE events and pending spans.

**Fix:** Set `stop_grace_period: 30s` on app (covering 10+5+5s) or align the internal shutdown timeouts below the compose grace period.

**Verifier:** docker-compose.yml declares no stop_grace_period, so Docker defaults to SIGKILL 10s after SIGTERM. main.go:42-49 gives Server.Shutdown 10s then SSEHub.Shutdown 5s, and :62-68 up to 5s for tracing shutdown (20s worst case; in-flight uploads can hold Shutdown the full 10s since WriteTimeout=0 and ReadTimeout=5m, server.go:64-66). SIGKILL can preempt hub shutdown/tracing flush on recreate. Low severity, brief window.

### [low] Redis has no healthcheck; app depends on service_started while boot fatals on Ping
*Dimension: ops-deployment — `docker-compose.yml:34` — verdict: CONFIRMED*

**Evidence:** docker-compose.yml:33-34 wires `redis: condition: service_started`, and redis (lines 69-76) has no healthcheck, unlike postgres (`service_healthy`, lines 63-67). backend/internal/bootstrap/bootstrap.go:84-85 runs `if err := rdb.Ping(context.Background()).Err(); err != nil { log.Fatal("Failed to connect to Redis:", err) }`.

**Failure scenario:** Cold start or host restart where app comes up before Dragonfly is listening (on first start migrate usually masks it, but not on reboot): rdb.Ping fails, the process exits via log.Fatal, and Docker restarts it in a crash loop until Redis is ready.

**Fix:** Add a Redis/Dragonfly healthcheck, depend on `service_healthy`, and/or retry the initial Ping with backoff instead of log.Fatal.

**Verifier:** docker-compose.yml:69-76 defines no healthcheck for Dragonfly, and app depends_on redis uses `condition: service_started` (line 33-34) unlike postgres's `service_healthy`. bootstrap.go:84-85 log.Fatal's on Ping failure. On cold start/reboot the app can race Dragonfly listening and exit; `restart: unless-stopped` (line 40) self-heals via crash-restart loop once Redis is up. Transient only; low.

### [low] No backup retention or pruning; backups accumulate indefinitely
*Dimension: ops-deployment — `backup-db.sh:10` — verdict: CONFIRMED*

**Evidence:** backup-db.sh:10-12 creates `${BACKUP_DIR}/weddingdb_${TIMESTAMP}.sql.gz` and line 24 moves each dump there; the script has no age/count cleanup and nothing else in the repo prunes ./backups.

**Failure scenario:** A cron/operator repeatedly running ./backup-db.sh fills ./backups with full SQL dumps (which contain admin password hashes and all guest PII); the host disk fills, causing Postgres writes and subsequent backups to fail.

**Fix:** Add retention (keep N days/count) or document an off-host/rotating destination policy.

**Verifier:** backup-db.sh:11-24 writes a new timestamped dump per run with no pruning/retention, and nothing else (docs/dev/README.md:127-151 only says store backups off-host) deletes old files. Repeated runs accumulate full dumps containing PII/password hashes in ./backups until disk fills. Auto-deleting backups is arguably operator policy rather than script job; low severity/operational.

### [low] No CPU or memory limits on any compose service
*Dimension: ops-deployment — `docker-compose.yml:2` — verdict: CONFIRMED*

**Evidence:** docker-compose.yml defines no `mem_limit`, `cpus`, or `deploy.resources` for app, postgres, redis, or jaeger; Dragonfly (line 70) can size itself against host memory by default.

**Failure scenario:** During a burst (large report export, bulk import, Dragonfly cache growth) one service consumes all host memory; the kernel OOM-killer can kill Postgres or the app and take the stack down.

**Fix:** Set memory/CPU limits on each service (especially Dragonfly) and configure Dragonfly maxmemory.

**Verifier:** docker-compose.yml defines no mem_limit, cpus, or deploy.resources for any service; Dragonfly v2.1.0 defaults its memory limit from host memory and Postgres has no shared_buffers constraint, so a burst can pressure host memory and risk OOM killing Postgres/app. Standard hardening gap for a self-hosted small stack; low severity, impact depends on host size and load.

### [low] Base and service images are pinned only by mutable tags, not digests
*Dimension: ops-deployment — `Dockerfile:2` — verdict: CONFIRMED*

**Evidence:** Dockerfile uses `FROM node:24-alpine` (line 2), `FROM golang:1.27-alpine` (line 10), and `FROM gcr.io/distroless/static-debian13` (line 22); docker-compose.yml uses `postgres:16-alpine` (line 54), `dragonflydb/dragonfly:v2.1.0` (line 70), `jaegertracing/all-in-one:1.57` (line 80), and `ghcr.io/darknesskiller/weddingdb:latest` (lines 3,44); ci.yml uses `postgres:16-alpine` and `redis:7-alpine` (lines 21,34). Actions are SHA-pinned (verified).

**Failure scenario:** An upstream retag/rebuild of any mutable tag (or registry compromise) is pulled silently on the next release build or `docker compose pull`, without a repo change or review, breaking reproducibility and artifact trust.

**Fix:** Pin base/service images by digest (`image@sha256:...`) and update via automation, keeping Actions SHA-pinned.

**Verifier:** Verified all cited mutable tags: Dockerfile lines 2 (node:24-alpine), 10 (golang:1.27-alpine), 22 (gcr.io/distroless/static-debian13); docker-compose.yml lines 3/44 (ghcr...:latest), 54 (postgres:16-alpine), 70 (dragonfly:v2.1.0), 80 (jaeger:1.57); ci.yml lines 21/34. All third-party actions in ci.yml/release.yml are SHA-pinned (only the intentional local reusable-workflow ref ci.yml@master is a ref). Mutable tags mean silent upstream changes on pull/rebuild; low severity.

### [low] CI neither builds the Docker image nor tests backup/restore scripts
*Dimension: ops-deployment — `.github/workflows/ci.yml:14` — verdict: CONFIRMED*

**Evidence:** ci.yml jobs are backend tests (lines 14-54), lint, frontend, and govulncheck; there is no `docker build`, no shellcheck, and no test invoking backup-db.sh/restore-db.sh. Images are built only in release.yml on v* tags (line 53).

**Failure scenario:** A Dockerfile regression (wrong COPY/chown, broken image frontend build) or a restore-db.sh bug passes PR CI; Dockerfile failures surface only when a tag release fails to publish, and restore bugs surface only during a real restore.

**Fix:** Add a PR job that builds the Dockerfile without pushing, runs shellcheck, and runs a restore integration test against a disposable Postgres using a fixture pg_dump.

**Verifier:** ci.yml contains only backend, lint, frontend (npm audit/check/test/build), and govulncheck jobs; no docker build, no shellcheck, no backup-db.sh/restore-db.sh invocation. Docker image build appears only in release.yml (line 53, on v* tags, gated by ci). backup-db.sh and restore-db.sh are unreferenced by any CI. Dockerfile/frontend-copy regressions surface only at tag release; script bugs only at real backup/restore. Low severity.

### [low] CI exercises Redis 7 while production runs DragonflyDB v2.1.0
*Dimension: ops-deployment — `.github/workflows/ci.yml:34` — verdict: CONFIRMED*

**Evidence:** ci.yml:34 uses test service `redis:7-alpine`, while docker-compose.yml:70 runs `docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0`. App code relies on Lua scripts (sse.go:80,92; auth_service.go:466,625), `ExpireNX` (auth_service.go:429), and pubsub `ChannelWithSubscriptions` (sse.go:186).

**Failure scenario:** A Redis command/script behavior difference between Redis 7 and Dragonfly (or a Dragonfly-specific incompatibility introduced by a change) passes all CI tests because CI never runs the production engine, then fails only on the deployed stack.

**Fix:** Run at least one integration job against the same Dragonfly image/version used in docker-compose, or add a Dragonfly compatibility smoke test.

**Verifier:** ci.yml:34 runs redis:7-alpine while docker-compose.yml:70 runs docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0. Cited command usage verified: sse.go:80,92 Lua scripts, sse.go:186 ChannelWithSubscriptions, auth_service.go:429 ExpireNX, 466/625 Lua scripts. No docs/ADR accepts the engine mismatch. CI never runs the production engine; whether any concrete incompatibility exists is not demonstrated, so severity stays low.

### [low] Tracing/ServerTiming/ProxyAware via fuego.Use cover only Fuego routes, not preflights or raw Mux routes
*Dimension: ops-deployment — `backend/internal/bootstrap/bootstrap.go:112` — verdict: CONFIRMED*

**Evidence:** bootstrap.go:110-113 registers ProxyAware, ServerTiming, and tracing with `fuego.Use(...)`. In fuego@v0.20.0 `Use` appends to `s.middlewares`, which is copied only into registered routes (`net_http_mux.go:90`); global middlewares wrap the whole mux (`serve.go:81-85`). CORS is the only global middleware (`config/server.go:31`) and answers OPTIONS itself (`cors.go:29-31`). Raw Mux routes are registered at bootstrap.go:117 (/uploads), :140 (SSE /events), :144 (/health), :163 (SPA), and handlers/register.go:142 (/api/weddings/{wid}/reports/angpao). ADR 002:15 says the middleware is registered before CORS/proxy middleware 'so preflights trace too'.

**Failure scenario:** With OTEL_ENABLED=true, a browser CORS preflight OPTIONS gets 204 from CORSMiddleware without a span; report downloads and SSE get no HTTP span/Server-Timing, and report DB queries appear as unparented root gorm.query spans instead of one request trace, contradicting ADR 002's end-to-end/preflight claims.

**Fix:** Wrap the whole server handler with tracing/ServerTiming/ProxyAware (tracing outermost) or wrap server.Mux; make the tracing recorder preserve http.Flusher/Unwrap for SSE or exclude SSE explicitly; update ADR if intentional.

**Verifier:** Verified in fuego@v0.20.0: fuego.Use appends to s.middlewares, applied only to routes registered through Register (net_http_mux.go:90); only globalMiddlewares wrap s.Handler (serve.go:81-85). config/server.go registers CORSMiddleware as the sole global middleware, and cors.go:29-31 answers OPTIONS itself with 204. Tracing/ServerTiming/ProxyAware are fuego.Use only (bootstrap.go:110-113), so preflights get no span; raw Mux routes at bootstrap.go:117 (/uploads), 140 (SSE), 144 (/health), 163 (SPA), and handlers/register.go:142 (angpao report) bypass all three; report GORM spans start from a spanless request context and become roots. Contradicts ADR 002:15. Low severity (opt-in observability only).

### [low] OTEL_EXPORTER_OTLP_ENDPOINT without /v1/traces silently loses spans
*Dimension: ops-deployment — `backend/internal/tracing/tracing.go:49` — verdict: CONFIRMED*

**Evidence:** tracing.go:47-50 comment says 'standard OTEL_EXPORTER_OTLP_ENDPOINT env var (path optional)' and passes it to `otlptracehttp.WithEndpointURL(...)`. The SDK (`otlptracehttp@v1.47.0/options.go` WithEndpointURL doc) uses the URL path as-is and does not append `/v1/traces`; a path-less URL becomes `/`. The standard OTLP base URL convention is host:port without `/v1/traces`, and `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is ignored because the explicit option overrides SDK env parsing.

**Failure scenario:** Operator sets `OTEL_EXPORTER_OTLP_ENDPOINT=http://jaeger:4318` and `OTEL_ENABLED=true`. The exporter POSTs batches to `http://jaeger:4318/`; Jaeger's OTLP HTTP receiver only serves `/v1/traces` and returns 404; retries are disabled, so spans are silently dropped with only exporter warnings.

**Fix:** Append `/v1/traces` when the parsed URL path is empty (or use WithEndpoint + WithURLPath); honor standard OTEL_EXPORTER_OTLP_TRACES_ENDPOINT; correct the 'path optional' comment/docs.

**Verifier:** tracing.go:47-50 passes OTEL_EXPORTER_OTLP_ENDPOINT (comment says 'path optional') to otlptracehttp.WithEndpointURL. Verified in the pinned SDK v1.47.0 (options.go WithEndpointURL doc): path is used as-is and a path-less URL is normalized to '/', '/v1/traces' is NOT appended; explicit option overrides OTEL_EXPORTER_OTLP_TRACES_ENDPOINT. Retries are disabled (tracing.go), so a standard base URL like http://jaeger:4318 POSTs to '/' → Jaeger 404 → spans dropped. Docs/compose examples include /v1/traces, so trigger requires the standard base-URL form; code comment actively misleads toward it. Low severity.

### [low] docs/dev local-build steps invoke `docker compose build app` but compose has no build config
*Dimension: ops-deployment — `docs/dev/README.md:116` — verdict: CONFIRMED*

**Evidence:** docs/dev/README.md:111-120 tells users to run `docker compose build app` then `docker compose up -d`, but docker-compose.yml's app and migrate services define only `image: ghcr.io/...` (lines 2-3, 43-44) with no `build:` section.

**Failure scenario:** Operator follows the documented local-build path: `docker compose build app` cannot build a service with no build context, and `docker compose up -d` then pulls the GHCR latest image instead of running local source; the alternative works only after manually editing compose.

**Fix:** Provide a documented docker-compose.override.yml with `build: .` (or change the instructions to edit compose first) and use `docker compose up --build`.

**Verifier:** docs/dev/README.md:111-120 instructs `docker compose build app` then `docker compose up -d`, but docker-compose.yml services app and migrate define only `image: ghcr.io/darknesskiller/weddingdb:latest` (lines 3, 44) with no build section. The docs themselves say at line 54 there is no local build step and at line 119 require manually editing compose to add build:. Documented workflow cannot build local source and up would pull GHCR latest. Low severity.

### [low] Deployment docs misstate required variables and the Postgres password
*Dimension: ops-deployment — `docs/dev/README.md:71` — verdict: CONFIRMED*

**Evidence:** docs/dev/README.md:71 says 'All four variables are required; Compose refuses to start without them.' Compose only uses `:?` for POSTGRES_PASSWORD, REDIS_PASSWORD, and JWT_SECRET; `ADMIN_BOOTSTRAP_PASSWORD` is optional (`docker-compose.yml:12 "${ADMIN_BOOTSTRAP_PASSWORD:-}"`), matching README.md:54 ('required on first boot'). docs/dev/README.md:68 (and README.md:59) say Postgres has 'user/pass/db all weddingdb', but the password is the random `${POSTGRES_PASSWORD}` (docker-compose.yml:57,9).

**Failure scenario:** Operator relying on docs/dev:71 omits ADMIN_BOOTSTRAP_PASSWORD expecting Compose to refuse; Compose starts and the first-boot bootstrap hits `log.Fatal("ADMIN_BOOTSTRAP_PASSWORD is required ...")` (bootstrap.go:171-173) and crash-loops. Another following docs:68 tries Postgres password `weddingdb` and gets authentication failure.

**Fix:** Correct docs/dev:71 to say three vars are required by Compose and ADMIN is required on first boot; describe the Postgres password as the POSTGRES_PASSWORD value.

**Verifier:** docs/dev/README.md:71 claims all four variables are required and Compose refuses to start without them; docker-compose.yml only uses :? for POSTGRES_PASSWORD, REDIS_PASSWORD, JWT_SECRET (lines 9-11,57,72), while ADMIN_BOOTSTRAP_PASSWORD defaults to empty (line 12). Omitting it lets compose start and hits log.Fatal at bootstrap.go:171-173 when admin table is empty, crash-looping under restart: unless-stopped (matches README.md:54 and docs/dev:93). docs/dev:68 and README.md:59 claim Postgres user/pass/db all 'weddingdb', but password is ${POSTGRES_PASSWORD} (compose:57), so documented login fails. Low severity (docs).

### [low] Only Postgres password rotation is documented; Redis and JWT rotation steps are missing
*Dimension: ops-deployment — `docs/dev/README.md:367` — verdict: CONFIRMED*

**Evidence:** docs/dev/README.md:359-367 documents rotating POSTGRES_PASSWORD via ALTER ROLE and recreating the app, but says nothing about rotating REDIS_PASSWORD (used both in Dragonfly `--requirepass` and the app's redis:// URL, docker-compose.yml:10,72) or JWT_SECRET (which invalidates existing access tokens).

**Failure scenario:** Operator changes REDIS_PASSWORD and recreates only one side (e.g., `docker compose up -d --no-deps app` or recreates redis first): app and Dragonfly disagree on the password, so Redis auth fails closed (503 for auth/rate-limit) and SSE breaks until both containers are recreated; JWT rotation's access-token invalidation/refresh effects are undocumented.

**Fix:** Document rotation order for Redis (update .env, recreate redis and app together or accept brief outage), JWT (expected access-token invalidation/refresh), and keep the Postgres recipe.

**Verifier:** Grep of docs/compose confirms only Postgres rotation is documented (docs/dev/README.md:359-367); REDIS_PASSWORD is used by both app URL and Dragonfly --requirepass (docker-compose.yml:10,72), and JWT_SECRET has no rotation guidance. Changing REDIS_PASSWORD.md and recreating only app leaves Dragonfly on the old password, so Redis auth fails closed (503/SSE break); JWT_SECRET change invalidates signed access tokens (opaque DB refresh tokens still refresh). Real documentation gap, low severity.

### [low] Public kiosk page writes attacker-controlled wid into staff localStorage `weddingdb_wedding_id`
*Dimension: frontend-security — `frontend/src/routes/kiosk/[wid]/+page.svelte:298` — verdict: CONFIRMED*

**Evidence:** Kiosk page (`onMount`, unauthenticated route) does:
```js
const wid = page.params.wid ?? '';
if (wid) setWeddingId(wid);
```
(lines 297-298). `setWeddingId` (`frontend/src/lib/stores/weddingId.ts:12-20`) validates nothing: `localStorage.setItem('weddingdb_wedding_id', id)`. The root route trusts that stored value: `frontend/src/routes/+page.svelte:10-14` `const wid = get(weddingId); ... goto(`/${wid}/dashboard`, ...)`. Kiosk also writes `setShowSeatNumbers(wid, data.showSeatNumbers)` (line 202), creating arbitrary `weddingdb_show_seat_numbers_<wid>` keys. Decode behavior of the kiosk route was verified: `/kiosk/%252F%252Fevil.com` gives `wid = "%2F%2Fevil.com"`; `/kiosk/%2F%2Fevil.com` gives `wid = "//evil.com"`.

**Failure scenario:** Attacker sends logged-in staff `https://app.example/kiosk/%252F%252Fevil.com`; staff opens the link in a second tab (localStorage is shared across tabs). Kiosk stores `weddingdb_wedding_id = %2F%2Fevil.com`. Staff later opens/reloads `https://app.example/` in a tab holding sessionStorage tokens: root `goto('/%2F%2Fevil.com/dashboard')` is an internal URL that matches `[wid]/dashboard` with decoded `wid = //evil.com`, rendering the crafted-wid page whose Sidebar links are external (open redirect). If the stored value is plain `//evil.com`, `goto('///evil.com/dashboard')` resolves off-origin and SvelteKit's `goto` rejects (`resolve_intent` returns undefined, then `intent.url` throws), leaving the root page stuck on the spinner with an unhandled rejection. This crosses the unauthenticated/public kiosk boundary into the staff session's persisted state.

**Fix:** Validate `wid` in the `kiosk/[wid]` route against the server id format before using it; do not call `setWeddingId` from the public kiosk page (the store's in-memory value is enough for the kiosk), or validate the stored id in `setWeddingId`/root page before `goto`.

**Verifier:** Kiosk onMount (kiosk/[wid]/+page.svelte:297-298) unconditionally calls setWeddingId(decoded wid) on an unauthenticated route; weddingId.ts:12-20 persists it to shared localStorage without validation. Root +page.svelte:10-14 reads it and goto(`/${wid}/dashboard`). A double-encoded kiosk link stores '%2F%2Fevil.com', which the root goto routes internally to [wid]/dashboard where decode yields '//evil.com' and Sidebar links go off-origin; plain '//evil.com' makes goto resolve external and reject, leaving the spinner. Cross-boundary persisted-state write confirmed, low.

### [low] Reservation zod schema accepts whitespace-only name that API rejects
*Dimension: frontend-security — `frontend/src/lib/utils/reservation.ts:6` — verdict: CONFIRMED*

**Evidence:** `reservationSchema` line 6: `name: z.string().min(1, 'Name is required').max(LIMITS.name),` (no `.trim()`), while the drawer schema (`guestFormSchema`, line 26) mirrors the server with `z.string().trim().min(1, ...)`. `frontend/src/routes/[wid]/reservation/+page.svelte:217-245` validates only via `schema.safeParse(form)` and `handleSubmit` line 260 sends `name: form.name`. The API rejects blank names: `backend/internal/handlers/guest.go:105-107` `if strings.TrimSpace(body.Name) == "" { return nil, fuego.BadRequestError{Title: "Name is required"} }`. Contradicts CODING_STANDARDS.md:238-240 ("A field the API rejects is not a field the form may accept").

**Failure scenario:** On New Reservation, user enters only spaces (or pastes spaces) in Full Name. `validate()` passes (`min(1)` accepts `"   "`), submit calls `createGuest(wid, { name: "   ", ... })`, server responds 400 "Name is required", and the page shows a toast failure from an input the form marked valid. (CSV import trims cells, and the drawer schema trims, so only this form has the gap.)

**Fix:** Use `z.string().trim().min(1, 'Name is required').max(LIMITS.name)` in `reservationSchema.name` (or trim and check in `validate`/submit like `guestFormSchema`).

**Verifier:** reservationSchema (reservation.ts:6) uses z.string().min(1) without trim, unlike guestFormSchema (.trim()) and backend guest.go:105 (strings.TrimSpace(body.Name)=='' -> 400 'Name is required'). reservation/+page.svelte validate() only calls schema.safeParse and handleSubmit sends form.name untrimmed (line 260); no trim anywhere on the page. Whitespace-only name passes client validation and fails server 400, violating CODING_STANDARDS.md:238-240.

### [low] Login picker implements a second refresh path, contradicting the documented one-refresh-path rule
*Dimension: frontend-security — `frontend/src/routes/login/+page.svelte:43` — verdict: CONFIRMED*

**Evidence:** `postAsLogin` (lines 35-63) does its own raw refresh:
```js
const res = await send();
if (res.status !== 401) return res;
const r = await fetch('/api/auth/refresh', {
  method: 'POST',
  headers: {{ 'Content-Type': 'application/json', ...(loginAccessToken ? {{ Authorization: `Bearer ${loginAccessToken}` }} : {{}}) }},
  body: JSON.stringify({{ refreshToken: loginRefreshToken }})
});
if (r.ok) {{ const data = await r.json(); loginAccessToken = data.accessToken; loginRefreshToken = data.refreshToken; return send(); }}
```
CODING_STANDARDS.md:548-550 says: "The frontend has one refresh path: `refreshIfNeeded` in `frontend/src/lib/api/client.ts`." Unlike `refreshIfNeeded`/`apiFetch` (`frontend/src/lib/api/client.ts:106-139`), this path has no shared in-flight promise, no stale-401 check (`now !== accessToken`), and ignores `forcePasswordChange` in the refresh response.

**Failure scenario:** Future or concurrent behavior added to the documented refresh path (grace/stale-401 handling, force-password redirect, rotation serialization) is absent from the picker. Concrete: if two picker requests overlapped (or a retry races), both could hit `/api/auth/refresh` with the same refresh token and blacklist each other's access token because there is no shared promise; a refresh response carrying `forcePasswordChange:true` would not redirect to `/change-password` (currently hard to reach because password reset revokes refresh tokens, hence low confidence this is exploitable today).

**Fix:** Route the picker's refresh through a shared helper in `frontend/src/lib/api/client.ts` (parameterized on in-memory tokens), handling stale-401 and forcePasswordChange like `refreshIfNeeded`, or explicitly document/test the pre-auth exception in CODING_STANDARDS.md.

**Verifier:** postAsLogin (login/+page.svelte:35-63) implements a raw /api/auth/refresh call, updates its own tokens, lacks the shared in-flight promise/stale-401 handling and ignores forcePasswordChange, contradicting CODING_STANDARDS.md:548-550 ('one refresh path: refreshIfNeeded'). The concrete mutual-blacklist failure does not follow today: concurrent calls share the same old access-token jti and the backend's 60s grace returns the same successor, and forcePasswordChange is unreachable because login redirects on the flag and reset revokes refresh tokens. Real standards violation/duplication, low.

### [low] Kiosk cache (`kiosk_cache_<wid>`) is not cleared on sign-out or account switch
*Dimension: frontend-security — `frontend/src/lib/offline/queue.ts:21` — verdict: CONFIRMED*

**Evidence:** Kiosk cache key: `queue.ts:21` `function ckey(wid) { return `kiosk_cache_${wid}`; }`, written by `cacheGuests` (lines 199-205) and read by `loadCachedGuests` (207-212). Sign-out `frontend/src/lib/components/layout/Header.svelte:72-78` calls `clearGuestStores(); clearGuestCaches();`, and `clearGuestCaches` (`frontend/src/lib/stores/guestEvents.ts:242-252`) only removes keys where `k?.startsWith(CACHE_PREFIX)` (`offline_cache_`). Same in rejected refresh (`frontend/src/lib/api/client.ts:87-92`), dead session (`frontend/src/lib/utils/auth.ts:8-12`), and owner change (`frontend/src/lib/offline/queue.ts:403`). `removeKioskCache` (`queue.ts:195`) is only called on wedding deletion and kiosk 403/404/410 refusal. Kiosk rows hold name, pax, isVip, tableId, seatNumber and the key embeds the wedding id; `toPublicGuest` strips email/notes/rsvp/checkedIn/angbao (`guestTransform.ts:45-59`). Note: kiosk payload is accepted-public by wedding id, so this is a cleanup gap rather than a staff-PII leak; also `weddingdb_show_seat_numbers_<wid>` persists.

**Failure scenario:** Staff clicks Preview on Settings (opens kiosk tab, which calls `cacheGuests(wid, allGuests)` at `kiosk/[wid]/+page.svelte:118`), then signs out on a shared venue device. Every `offline_cache_*` is deleted, but `kiosk_cache_<wid>` remains with guest names, pax, VIP flag, table and seat numbers (plus the wid in the key) and survives into the next account's session unless a kiosk refusal/delete triggers removal. A stale kiosk cache can also keep showing seat numbers after the admin turns `showSeatNumbers` off while offline.

**Fix:** Delete `kiosk_cache_*` keys alongside `offline_cache_*` in `clearGuestCaches` (or add `clearKioskCaches` called from sign-out/rejected-refresh/owner-change), and optionally clear `weddingdb_show_seat_numbers_*`. If retaining kiosk cache on shared staff devices is intended, document it as accepted in CODING_STANDARDS.md.

**Verifier:** clearGuestCaches (guestEvents.ts:242-252) only removes keys prefixed offline_cache_; signout (Header.svelte:72-78), rejected refresh (client.ts:87-93), dead session (auth.ts:7-13) and owner change (queue.ts:403) never remove kiosk_cache_<wid> (queue.ts:21,199-212) or weddingdb_show_seat_numbers_<wid>. removeKioskCache is only called on wedding delete (weddings/+page.svelte:137) and kiosk 403/404/410 (kiosk +page.svelte:135). Payload is public guest fields (name, pax, isVip, table, seat; accepted-public design per standards:448-455), so this is a cleanup/stale-seat gap, not staff PII.

### [low] ImageEditor client validation does not mirror server URL/upload rules; raw URL interpolated into CSS preview
*Dimension: frontend-security — `frontend/src/lib/components/ui/ImageEditor.svelte:143` — verdict: CONFIRMED*

**Evidence:** `ImageEditor.svelte:17` defaults `accept = 'image/*'`, used at line 143 `<input id="{uid}-upload" type="file" {accept} ... onchange={handleFile}>`; `handleFile` (41-56) and `uploadFile` (`frontend/src/lib/api/client.ts:144-171`) perform no `file.size` or MIME/extension check, while the server only allows JPG/PNG/GIF/WebP/SVG and caps files at 5 MiB (CODING_STANDARDS.md:175-177; `backend/internal/handlers/upload.go`). The URL fallback input (lines 157-164) accepts any `type=url` text up to `LIMITS.url`; no client check mirrors the server's `sanitizeURL` (http(s) or `/`, `./`; no `()\"';}{\\` whitespace) from `backend/internal/handlers/wedding.go:331-349`. Line 78 interpolates the raw value: `style={`background-image: url(${value}); ...`}` and line 74 `<img src={value} ...>`.

**Failure scenario:** Admin selects a 12 MiB HEIC/AVIF file via the picker (matched by `image/*`, rejected by the server allowlist) or pastes `https://cdn.example/a)b;c` as Logo/Background. The client accepts it: the file is fully uploaded before the server answers 400 "File type not allowed" / 413 "File too large (max 5 MiB)", and the pasted URL is injected into the unquoted `url(...)` CSS preview (declaration injection on the preview element) before Save; persisted kiosk values are still server-sanitized, so impact is local/UX only.

**Fix:** Mirror server rules client-side: enforce `file.size <= 5 MiB` and restrict `accept`/checks to `.jpg,.jpeg,.png,.gif,.webp,.svg`; validate the pasted URL with the same scheme/charset rule as `sanitizeURL` and quote/encode it in the `style` preview (or set `background-image` via a `URL`/CSS property instead of string interpolation).

**Verifier:** ImageEditor accepts any 'image/*' and handleFile/uploadFile (client.ts:144-171) do no size/MIME checks, so a 12 MiB HEIC is uploaded in full before server 413/400 (upload.go:143-152). URL input (lines 157-164) has no client check mirroring sanitizeURL (wedding.go:329-348), and raw value is interpolated into unquoted style url(...) at line 78 (and img src at 74), allowing local preview CSS declaration injection until Save fails server validation. Persisted values are sanitized server-side, so local UX/self-injection only.

### [low] claimQueues accesses localStorage without guards; storage error aborts login navigation as a bogus 'Network error'
*Dimension: frontend-reliability — `frontend/src/lib/offline/queue.ts:411` — verdict: CONFIRMED*

**Evidence:** `const prev = localStorage.getItem(OWNER_KEY);` (390), `localStorage.getItem(OWNER_LABEL_KEY)` (400), `localStorage.setItem(OWNER_KEY, ownerId); localStorage.setItem(OWNER_LABEL_KEY, maskEmail(email));` (411-412), and `queuedWeddings()` iterating `localStorage.length/key(i)` (434-438) are all unguarded, while every other storage use in this module catches. `claimQueues` is awaited from `routes/login/+page.svelte:153` inside `selectWedding`'s try block, whose catch is `catch (err) { addToast('Network error', 'error'); }` and skips `goto` (line 156).

**Failure scenario:** After a successful login and select-wedding, `setAuth`/`setWeddingId` have run, then `localStorage.setItem(OWNER_KEY, ownerId)` throws QuotaExceededError (storage near full from cached guest lists plus queued mutations) or SecurityError (storage blocked). `selectWedding` catches it, toasts 'Network error', `loading` becomes false, and `goto('/wid/dashboard')` never runs; the user is stuck on the login picker and every retry fails the same way until a full reload. A throwing `getItem` at line 390 fails the same way.

**Fix:** Wrap the owner-key reads/writes and the `queuedWeddings()` iteration in try/catch and let login navigation proceed even when owner bookkeeping cannot be persisted.

**Verifier:** claimQueues has unguarded localStorage reads/writes at queue.ts:390,400,411-412 and unguarded length/key iteration in queuedWeddings :434-438, while getQueue/setQueue/caches in the same module catch. It is awaited inside selectWedding's try (login/+page.svelte:142-161), whose catch toasts 'Network error' and skips goto (:156). A QuotaExceededError on OWNER_KEY or a SecurityError (though setWeddingId :152 usually throws first for blocked storage) mislabels the failure and strands the user on login. Real but requires storage error; effect is recoverable by freeing storage/reload.

### [low] Settings save and seat-number toggle lack a wedding-switch guard; a stale response writes the previous wedding's state into the current page
*Dimension: frontend-reliability — `frontend/src/routes/[wid]/settings/+page.svelte:130` — verdict: CONFIRMED*

**Evidence:** `handleSave` (lines 114-139) captures nothing: `const updated = await updateKioskSettings(wedding.id, {...}); loadedKiosk = sent; wedding = updated; weddingTitle.set(updated.name ?? ''); weddingNameEdit = updated.name;` with no `forWid !== wid` check, unlike `loadSettings` (49-52, 73-79) which guards every write. `toggleSeatNumbers` (100-113) likewise awaits `updateKioskSettings(wedding.id, ...)` and its catch runs `setShowSeatNumbers(wedding.id, !next)` against whatever `wedding.id` is at catch time on the shared `showSeatNumbers` store. The `$effect` at line 82 handles wid changes in place, and the `[wid]/settings` route is reused by SvelteKit when only `wid` changes (e.g. browser Back/Forward between `/A/settings` and `/B/settings`).

**Failure scenario:** On `/A/settings` click Save; while the PUT is in flight use browser Back/Forward to `/B/settings` (effect reloads B). A's PUT resolves later: `wedding` becomes A's row, `weddingTitle` (global) shows A's name, `weddingNameEdit = A.name`, `loadedKiosk = A's payload`. B's settings page now displays A's wedding name and its next Save calls `updateKioskSettings(wedding.id /* A */, B's edited fields)`, writing B's venue/background into wedding A, while `hasUnsavedChanges` compares B's fields against A's baseline. If A's seat-number toggle fails after switching, its catch calls `setShowSeatNumbers(B-id, !next)`, flipping B's visible switch and localStorage key.

**Fix:** Capture `const forWid = wid` (and the wedding id) before the request and return before any state write when `forWid !== wid`.

**Verifier:** settings/+page.svelte handleSave :114-139 has no forWid guard; loadSettings :49-79 guards every write and the $effect :82 handles wid change in place. SvelteKit 3 reuses the page component for same route.id (client.js route_changed compares route.id, not params; no {#key} wrapper in [wid]/+layout). A late A PUT after switching to B sets weddingTitle (global), wedding=updated(A), weddingNameEdit=A.name, loadedKiosk=A's snapshot; next Save sends B's form fields to wedding.id=A. toggleSeatNumbers :106-108 reads wedding.id at catch time, so a late A rejection flips B's store/localStorage. beforeNavigate :155-158 is bypassed while saving=true, enabling Back during the in-flight PUT.

### [low] Reservation form accepts a whitespace-only name that the API rejects (and an offline reservation is then discarded)
*Dimension: frontend-reliability — `frontend/src/lib/utils/reservation.ts:6` — verdict: CONFIRMED*

**Evidence:** `reservationSchema` has `name: z.string().min(1, 'Name is required').max(LIMITS.name),` with no `.trim()`, while the drawer schema at line 26 is `z.string().trim().min(1, 'Name is required')`. Verified against installed zod 4.6.7 that `{name: '   '}` passes this schema. Server `handlers/guest.go:106` rejects it: `if strings.TrimSpace(body.Name) == "" { return nil, fuego.BadRequestError{Title: "Name is required"} }`. CODING_STANDARDS 'Frontend input limits': 'A field the API rejects is not a field the form may accept.'

**Failure scenario:** User enters only spaces in Full Name and submits. `validate()` calls `schema.safeParse(form)` and passes; online the POST fails with 400 'Name is required' and the whole reservation is rejected only after the user filled everything. Offline, `createGuest` queues the create; on reconnect sync returns `failed retryable:false 'name is required'` and the client drops the mutation with toast '1 offline edit discarded: name is required' -> the reservation is lost.

**Fix:** Use `z.string().trim().min(1, 'Name is required').max(LIMITS.name)` (and/or send the trimmed name).

**Verifier:** reservationSchema name (reservation.ts:6) is z.string().min(1).max(...) with no .trim(), unlike guestFormSchema:26; installed zod is 4.6.7. reservation/+page.svelte validate() :217-245 passes '   ' (input :330 bound raw) and handleSubmit :259-260 sends form.name untrimmed. Online handler guest.go:106 rejects TrimSpace(Name)=='' with 400 'Name is required'; sync path guest_service.go:998 and :1039-1040 returns failed retryable:false 'name is required', which queue.ts:338-359 drops with a discard toast. CODING_STANDARDS 'Frontend input limits' explicitly says a field the API rejects is not a field the form may accept.

### [low] Tables page error/loading state is not bound to the wedding that started the request; stale rejection replaces the new wedding's loaded tables
*Dimension: frontend-reliability — `frontend/src/routes/[wid]/tables/+page.svelte:390` — verdict: CONFIRMED*

**Evidence:** `retry()` (lines 384-395): `try { await loadData(); } catch (e: any) { tablesError = e.message ?? 'Failed to load tables'; ... } finally { loading = false; }` has no `forWid !== wid` check (contrast `seating/+page.svelte:102-109` and `search/+page.svelte:124-130` which both check `forWid !== wid` in catch/finally). `loadData` only guards its success path (`if (forWid !== wid) return;` line 116), so a rejected fetch propagates to `retry` with no wedding check. `handleSaveLayout` (356-378) likewise does no `forWid !== wid` check after `await saveLayout(...)`/`loadData()`. The `$effect` at 399 reloads for a new `wid` without remounting.

**Failure scenario:** Open `/A/tables` while the layout fetch is slow/failing; navigate via browser Back/Forward to `/B/tables` (same `[wid]/tables` route, component reused). B's `retry()` succeeds and clears `tablesError`, showing B's tables. A's pending `loadData()` then rejects and its `retry` catch sets `tablesError = 'Failed to load tables'` and `loading = false` on the shared component state, replacing B's loaded tables with the error panel until the user clicks Retry.

**Fix:** Capture `const forWid = wid` in `retry` (and `handleSaveLayout`) and guard catch/finally/template state writes with `forWid === wid`.

**Verifier:** tables/+page.svelte retry() :384-395 catches without a forWid check (seating/+page.svelte:103,108 and search/+page.svelte:117,125,129 do check); loadData guards only the success path (:116), and the effect :399-409 reloads in place for a new wid. A stale slow/failing A request rejects after B's retry succeeded, setting tablesError and loading=false on shared state; template :465-475 then renders the error panel instead of B's tables until Retry. No cancellation or wid binding on fetch.

### [low] Guests page leaves unassign/bulk-delete/bulk-move dialogs and context menu from the previous wedding alive across a wid change
*Dimension: frontend-reliability — `frontend/src/routes/[wid]/guests/+page.svelte:335` — verdict: CONFIRMED*

**Evidence:** The `weddingId.subscribe` reset block (lines 111-134) clears `selectedIds`, import state, `showDeleteConfirm`/`deleteTarget`, and `showMoveModal`/`moveGuest`, but NOT `showUnassignConfirm`/`unassignTarget`, `showBulkDeleteConfirm`, `showBulkMoveModal`/`bulkMoveTableId`, or `contextMenu`. `confirmUnassign` (330-347) computes `const forWid = wid;` at confirm time (not when the dialog opened) and calls `unassignSeat(forWid, target.id)` with the old wedding's `target.id`; the comment at line 334 claims 'The dialog stays open across a wedding switch: the call belongs to the old one', which the code does not do.

**Failure scenario:** On `/A/guests`, open the context menu or 'Unassign Table' dialog for guests of A, then navigate via browser Back/Forward to `/B/guests` (same `[wid]/guests` route, component reused). The old dialog/menu remains rendered: confirming Unassign sends A's guest id to wedding B (`unassignSeat(B, A-guest-id)` -> 404 toast); the stale context menu's Edit opens the drawer for A's guest on B's page (Save posts to B with A's id -> 404); Delete opens a confirm dialog targeting A's guest and `deleteGuest` sends the delete to B; the bulk-move modal stays open with 0 selected/stale table id.

**Fix:** Reset `showUnassignConfirm`, `unassignTarget`, `showBulkDeleteConfirm`, `showBulkMoveModal`, `bulkMoveTableId` and `contextMenu` in the `weddingId` subscription (or key the page on wid), and capture the wedding id at dialog open time for confirmUnassign.

**Verifier:** weddingId.subscribe reset (guests/+page.svelte:111-134) clears showDeleteConfirm/deleteTarget and showMoveModal/moveGuest but not contextMenu, showUnassignConfirm/unassignTarget, showBulkDeleteConfirm, showBulkMoveModal/bulkMoveTableId; same route.id is reused on wid change. confirmUnassign :330-337 captures forWid=wid at confirm time and sends old target.id with the new wid; stale menu Edit opens the drawer for A's guest and Drawer uses get(weddingId)=B + old id; stale Delete sets deleteTarget=A guest then deleteGuest uses current wid; bulk-move modal stays open with cleared selection/stale table id. Wrong-wedding requests hit 404 (no data corruption on server), but stale dialogs and wrong UI persist.

### [low] Kiosk removes the matchMedia 'change' listener from a new MediaQueryList instance, leaking handlers on every visit
*Dimension: frontend-reliability — `frontend/src/routes/kiosk/[wid]/+page.svelte:321` — verdict: CONFIRMED*

**Evidence:** `onMount` (lines 291-295): `const mq = window.matchMedia('(prefers-reduced-motion: reduce)'); ... mqHandler = (e: MediaQueryListEvent) => prefersReducedMotion = e.matches; mq.addEventListener('change', mqHandler);`. `onDestroy` (lines 320-323): `if (mqHandler) { const mq = window.matchMedia('(prefers-reduced-motion: reduce)'); mq.removeEventListener('change', mqHandler); }` — `matchMedia` returns a new MediaQueryList object per call, and `mq` from onMount is not retained, so removeEventListener runs against a different object (no-op) and the original listener stays attached.

**Failure scenario:** Mount `/kiosk/W`, leave (or remount for another wedding) repeatedly. Each mount leaves a live change listener holding the old component's `mqHandler`; when the OS reduced-motion setting changes, every leaked handler executes against destroyed component state, and the listener list grows with each navigation.

**Fix:** Keep the `mq` object from onMount in a variable and call `mq.removeEventListener('change', mqHandler)` on it in onDestroy.

**Verifier:** kiosk/[wid]/+page.svelte onMount :292-295 creates mq local to the callback and registers mqHandler; onDestroy :320-323 calls window.matchMedia again and removeEventListener on the new MediaQueryList. matchMedia returns a new MediaQueryList (distinct EventTarget/listener list) per call, so removal is a no-op and the original listener leaks on every mount; each future reduced-motion change dispatches to all leaked handlers. Low impact (writes stale component state, list grows).

### [low] Guest drawer dietary toggles have no aria-pressed and validation errors are not announced
*Dimension: ux-accessibility — `frontend/src/lib/components/ui/Drawer.svelte:448` — verdict: CONFIRMED*

**Evidence:** Dietary chip buttons toggle only `class={cn("dietary-chip", form.dietary.includes(opt.id) ? "dietary-chip-active" : "")}` (Drawer.svelte:446-453) with no `aria-pressed`; the active style changes background/border/color only (852-856). Form errors are `aria-describedby`-linked (e.g. 412, 417, 423, 458) but the error `<p>` elements are not live regions, and `save()` returns silently after setting `triedSave = true` when `guestFormErrors(form)` is non-empty (232-235) with no focus move.

**Failure scenario:** Screen-reader user editing a guest hears 'Halal, button' with no pressed state and cannot tell which dietary chips are selected; pressing Save with an invalid pax/email only paints red text beside the field, which is not announced and not focused.

**Fix:** Add `aria-pressed={form.dietary.includes(opt.id)}` (and to reservation dietary/RSVP toggles); focus the first invalid input and announce the error via aria-live/role=alert.

**Verifier:** Drawer.svelte:448-451 renders dietary chips as buttons whose only state cue is .dietary-chip-active changing background/border/color (852-856); no aria-pressed anywhere. Error <p>s at 412/417/423/458 are not live regions (no role=alert/aria-live anywhere in the file), and save() at 232-235 sets triedSave=true and returns on guestFormErrors with no focus move. Accessibility-only defect, severity low.

### [low] Users page role selects are unlabeled and mobile role Save/Cancel icon buttons have no accessible name
*Dimension: ux-accessibility — `frontend/src/routes/[wid]/users/+page.svelte:297` — verdict: CONFIRMED*

**Evidence:** `<select bind:value={editingRoleValue} class=...>` has no id/label/aria-label in both the desktop table (users/+page.svelte:297-301) and the mobile card (353-357). Mobile role-edit buttons render only `<Check>`/`<X>` with no aria-label and no title (users:358-365); desktop equivalents only carry `title="Save"`/`title="Cancel"` (302-308).

**Failure scenario:** A screen-reader admin editing a role hears 'combobox' with no name/current-field context; on a phone, the two icon buttons after the role select are announced as unlabeled 'button' and are indistinguishable (save vs cancel).

**Fix:** Add `aria-label="Role for {user.name}"` to the selects, and `aria-label="Save role"`/`aria-label="Cancel"` to all four icon buttons.

**Verifier:** users/+page.svelte:297-301 (desktop) and 353-357 (mobile) render <select bind:value={editingRoleValue}> with no id, label association, or aria-label. Mobile role-edit buttons (358-365) render only <Check>/<X> with no aria-label and no title; desktop ones (302-309) rely solely on title="Save"/"Cancel". Screen-reader naming defects, low.

### [low] Guest-facing kiosk is English-only while the product targets Chinese wedding receptions and sets lang=en
*Dimension: ux-accessibility — `frontend/src/routes/kiosk/[wid]/+page.svelte:694` — verdict: CONFIRMED*

**Evidence:** All guest-facing kiosk copy is English: `DEFAULT_DESCRIPTION = 'Enter your name to find your table and seat'` (kiosk:222), `placeholder="Type your name..."` / `aria-label="Search your name"` (693-694), empty states/errors `'No guests found'`, `'Try fewer letters, or the pinyin of the name.'`, `'No Seat Assigned'`, `'Please see the reception desk for seating.'` (643-644, 713-715, 764-767); date is hard-coded `toLocaleDateString('en-US', ...)` (356-358). app.html:2 sets `<html lang="en">` and the only Chinese in the default UI is the 囍 glyph (663). README:5 says 'for Chinese wedding receptions' and README:19 sells pinyin search at the door.

**Failure scenario:** A Mandarin/Cantonese-only guest at the kiosk tablet sees English instructions and errors ('Type your name...', 'No guests found. Try fewer letters, or the pinyin of the name.', 'Please see the reception desk for seating.') alongside Chinese names/venue; they cannot follow the instructions, and a screen reader pronounces their Chinese name with an English voice (lang=en).

**Fix:** Localize the kiosk guest-facing strings (default zh or per-wedding language setting) and set the document lang accordingly; at minimum show a Chinese instruction line and no-match hint.

**Verifier:** All kiosk guest-facing copy is hard-coded English (kiosk page 222, 643-644, 693-694, 713-715, 764-772, 755), date uses en-US (356-358), and app.html:2 sets lang="en"; no lang override or localization setting exists in frontend or backend (rg for i18n/locale/documentElement.lang only finds the zh collation in guestSearch.ts). README:5/19 targets Chinese receptions and pinyin search; no ADR/standard documents English-only as accepted. Note it is a product/i18n feature gap rather than a markup bug; lang=en matches the English UI, though Chinese guest names would ideally carry lang="zh". Low.

### [low] Kiosk swipe-to-go-back reads stale pointer state; pointerup on the sheet handle can fire backToSearch
*Dimension: ux-accessibility — `frontend/src/routes/kiosk/[wid]/+page.svelte:474` — verdict: CONFIRMED*

**Evidence:** `onMapPointerDown` always sets `swipeStartX/swipeStartYMap` (kiosk:469-472) and `onMapPointerUp` triggers `backToSearch()` when `dx > 80 && Math.abs(dy) < 60 && swipeStartX < 60` (474-480). The sheet handle's `onpointerdown={onSheetPointerDown}` calls `e.stopPropagation()` (367-378, 570-573), so map-view never sees that down, but `onSheetPointerUp` (398-423) does NOT stop propagation — the pointerup still bubbles to map-view's `onpointerup` with the stale start from a previous left-edge map touch.

**Failure scenario:** Guest taps/touches the map near the left edge (x<60) at roughly the sheet-handle's vertical band, then taps or drags the bottom-sheet handle at x≈180 with dy<60: the handle's pointerup bubbles to map-view, computes dx>80 against the stale swipeStartX<60, and calls backToSearch() — the guest's result sheet disappears back to search instead of collapsing/expanding.

**Fix:** Call `e.stopPropagation()` in `onSheetPointerUp` (and pointercancel), or ignore pointerup when no matching pointerdown was recorded (track an active pointer id and reset it on up/cancel).

**Verifier:** kiosk page: onMapPointerDown (469-472) unconditionally stores swipeStartX/swipeStartYMap; onMapPointerUp (474-480) compares against that stale state; onSheetPointerDown (367-378) stops propagation but onSheetPointerUp (398-423) does not. setPointerCapture retargets events to the handle, which is a descendant of .map-view, so pointerup still bubbles to onMapPointerUp. Sequence: prior left-edge map pointerdown (x<60, y in handle band) then handle pointerup at x≈180, dy<60 → dx>80 → backToSearch(). Precondition is narrow (initial 0,0 fails |dy|<60 because the handle sits low on screen), but the described stale-state path is real. Low.

### [low] Kiosk offline fallback caches guests but not the hall layout, so cached guests cannot be mapped to table names
*Dimension: ux-accessibility — `frontend/src/routes/kiosk/[wid]/+page.svelte:142` — verdict: CONFIRMED*

**Evidence:** Guest fallback uses `kiosk_cache_{wid}` (`cacheGuests`/`loadCachedGuests`, queue.ts:199-210; kiosk:107-149), but the layout is fetched only live via `getPublicLayout` (kiosk:54) and no layout cache exists (grep of queue.ts shows only guest/kiosk caches and queues). Public rows carry only `tableId` (`type PublicGuestRow = Pick<GuestResponse, 'id'|'name'|'tableId'|'seatNum'|'pax'|'isVip'>`, guestTransform.ts:12; backend publicGuest has TableID only, handlers/public_guest.go:17-25). Without a loaded layout every seated row renders `tableName(guest.tableId, tables, '')` → 'Seating is updating' (kiosk:741) and selecting the guest lands in `{:else if layoutError && !layoutLoaded} Seating could not load. Retry` (559-562).

**Failure scenario:** Kiosk loads at the reception on flaky WiFi (or a partial outage): the guest fetch fails and the cached guest list is shown ('Stale data'), while the layout fetch also fails/times out. Guests can find their name but every row says 'Seating is updating' and tapping it shows 'Seating could not load. Retry' — the cached fallback cannot answer 'which table?', the kiosk's whole purpose at the door.

**Fix:** Cache the public layout (tables, elements, hall size) per wedding alongside the kiosk guest list and fall back to it when the layout request fails; label the result as cached.

**Verifier:** Only guests are cached: kiosk uses cacheGuests/loadCachedGuests (kiosk:118,142-146; queue.ts:199-212) while layout is fetched live via getPublicLayout (kiosk:54) and no layout cache exists anywhere (queue.ts localStorage keys are only queue/kiosk guests). PublicGuestRow/toPublicGuest and backend publicGuest carry only tableId (guestTransform.ts:12,45-59; handlers/public_guest.go:17-25). With tables empty, result rows render tableName(...) fallback '' → 'Seating is updating' (kiosk:741) and selecting the guest hits the layoutError && !layoutLoaded branch 'Seating could not load. Retry' (kiosk:559-560). Caveat: once layout was loaded in the page session `tables` persists in memory across poll failures (loadLayout only sets layoutError), so the failure needs a session where the layout fetch never succeeded (e.g. flaky start/partial outage). ADR 001 documents the guest-cache fallback but never claims layout is cached, so no accepted design excuses the gap. Low.

### [low] iOS zooms on focus for drawer select/textarea: .form-input 15px beats the 16px mobile rule on select/textarea
*Dimension: ux-accessibility — `frontend/src/lib/components/ui/drawer.css:163` — verdict: CONFIRMED*

**Evidence:** `.form-input { ... font-size: 0.9375rem; ... }` (drawer.css:163-174; 15px) is applied to `<select id="guest-rsvp" ... class="form-input">` (Drawer.svelte:427), `<textarea id="guest-notes" ... class="form-input form-textarea">` (Drawer.svelte:442) and `<select id="move-table" ... class="form-input">` (MoveGuestDrawer.svelte:154). The mobile guard `@media (max-width: 767px) { input:not([type='checkbox']):not([type='radio']), select, textarea { font-size: 16px; } }` (app.css:201-206) uses element-only `select`/`textarea` selectors (specificity 0,0,1), which lose to `.form-input` (0,1,0 unscoped, or 0,2,0 scoped) in the unlayered drawer stylesheet; only `input` (0,2,1) wins tie.

**Failure scenario:** Receptionist on iPhone Safari opens a guest on the check-in page and taps the RSVP dropdown or Notes textarea while editing: computed font-size is 15px, so iOS Safari auto-zooms the viewport on focus, pushing the drawer controls off-screen and requiring a manual pinch-out.

**Fix:** Set `.form-input` to 1rem, or raise the mobile rule's specificity (e.g. `select.form-input, textarea.form-input { font-size: 16px }` / use `!important` in the existing unlayered media query).

**Verifier:** drawer.css:163-174 sets .form-input font-size: 0.9375rem (15px) and is imported scoped into Drawer.svelte (629), MoveGuestDrawer.svelte (191), TableDrawer.svelte (169). app.css:202-206 mobile rule uses element-only select/textarea selectors (specificity 0,0,1) that lose to .form-input (0,1,0 unscoped or 0,2,0 scoped); only input:not(...):not(...) (0,2,1) wins the tie. The rule is unlayered and no other 16px override exists (rg 16px finds only app.css:204). So select#guest-rsvp, select#move-table and textarea#guest-notes compute to 15px on <=767px and iOS Safari zooms on focus. Low.

### [low] Tables card nests a button inside role="button"; Space scrolls instead of navigating; editing from the context menu loses focus return
*Dimension: ux-accessibility — `frontend/src/routes/[wid]/tables/+page.svelte:495` — verdict: CONFIRMED*

**Evidence:** Card is `<div ... onclick goto(...) onkeydown={... e.key === 'Enter' || e.key === ' ' goto(...)} role="button" tabindex="0">` and contains `<button ... aria-label="Table options">` (tables/+page.svelte:495-515). Interactive content inside a role=button is invalid ARIA (descendants are flattened/presentational); the Space branch never calls `preventDefault()` (498), so Space navigates and scrolls the page. `openEdit()` clears `contextMenu` and opens the drawer without restoring `menuReturnFocus` first (202-212, menu item 564), unlike the guests page which calls `menuReturnFocus?.focus()` before opening (guests:1033); the Drawer's `trapFocus` captures the soon-unmounted menu item as `previous`, so closing returns focus to `<body>`.

**Failure scenario:** Keyboard user on Tables presses Space on a focused card: page navigates and scrolls; screen-reader user may not be able to activate the nested 'Table options' button as a distinct control; user opens Edit from the ⋮ menu, closes the drawer, and focus is dropped to body instead of the 'Table options' trigger.

**Fix:** Use a real clickable button/link for the card (or keep div click only) with the options button as a sibling/overlay, call `e.preventDefault()` for Space, and restore `menuReturnFocus` before opening the drawer as guests/+page.svelte does.

**Verifier:** tables/+page.svelte:495-515 is a div role="button" tabindex=0 containing a real <button aria-label="Table options"> — interactive content inside role=button is invalid and flattened in the accessibility tree; keydown at 498 handles Space without preventDefault. openEdit (202-212) clears contextMenu and sets showDrawer without focusing menuReturnFocus (contrast guests/+page.svelte:1033 and the comment at 305-307). In Svelte 5 render effects flush before user effects (batch.js:443-444), so TableDrawer mounts and its trapFocus action (focus.ts:31-58) captures document.activeElement after the focused menuitem was removed (body) or sees the dialog already present so the page $effect (339-346) skips restoring; on close focus lands on body, not the trigger. Minor correction: trapFocus captures body/unmounted element rather than reliably the menu item, but the outcome is as claimed. Low.

### [low] Header shows 'WeddingDB' instead of 'Reports' on the Reports page
*Dimension: ux-accessibility — `frontend/src/lib/components/layout/Header.svelte:12` — verdict: CONFIRMED*

**Evidence:** The TITLES map covers dashboard, guests, seating, search, kiosk, reservation, tables, settings, users (Header.svelte:12-22) but has no `/reports` entry, while Sidebar links `/${wid}/reports` labeled 'Reports' (Sidebar.svelte:36). `pageTitle = TITLES['/' + lastSegment] || 'WeddingDB'` (Header.svelte:25).

**Failure scenario:** Staff navigates to /{wid}/reports: the fixed header title reads 'WeddingDB' instead of 'Reports', losing the page-level context.

**Fix:** Add `'/reports': 'Reports'` to TITLES.

**Verifier:** Header.svelte TITLES (12-22) lacks '/reports' (and '/weddings'), while Sidebar.svelte:36 links '/{wid}/reports' labeled 'Reports' and the route frontend/src/routes/[wid]/reports/+page.svelte exists; Header.svelte:25 falls back to 'WeddingDB'. The reports page only sets document.title (line 29); the fixed app-bar title shown by Header reads 'WeddingDB'. Low.

### [low] Toasts cover the header/logout button on phones and cannot be dismissed
*Dimension: ux-accessibility — `frontend/src/lib/components/ui/ToastContainer.svelte:27` — verdict: CONFIRMED*

**Evidence:** `.toast-container { position: fixed; top: 1.25rem; right: 1.25rem; z-index: 1000; ... }` and `.toast-item { min-width: 18rem; ... }` with no dismiss button and default pointer events (ToastContainer.svelte:27-48). Header is `z-index: 50` with the logout button at the right edge (`header-logout-btn`, Header.svelte:101, 204-215). On a 360px phone a 288px toast at right:20px occupies x≈52-340, y≈20-70, overlapping the header's logout area (x≈300-344, y≈6-50); container z-1000 sits above header z-50.

**Failure scenario:** Receptionist taps Logout while a 3.5s success or 8s error toast is visible on a 360px phone: the tap lands on the non-interactive toast instead of the logout button; error toasts disappear after 8s with no way to dismiss or pause, so a long error message can be lost.

**Fix:** Offset the toast stack below the header (`top: calc(3.5rem + env(safe-area-inset-top) + 0.75rem)`), make the container `pointer-events: none` with `pointer-events: auto` on items, and add a dismiss button (and pause-on-hover/focus for errors).

**Verifier:** ToastContainer.svelte:27-35 is position:fixed top/right 1.25rem, z-index 1000, no pointer-events set (verified no pointer-events rule applies to toasts); .toast-item min-width 18rem (288px) at line 48; no dismiss button or hover-pause; stores/index.ts:25-27 auto-dismisses after 3500ms (error 8000ms). Header.svelte:117-121 is fixed z-index 50; logout button min 44px at header's right edge (lines 101, 204-215) → at 360px viewport button spans x≈292-336, y≈6-50 while toast spans x≈52-340, y≈20-70, so the z-1000 toast intercepts taps over most of the button and error text vanishes after 8s with no manual dismissal. Rendered globally in routes/+layout.svelte:8. No CODING_STANDARDS/ADR acceptance of this. Minor UX issue only; low severity stands.

## Plausible (runtime/deployment dependent)

### [low] No Strict-Transport-Security header anywhere in the deployment
*Dimension: backend-security — `backend/internal/middleware/headers.go:8` — verdict: PLAUSIBLE*

**Evidence:** `SetSecurityHeaders` sets only `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy` and a minimal CSP (middleware/headers.go:8-13). No `Strict-Transport-Security` header is set in the app, and the repo contains no reverse-proxy configuration that sets it (docker-compose.yml only notes TLS is terminated at a host reverse proxy).

**Failure scenario:** A user who first types/bookmarks `http://<domain>` before any HTTPS response has been seen and the domain is not in the browser HSTS preload list can be downgraded/MITM'd on that first request; without HSTS the browser keeps attempting plaintext and credentials/refresh tokens can be captured.

**Fix:** Set `Strict-Transport-Security: max-age=31536000; includeSubDomains` at the TLS-terminating reverse proxy (and/or in the app when `PUBLIC_URL` is https), and ship proxy config in the repo.

**Verifier:** In-repo evidence confirms no Strict-Transport-Security header: /home/itsgoyoung/Projects/WeddingDB/backend/internal/middleware/headers.go:8-12 sets only X-Content-Type-Options, X-Frame-Options, Referrer-Policy and a minimal CSP; repo-wide search finds no HSTS, and no reverse-proxy config is checked in (docker-compose.yml:5 notes TLS terminates at a host proxy; docs/dev/README.md:77-86 gives nginx/caddy snippets for body size/timeouts only; README.md:58 says put TLS at a reverse proxy). The app-level gap is real, but the claim of absence 'anywhere in the deployment' and first-request downgrade depend on unverifiable external host-proxy config, HTTP exposure and HSTS preload state, so PLAUSIBLE at low severity.

### [low] Pinyin backfill migration rewrites guest updated_at, shifting the legacy LWW fallback time and discarding queued offline edits
*Dimension: backend-reliability — `backend/internal/bootstrap/bootstrap.go:336` — verdict: PLAUSIBLE*

**Evidence:** bootstrap.go:333-339: `if err := db.Model(&models.GuestRecord{}).Where("id = ?", g.ID).Update("name_pinyin", py).Error; ...`. GORM's Update map callback adds `updated_at = now` whenever the map has no `updated_at` key and the model has AutoUpdateTime (gorm callbacks/update.go: `if field.AutoUpdateTime > 0 && value[field.Name] == nil && value[field.DBName] == nil`), so every row whose pinyin was backfilled gets updated_at overwritten with migration time. Per-column LWW uses updated_at as the fallback write time for legacy rows with no field_times entry (guest_lww.go:53-57, 93-98), and delete compares against it too (guest_lww.go:161-177).

**Failure scenario:** An existing deployment with pre-pinyin rows runs migrate at 2026-12-02 10:00 while a staff device has queued an offline edit stamped clientUpdatedAt 2026-12-01 15:00. Backfill sets each legacy row's updated_at to 2026-12-02 10:00; on sync replay mergeGuestWrite seeds every group from updated_at and drops all carried groups as older, mergeGuestUpdate returns applied=false, Sync answers `skipped` "older than server" with ServerRecord, and the client reverts the guest and drops the edit. A queued sync delete with the same older time also loses guestDeleteWins.

**Fix:** Use `UpdateColumn("name_pinyin", py)` (or a raw `UPDATE guest_records SET name_pinyin = ? WHERE id = ?`) so the backfill does not touch updated_at.

**Verifier:** Mechanism confirmed: db.Model(&models.GuestRecord{}).Where(...).Update("name_pinyin", py) at bootstrap.go:336 builds map[string]interface{} (gorm finisher_api.go:413-417) and GORM's update callback appends updated_at when absent from the map (callbacks/update.go:240-257). mergeGuestWrite seeds missing field_times from UpdatedAt (guest_lww.go:53-57, fieldTime 93-98) and guestDeleteWins uses UpdatedAt for rows with no field_times (161-177), so a backfilled legacy row's LWW fallback time becomes migration time. Completion depends on deployment state: a pre-pinyin DB being migrated while queued offline edits older than migration exist. Git history shows the pinyin backfill (Jul 2026) predates the offline queue (Aug 2026) and the queue creates rows with pinyin via guest_repo.go:116, so this is confined to direct/mixed-version upgrades. Low.

### [low] Old app container keeps serving while migrate applies destructive/re-key DDL
*Dimension: ops-deployment — `backend/internal/bootstrap/bootstrap.go:296` — verdict: PLAUSIBLE*

**Evidence:** bootstrap.go:296-301 comment: 'an instance still running the old code deletes with ON CONFLICT (guest_id) and gets 42P10 until it is replaced... docker-compose.yml starts app only after migrate completed (depends_on: service_completed_successfully), so docker compose up covers it'. Migrate runs `ALTER TABLE guest_tombstones DROP CONSTRAINT ..., ADD PRIMARY KEY (guest_id, wedding_id)` (line 415) and drops legacy columns (lines 311-315, 386-390). Compose recreates app only after migrate exits; it does not stop the old app container before migrate runs.

**Failure scenario:** Upgrading across the tombstone re-key with `docker compose up -d` while the old app container is still serving: migrate re-keys the PK, and until the new app replaces the old one, old-code guest deletes hit 42P10 (HTTP 500) and queries on dropped phone/label columns fail.

**Fix:** Stop the app before running migrate in the upgrade procedure (compose depends_on does not stop dependents), or make schema changes backward-compatible/two-phase.

**Verifier:** bootstrap.go:295-307 and :415 re-key guest_tombstones PK to (guest_id, wedding_id) and :311-315/:386-390 drop legacy phone/label columns; the comment itself admits an old instance gets 42P10 until replaced. Compose only gates the new app on migrate completion (docker-compose.yml:28-30); it does not stop the currently running old app before migrate runs, so during `docker compose up -d` the old container can serve while DDL applies. Actual exposure depends on Compose v2 orchestration ordering during recreate and on an upgrade crossing this specific version boundary; small window, deletes roll back.

### [low] App container runs nonroot but without read-only rootfs, no-new-privileges, or capability drop
*Dimension: ops-deployment — `docker-compose.yml:2` — verdict: PLAUSIBLE*

**Evidence:** Dockerfile:29 sets `USER nonroot` (good), but docker-compose.yml has no `read_only: true`, `security_opt: [no-new-privileges:true]`, or `cap_drop: [ALL]`; app rootfs paths such as /app/server and /app/static remain writable.

**Failure scenario:** A code-execution compromise in the app process (UID 65532 with Docker's default capabilities and writable rootfs) can overwrite /app/server or /app/static to persist across restarts and use default capabilities rather than being confined to the uploads volume.

**Fix:** Add `read_only: true` (plus tmpfs /tmp if needed), `security_opt: [no-new-privileges:true]`, and `cap_drop: [ALL]` to app; similarly restrict other services where feasible.

**Verifier:** Absence of read_only/security_opt/cap_drop in docker-compose.yml app service is verified (lines 2-40). However the failure scenario is overstated: Dockerfile stage 3 COPYs without --chown (only uploads at line 27 is chowned 65532:65532) and WORKDIR /app is created as root, so /app/server, /app/static and /app itself are not writable by UID 65532; and a non-root process (default Docker USER nonroot) gets empty effective/permitted caps, not Docker's default cap set (only bounding set). Residual gap is defense-in-depth only, with no ADR accepting it, but no path to the claimed persistence/capability escalation is shown in code.

## Refuted / unverified

### [low] Config docs list CORS_ORIGIN default as http://localhost:5173, but code reflects any Origin without credentials
*Dimension: ops-deployment — `docs/dev/README.md:211` — verdict: REFUTED*

**Evidence:** docs/dev/README.md:211 table lists `CORS_ORIGIN | ... | http://localhost:5173`; backend/internal/middleware/cors.go:10-17 has `origin := os.Getenv("CORS_ORIGIN")`; when unset it sets `origin = r.Header.Get("Origin")` and returns that arbitrary Origin in Access-Control-Allow-Origin (credentials only when CORS_ORIGIN is set).

**Failure scenario:** Operator trusts the documented default and leaves CORS_ORIGIN unset believing CORS is limited to http://localhost:5173; in production any website's Origin is reflected as allowed (without credentials), broader than the table implies.

**Fix:** Change the Default column to `unset (reflects request Origin, credentials disabled)` or set an explicit CORS_ORIGIN in deployment instructions.

**Verifier:** The same table row at docs/dev/README.md:211 explicitly states '(credentials allowed only for this origin; unset reflects request origin without credentials)', matching cors.go:10-17 and backend/.env.example:10. Reflecting Origin without credentials is the documented accepted design (auth is Bearer in sessionStorage, so no cookie/credential exposure); there is no code default of localhost:5173. The claimed operator misconception is contradicted by the documentation itself; only the 'Default' cell is cosmetically inaccurate.
