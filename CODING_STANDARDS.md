# Coding standards

Rules for this repository, read by people and coding agents. They apply to code
you write or change: new files and edited lines. Untouched code is out of scope.

Before editing, find the code with CodeGraph (`codegraph explore "<symbol or question>"`).
Each section below names its files and its verify commands. Run the verify block
for every area you touched before handoff.

## General

Files: all of `backend/` and `frontend/`.

- Follow the existing code first. Where the code is silent, use the idiom of the
  language and framework.
- Keep diffs small. No unrequested refactors, features, or new dependencies.
- Secrets live in env or a vault, never in code or logs.
- Handle every error (see Go errors below). Nothing vanishes silently.
- One shared function per shape conversion. Backend: `guestToEventData` builds SSE
  guest data, `SSEHub.publishGuest` publishes it, `toPublicGuests` builds public
  rows. Frontend: `frontend/src/lib/utils/guestTransform.ts` (`toGuest`,
  `reviveGuest`, `applyGuestPatch`) is the only API-row-to-`Guest` mapping. Do not
  map fields by hand in a page, store, or API wrapper.
- Measure and truncate user text by runes (Go) or code points, never bytes. A byte
  cut can split a CJK character and the database rejects it.
- Seating has two hard limits: a table's capacity may never drop below the pax
  already seated at it (`repository.ErrCapacityBelowSeated`), and one layout holds
  at most 200 elements (`services.MaxLayoutElements`, mirrored by
  `LIMITS.maxLayoutElements`). Both are rejected with 400 by the API and blocked in
  the UI before the request is sent.

## Go

Files: `backend/**/*.go`.

- Style: the [Uber Go style guide](https://github.com/uber-go/guide/blob/master/style.md).
  Idioms and stdlib usage: the `use-modern-go` skill, at the version in
  `backend/go.mod` (Go 1.27).
- Lint config: `backend/.golangci.yml`. Do not add `//nolint` without a reason
  after it.

### Go errors

- Sentinel errors live in an `errors.go` file in the package that owns them:
  `backend/internal/services/errors.go` and `backend/internal/repository/errors.go`.
  Each message is written once. No `errors.New` next to the
  code that returns it, and no duplicate sentinel in another package. The handler
  maps a sentinel to a typed `fuego` error.
- Wrap with context when the error crosses a layer:
  `fmt.Errorf("assign seat: %w", err)`. Compare with `errors.Is`.
- Log when the work is best-effort and the request must still succeed. Otherwise
  return the error.
- An error nothing can act on carries a one-line reason beside the directive:
  `//nolint:errcheck // reason`.
- Tests fail on an unexpected error with `testutil.NoErr(t, err)`. Do not discard it.

### Go structure

Files: `backend/internal/{handlers,services,repository,models,utils}`.

- Layering: a handler calls a service, and a service calls a repository.
  - A handler decodes the request, validates input, calls services, and maps
    results or errors to `fuego` errors.
  - A service owns business rules and orchestration across repositories.
  - A repository owns gorm queries and takes `ctx`.
  - Wiring lives in `handlers.RegisterRoutes`. Start from `register.go`.
- Constructors inject dependencies: `NewGuestService(guestRepo, sseHub, db)`.
- Never `db.Save` a whole row. Write the intended columns (`Updates`, `Select`) or
  a model-specific column list. `Save` writes every column from a copy read
  earlier: it restores an admin's previous role and re-inserts a row someone else
  deleted. A `Save`/`Updates` that matches no row is a missing row, not a no-op.
- SSE events are published through `SSEHub.publishGuest`, which queues them so one
  wedding's events leave in publish order. Never publish from a goroutine per
  event: out-of-order delivery makes a deleted guest reappear.
- One replica's Redis subscriber re-subscribes on its own after a dropped
  connection, and events published during that gap are lost. `SSEHub.subscribeRedis`
  reads `ChannelWithSubscriptions` and closes every local stream on a
  re-subscribe, so each client reconnects and refetches a snapshot. Test:
  `TestSSEHub_ResubscribeClosesLocalStreams`.
- Package-level vars hold sentinel errors and constant tables only. No mutable state.
- Thread `c.Context()` from the handler through services and repositories.
  `context.Background()` belongs in bootstrap and detached workers.
- `internal/utils` stays pure: no db, no http, no shared state. Model methods
  stay pure too: JSON marshaling and derivation.
- Lock order: a write that touches guests or tables locks the wedding row first
  (`repository.LockWedding`), then the table row (`lockTable` in `services`).
  Another order can deadlock against guest writes.
- The wedding row lock sets `SET LOCAL lock_timeout = '5s'` (`repository.LockWedding`),
  so a waiter fails fast instead of holding a pool connection. The global error
  handler maps Postgres `55P03` to HTTP 503 "Busy saving another change, please
  retry". Test: `TestLockTimeoutIsRetryable`.
- A check-then-write guard (last admin, guest cap, seat overlap) runs the check
  and the write in one transaction that holds a row lock. A count outside the
  write's transaction races.
- A missing row on a lookup by id maps to the package's not-found sentinel and
  HTTP 404. It never returns a zero value with a nil error.

### Go tests

- Stdlib `testing` in `internal/<pkg>/*_test.go`. Table-driven with `t.Run` when
  cases repeat. Request/response tests for handler behaviour.
- No new test dependency.
- A test that asserts an invariant carries the invariant's name. A test that
  disagrees with an invariant is a bug in the test.
- Not required, by owner decision: a concurrency test for the SSE keepalive token
  recheck, and a concurrent (Postgres) test for the last-admin lock. The sequential
  `TestAdminRepo_LastAdminGuard` is enough. Do not report their absence as a gap.

### Go bitwise ban

Files: `backend/**/*.go`.

Changed Go code carries no `&`, `|`, `^`, `&^`, `<<`, or `>>`. Write:

| Bitwise pattern | Write instead |
|---|---|
| `if flags & X != 0` | compare the field directly, or `slices.Contains` over the allowed values |
| `a \| b` flags | a named stdlib constant, or a helper that names the combined set |
| `x << n` / `x >> n` | `*` and `/` on decimal quantities, or a helper whose name states the arithmetic |
| `^x` mask | a named constant for the mask |
| sort order picked by bit test | compare only present values (`if req.Sort != ""`) |

Ignore hits in strings and comments. Regex literals are strings, so they are not hits.

### Verify

```sh
cd backend && golangci-lint run ./... && go vet ./... && CGO_ENABLED=1 go test -race -p 1 ./...
git diff -U0 origin/master -- 'backend/*.go' | grep '^+' | grep -nE '(<<|>>|&\^|\^| & | \| )'
```

The second command lists added lines that use bitwise operators. Each hit is a
violation or a false positive in a string or comment. No hits means the rule holds.

## Security boundaries

Files: `backend/internal/config/{config,server}.go`,
`backend/internal/handlers/{register,upload,sse,guest}.go`,
`backend/internal/services/{report_service,sse,guest_service}.go`.

- Startup rejects `JWT_SECRET` shorter than 32 characters, missing secrets, and
  shipped placeholder secrets. Generate secrets with `openssl rand -hex 32`.
- Every request body has a 1 MiB limit, whatever its content type, including
  requests without `Content-Length`. `config.NewFuegoServer` sets it once with
  `fuego.WithMaxBodySize`, so no handler ever sees an unbounded body, and the
  engine error handler maps the resulting `*http.MaxBytesError` to HTTP 413 before
  handler side effects. Multipart uploads retain their separate file-size limit.
  Test: `TestNewFuegoServer_LimitsEveryBodyType`.
  HTTP `ReadTimeout` is five minutes; `WriteTimeout` stays zero for SSE.
- Untyped errors return a generic HTTP 500. Never expose driver/query details
  through typed error titles, details, or per-item offline-sync failure reasons
  (including HTTP 200 responses). Preserve known validation/business errors;
  log unexpected failures server-side and return a generic message.
- CSV export prefixes text cells starting with `=`, `+`, `-`, or `@` with an
  apostrophe. Apply this to guest names, table names, gifts, and summary rows;
  CSV quoting alone does not prevent formula injection. Frontend and backend have
  one helper each: `csvField` in `routes/[wid]/guests/+page.svelte` and
  `GenerateCSV` in `services/report_service.go`. Numbers are never prefixed.
- Upload rejects non-admin callers without wedding scope before parsing or
  writing files. Wedding authorization follows the existing JWT scope;
  admins retain cross-wedding access. SSE admits at most 100 concurrent streams
  per wedding and 20 per user across the deployment using atomic Redis leases;
  overflow returns
  HTTP 429 and Redis admission errors return HTTP 503 before stream headers.
  Disconnect releases its lease, crashed servers' leases expire, and active
  streams renew leases. Failed or expired renewal closes the stream; write
  deadlines bound blocked writes to the locally confirmed lease lifetime. Other
  weddings retain independent capacity. Redis must preserve lease keys and its
  clock must not jump forward while streams are active. Each keepalive tick
  re-runs `ValidateToken`; a rejected token closes the stream, an outage keeps it.
- Shutdown order: `SSEHub.CloseStreams`, then `Server.Shutdown`, then
  `SSEHub.Shutdown`. The publish loop keeps draining until the HTTP drain ends,
  so writes committed during the drain still reach other replicas.
  Test: `TestSSEHub_ShutdownPublishesQueuedEvents`.
- Uploads have a per-file limit (5 MiB) and a rate limit of 60 per account per
  hour (`UploadRateMiddleware`, `AuthService.CheckUploadRate`). There is no disk
  quota. A failed write removes the partial file before returning 500.

### Verify

Run the Go verify block above. Then run the focused security regressions with
`TEST_DATABASE_URL` pointing to a dedicated PostgreSQL test database so the CSV
integration test executes rather than skips:

```sh
cd backend && CGO_ENABLED=1 go test -race -p 1 ./internal/config ./internal/handlers ./internal/services -run 'TestLoadEnvJWTSecretLength|TestUntypedErrorsAreGeneric|TestRegisterRoutesJSONBodyLimit|TestNewFuegoServer_TimeoutsForLongTransfers|TestUpload_|TestGenerateCSV_FormulaInjection|TestSSEHub_ConcurrentWeddingLimit|TestSSEHub_PerUserLimit|TestSSEWeddingStreamLimit|TestRegisteredGuestSeatDatabaseErrorIsGeneric|TestSyncDatabaseErrorIsGeneric' -count=1
cd backend && TEST_REDIS_ADDR=127.0.0.1:6379 CGO_ENABLED=1 go test -race ./internal/services -run '^TestSSEHub_(DistributedWeddingLimit|RenewalFailureClosesStream)$' -count=1
```

Reviewers must check rejection before side effects, absence of internal error
text, CSV data and summary cells, and SSE capacity release, not only status codes.

## Frontend API and pagination

Files: `frontend/src/lib/api/*.ts`, `frontend/src/routes/[wid]/**/+page.svelte`.

- One `listX(weddingId, { limit, cursor })` returns a page with `nextCursor`.
- One `fetchAllX` drains cursors: `while (cursor)`, with `limit: 100`. The server
  default is 100 and its cap is 500 (`handlers/guest.go`).
- Encode the cursor with `encodeURIComponent` when you build a query string by hand.
- Lists load with infinite scroll. Do not add a numbered page list, a page-size
  selector, prev/next buttons, or a "load more" button.
- Reference: `listGuests` and `fetchAllGuests` in `frontend/src/lib/api/guests.ts`.
  Find other callers with CodeGraph.
- Guest store writes go through `upsertGuest` and `removeGuest` in
  `frontend/src/lib/stores/guestEvents.ts`, so `guestList`, `guestMap`, and table
  occupancy stay in step. A page or component never calls `guestList.update`
  itself.
- An online mutation patches the same stores from the API wrapper in
  `frontend/src/lib/api/guests.ts` as soon as the request succeeds. The SSE echo is
  confirmation, not the only path: seating maps and drawers must not wait for it.
- An SSE event older than the row the store already holds is dropped
  (`updatedAt` comparison in `guestEvents.ts`). The server's per-column rule picked
  the winner; a late event must not undo it.
- Dialogs use `role="dialog"`, `aria-modal="true"`, an accessible label, Escape to
  close, `use:trapFocus`, and a labeled close button. A clickable row has a
  real button inside it for keyboard users.
- Escape closes only the topmost dialog: register it with `registerEscape`
  (`frontend/src/lib/utils/focus.ts`) in `onMount` or an `$effect`, never with a
  component-level `<svelte:window onkeydown>`. Otherwise one keypress closes the
  dialog and the drawer under it, dropping unsaved edits.

### Verify

```sh
cd frontend && npm run check && npx vitest run
```

## Frontend input limits

Files: `frontend/src/lib/utils/limits.ts` (`LIMITS`),
`backend/internal/services/limits.go` (`Max*Len`, `Validate*Text`,
`MaxGuestPartySize`), every `<input>` and `<textarea>` whose value the API validates.

- Every backend character cap has a matching `maxlength` on the input. Both read
  the number from `frontend/src/lib/utils/limits.ts`. Never type the number into
  a template.
- A field the API rejects is not a field the form may accept. Online, the whole
  submit fails. Offline, the edit retries until the queue drops it.
- Number caps are checked before save, not only by `min`/`max`: the guest drawer
  saves on click, so the browser never enforces them. `guestFormSchema` in
  `frontend/src/lib/utils/reservation.ts` checks name, pax (1 to `LIMITS.guestPax`)
  and angbao (integer, 0 or more) and shows the error next to the field.
- HTML `maxlength` counts UTF-16 units and Go counts runes, so HTML is stricter
  for emoji, never looser.
- Guest email is empty or one bare address: `services.ValidGuestEmail` on the
  server, `guestEmailSchema` (zod) in the drawer and CSV import. Zod is
  stricter (it refuses `a@b` and non-ASCII), never looser. The server checks
  only a write that carries `email`, so a legacy row can still edit other fields.
- Passwords are ASCII only, 8 to 72 characters. `validatePassword` rejects every
  byte outside `!` to `~`. That keeps bytes and characters equal, which keeps
  bcrypt's 72-byte limit from truncating.

### Verify

Find every cap in `backend/internal/services/limits.go` and its mirror in
`frontend/src/lib/utils/limits.ts`, then find each matching input with CodeGraph
(`codegraph explore "maxlength"`). Every cap has an input. Adding a cap or a form
input means changing both files and the field that feeds it.

## Offline sync

Files: `backend/internal/services/guest_service.go` (`Sync`, `mergeGuestUpdate`),
`backend/internal/services/guest_lww.go`, `backend/internal/services/guest_patch.go`,
`backend/internal/repository/guest_repo.go` (`FindByIDForUpdate`, `Update`),
`frontend/src/lib/offline/**`, `frontend/src/lib/stores/guestEvents.ts`,
`frontend/src/lib/api/guests.ts`.

Design record: [ADR 001](docs/adr/001-offline-sync.md) and
[ADR 003](docs/adr/003-per-column-lww.md).

### Model

- Guest-only offline. Tables and layout edits need a connection.
- Mutation ops: `create`, `update`, `delete`, `checkin`, `checkout`.
- `localStorage` key `offline_queue_{wid}`: a FIFO of `QueuedMutation`, capped
  at 500. A full queue refuses the new edit: `enqueue` throws before the
  optimistic patch and the UI shows the error. Dropping the oldest could lose
  a create and every later edit to that guest.
- `localStorage` key `offline_cache_{wid}`: the last complete staff guest list,
  stored as app-shaped `Guest` objects. Read it back with `reviveGuest`, never
  `toGuest`. The kiosk uses its own key, `kiosk_cache_{wid}`.
- Sync posts at most 100 mutations and at most 900 KB of UTF-8 JSON per request
  (`nextChunk` in `queue.ts`), so a batch stays under the 1 MiB body limit. The
  handler enforces the count (`maxSyncMutations`) and answers HTTP 400 above it.
  A 4xx drops the chunk, except 401, 403, 408, 413, 425 and 429, which keep it
  queued. 408 and 425 are transient: dropping them would lose the edits.
- A mutation carries `clientUpdatedAt` and `baseUpdatedAt`.
- Sync runs on `online`, visibility change, mount, and manual retry. The queue
  drains before the guest list is reseeded.
- The kiosk is read-only. Check-in stays on the staff seating screen.
- Bulk import is blocked offline.
- Create uses a client-generated UUID that is final. No rewrite is needed. The
  online POST sends the same `id`, and a network-error fallback queues the create
  under that id, so a lost response never makes a second guest. The server
  answers a create whose id already exists in the wedding with the stored guest
  (HTTP 200, no write, no SSE). An id owned by another wedding returns 409.
  Test: `TestGuestCreate_ClientIDIsIdempotent`.
- A queued fallback reuses the `clientUpdatedAt` taken before the online attempt.

### Per-column last write wins

Online and offline writes use one rule, so a guest's data is the same whichever
device wrote last.

- Each column group keeps its own write time in `guest_records.field_times`
  (JSON map, group name to RFC 3339 time). A column without an entry falls back
  to `updated_at`; a legacy row seeds every group from `updated_at` on its first
  merged write.
- Presence rule: a write changes only the groups it carries. An absent field
  keeps its stored value, an explicit `null` clears a nullable field, and a
  sparse client write leaves every other group alone.
- Column groups: `name`, `email`, `pax`, `tableId`+`seatNum`, `rsvp`,
  `checkedInAt`, `notes`, `dietary`, `isVip`, `angbaoAmt`, `giftItem`.
  `tableId` and `seatNum` share one time; every other column has its own.
- Online writes stamp server time, raised to 1ms after any stored group time
  it does not exceed, so a replica whose clock is behind cannot make the write
  lose and a tie never happens (invariant 5 reads one as a replay). The row's
  `updated_at` moves forward by at least 1ms at millisecond precision. Offline
  writes stamp `clientUpdatedAt`, clamped
  when in the future (invariant 6), and a missing timestamp fails.
- A create stamps every group with its operation time.
- Online and offline writes call one merge function. Create-existing-id and the
  online put both take the guest row lock and merge the carried groups.
- Delete is row-level: it applies only when newer than every column write on the row.
- Online delete stamps its tombstone at server time, raised to 1ms after the
  newest stored group time, so a queued create replay can never predate it.
- Seat overlap and the guest cap are checked on the merged result, not on each
  mutation alone.
- Status `skipped` means no column won. It returns `serverRecord`, and the client
  reverts.

### Invariants

Reviews and audits of sync code judge against this list. A change to a rule
updates the rule here, its test, and ADR 003 in the same diff. A behaviour this
list does not cover is a question for the owner, not a bug to fix.

1. **Per-column last write wins.** Each group keeps the value of its newest write.
   A write changes only the columns it carries. Tests:
   `TestSync_NewestWins`, `TestSync_PartialUpdatePreservesFields`.
2. **Seat moves together.** `tableId` and `seatNum` win or lose as one group.
   Target test: `TestSync_TableAndSeatWinTogether`.
3. **Undo is neutral.** Check-in writes `checkedInAt`, `rsvp`, and the payload
   fields it carries. Check-out writes `checkedInAt = null`. Both follow the same
   time rule as any edit. A check-in on a guest already checked in keeps
   `checkedInAt`, `rsvp` and `notes` as stored; only `angbaoAmt` and `giftItem`
   merge. With no column won it is `skipped` with reason "already checked in".
   A check-in note is appended to the stored notes as a `notes` write under
   invariant 1. When another device wrote `notes` after the check-in time, or
   the joined notes would pass the notes cap, the note is dropped. The check-in
   still reports `applied` because `checkedInAt` won. This is accepted: the
   response does not list the columns a mutation lost. Tests: `TestSync_ArrivalAndUndoFollowTime`,
   `TestSync_UndoBeatsUnrelatedNewerEdit`,
   `TestSyncCheckOut_PostgresLosesToCheckInCommittedWhileWaiting`,
   `TestSync_CheckInReplayWhileCheckedInIsSkipped`.
4. **Delete is a row write.** A delete applies when newer than every write on the
   row. An older delete is `skipped` with `serverRecord`: the client restores
   the guest and drops the delete, since its time can never catch up.
   Test: `TestSync_DeleteLosesLWW_Skipped`.
5. **Replay is a no-op.** A mutation already applied reports `applied` and changes
   nothing, notes included. A written `mutationId` is stored per wedding in
   `applied_mutations` in the write's transaction; a seen id answers `applied`
   with the stored row and writes nothing, even after the clock lead that
   clamped the first attempt has passed. Tests: `TestSync_ReplayOfAppliedBatchIsApplied`,
   `TestSync_CheckInReplayDoesNotDuplicateNotes`, `TestSync_CheckOutReplayIsApplied`,
   `TestSync_RetryAfterClockLeadPassedIsNoOp`.
6. **Clocks never run ahead.** A future `clientUpdatedAt` is clamped to server time,
   or to 1ms after `baseUpdatedAt` cut to ms when sent, so a replay gets the same
   time. The client cuts `baseUpdatedAt` to ms, so the next ms is the first
   instant that beats the write it saw. A clamped create has no base: its retry
   reuses the stored `created_at` and writes nothing, and a tombstone this
   wedding owns on its id wins. A clamped update, check-in or check-out without
   a base takes the guest's `created_at` too; such a check-in writes its note on
   that tie. A seen
   mutation id is answered from `applied_mutations` before the write, so a tie
   carrying an id writes its note; only a legacy client without one guesses
   from the notes suffix. A slow clock with a base is raised to the same
   1ms-after-base instant. A clamped or raised time passes server time only when
   the base is not past the stored row's `updated_at`, a time the client could
   have seen. A larger base caps at server time. A base within the stored time
   caps at 1ms past the newest write time stored for that guest, or at server
   time, whichever is later. That cap reads server time, so when it lands below
   the base instant the replay time is not the same on every attempt. Stability
   there relies on the mutation id, and a legacy client without one can
   overwrite a newer edit on retry. A replica whose clock runs ahead stores
   times past this server's clock, and an edit made against one of those must
   still win here. A client sending a base past every stored time cannot push
   stored times past server time. A sync create for an id this wedding
   tombstoned is `skipped` with reason "deleted", whatever the times, same as
   online `Create`. The clamp sets only the merge time: a check-in stores its
   arrival as `clientUpdatedAt` capped at server time. A missing time fails.
   Tests: `TestSync_FutureClockClamped`,
   `TestSync_FutureClockCheckInStoresArrivalNotBase`,
   `TestSync_FutureClockReplayIsNoOp`, `TestSync_FutureClockClampBeatsMsCutBase`,
   `TestSync_FutureClockCreateRetryKeepsLaterEdit`,
   `TestSync_FutureClockCreateRetryAfterDeleteSkipped`,
   `TestSync_FutureClockBaselessEditRetryKeepsLaterEdit`,
   `TestSync_FutureClockBaselessCheckInKeepsNote`,
   `TestSync_FutureClockTiedCheckInKeepsNote`, `TestSync_SlowClockEditBeatsSeenBase`,
   `TestSync_SlowClockEditBeatsFutureStoredTime`,
   `TestSync_FastClockEditBeatsFutureStoredTime`,
   `TestSync_SlowClockRaiseCappedAtStoredTime`,
   `TestSync_FutureBaseDoesNotMoveStoredTimesPastNow`,
   `TestSync_CreateAfterOwnTombstoneIsSkipped`,
   `TestSync_ZeroClientTimeFails`.
7. **Offline validates like online.** A field the online API refuses fails the
   mutation without retry. Test: `TestSync_UpdateValidatesLikeOnline`,
   `TestSync_CheckInRejectsNegativeAngbao`. A full guest cap, a full table or a taken seat stays
   retryable: another guest may be deleted or move off the seat while the edit
   waits. Test: `TestSyncErrorRetryable_TransientConflicts`. A seat whose table
   is gone, or that no longer fits it, is dropped instead: the guest lands
   unseated and the rest of the create or update applies, since another device
   deleted or shrank the table. Test: `TestSync_TableSeatValidation`.
8. **One bad mutation fails alone.** A body item that cannot be decoded is
   answered `failed` with `retryable: false`. The rest of the batch applies.
   Test: `TestSync_MalformedMutationFailsAlone`. A `failed` mutation is dropped by
   the client only when `retryable` is `false`; a retryable failure stays queued.
   Test: `TestSync_ValidationFailureIsNotRetryable`.
9. **Queued edits follow their owner.** A different account logging in on the
   device replays every queue first, then asks before discarding what is left.
   `claimQueues` runs after wedding selection. The owner is the user id (JWT
   `sub`) at `offline_owner`; the prompt names the previous account by its masked
   email (`j***@x.io`) from `offline_owner_label`. Never store a plain email.
   Test: `a different user logging in drops the previous user edits` (storage test).

### Data flow

- Enqueue (offline): a UI action calls its `guests.ts` wrapper. When the fetch
  throws or `navigator.onLine` is false, the wrapper calls `queue.ts enqueue(wid,
  {op, guestId, clientUpdatedAt, baseUpdatedAt, payload})`, patches the store
  optimistically, and shows the toast "queued offline (N)".
- Sync (reconnect): `queue.syncQueue(wid)` posts the queue to
  `POST /api/weddings/{wid}/guests/sync`.
  `applied` drops the mutation and keeps the optimistic state until SSE confirms.
  `skipped` reverts the guest to `serverRecord`, drops it, and toasts. `failed`
  keeps it queued, unless the server marked it `retryable: false`: that one is
  dropped with its reason, so it cannot block the queue forever. After the batch,
  `seedGuests(fetchAllGuests)` reloads.
- Network failure detection covers Chrome `Failed to fetch`, Safari `Load failed`,
  and Firefox `NetworkError`.

### Local search and cache

- Kiosk and staff search run in memory. No request while typing.
- Initial load: `GET /api/public/weddings/{wid}/guests` (paged, includes `pinyin`),
  then `cacheGuests(wid, list)`.
- Ranking in `frontend/src/lib/utils/guestSearch.ts`: exact name, name prefix,
  pinyin prefix, name substring, pinyin substring.
- A failed kiosk load falls back to `kiosk_cache_{wid}`. The UI labels it as a cache result.
- Attendance status and RSVP are staff-only. Public responses never include
  `rsvp`, `checkedInAt`, `notes`, or `email`. Test: `TestPublicGuestJSONOmitsPrivateFields`.
- The public kiosk API takes the same wedding id as staff URLs and has no
  per-wedding opt-in. Anyone with the wedding id can list guest names, pax, the
  VIP flag, the table, and the seat when `showSeatNumbers` is on. This is the
  accepted design. Do not share staff URLs publicly. If the exposure becomes a
  problem, add a per-wedding kiosk opt-in or a separate kiosk slug.
- `namePinyin` is hidden on the admin model and sent as `pinyin` in guest JSON.

### Edge cases

- Clock skew: future client clocks are clamped. `enqueue` stamps `baseUpdatedAt`
  with the server `updatedAt` the device last saw (`serverStamp`, null for a
  create). Never the row's `updatedAt`: an earlier optimistic patch set it from
  the local clock. The server
  accepts it but per-column LWW decides; it does not reject stale reads today.
- Refresh fails offline: the queue is kept and the header shows the queued count.
  Access tokens are still required to sync.
- SSE echo of your own sync: upserting the same guest is harmless.
- Cold offline start is unsupported until a service worker caches the app shell.
  The app must load once before the network drops.
- Kiosk idle reset: `kioskIdleResetSeconds` (0 = off). Activity re-arms the timer;
  expiry clears the query and selected guest.

### Verify

```sh
cd backend && CGO_ENABLED=1 go test -run 'Sync' ./internal/services/
cd frontend && npx vitest run
```

## Auth and token revocation

Files: `backend/internal/services/auth_service.go`, `backend/internal/middleware/auth.go`,
`backend/internal/handlers/auth.go`, `backend/internal/handlers/admin.go`,
`backend/internal/repository/token_repo.go`, `backend/internal/repository/admin_repo.go`
(`TokenVersion`, `RaiseTokenVersion`).

### Model

- Access JWTs carry `tv` (token version). Redis caches the current version per
  user at `user:{id}:tv`; `admin_users.token_version` is the durable copy. A
  missing Redis key is reloaded from Postgres with SETNX, so a Redis restart never
  revives revoked tokens. Test: `TestRevokeUserTokens_SurvivesRedisDataLoss`.
- The `jti` blacklist lives only in Redis. Losing Redis data revives logged-out
  access tokens until they expire (at most 15 minutes).
- Logout blacklists the access token's `jti` at `blacklist:jti:{jti}` for the
  token's remaining life. It deletes the presented refresh token and every
  successor along `replaced_by` (`TokenRepo.DeleteChain`), so logging out with a
  consumed token ends the session too. Test: `TestTokenRepo_DeleteChainFollowsSuccessors`.
- Admin revoke deletes the user's refresh tokens in Postgres, loads `tv` (so INCR
  on an emptied Redis starts above the stored value), increments it, then raises
  `admin_users.token_version` to the new value (never lowers it). A Redis restored
  from an old snapshot can hold less than Postgres, so after the INCR the revoke
  raises the key to the stored value plus one when it is not already above it.
  Test: `TestRevokeUserTokens_StaleRedisSnapshotGoesAboveDurableVersion`.
- The account lockout (`CheckLoginAccountRate`) reserves a slot with an atomic
  INCR before the password check, so parallel guesses cannot all pass. Every
  outcome except a wrong password returns the slot (`ReleaseLoginAccount`); the
  release never recreates an expired key and runs on `context.WithoutCancel`, so
  a client disconnect cannot keep the slot. Tests:
  `TestLoginAccountRate_ConcurrentBurstCapped`,
  `TestReleaseLoginAccount_CanceledContextStillReleases`. The per-IP cap
  (`CheckLoginIPRate`) only reads the count and `RecordLoginIPFailure` counts a
  wrong password, so logins in flight behind one venue NAT hold no slot. Test:
  `TestLoginIPRate_CountsFailuresOnly`.
- Every rate-limit key takes its address from `clientIP` (`handlers/auth.go`),
  which collapses IPv6 to its /64. One subscriber owns a whole /64, so per-/128
  keys would let it rotate addresses past every limit. Test:
  `TestClientIP_BucketsIPv6By64`.
- Change-password skips the current-password proof only when both the DB flag
  and the session's `fpc` claim are set. A pre-reset session that races an admin
  reset has no claim and must prove the password. The write is a compare-and-swap
  on the verified hash (`AdminRepo.UpdateIfPassword`), so a reset landing during
  bcrypt wins and change-password returns 409. Test:
  `TestAdminRepo_UpdateIfPasswordLosesToReset`.
- Refresh tokens rotate in one Postgres transaction (`TokenRepo.Rotate`). A
  conditional update on `rotated_at IS NULL` lets exactly one concurrent caller win.
  The loser gets the successor token. The claim reads `wedding_id` back, so a
  wedding selected mid-refresh carries to the successor.
- A consumed refresh token returns the same successor for 60 seconds
  (`refreshGraceWindow`). After that it is rejected as replayed. The family is not revoked.
- Expired refresh token rows are removed by the cleanup in the migrate job
  (`backend/cmd/migrate`, `bootstrap.Migrate`). Rows pile up between migrate runs.
- Wedding selection (`POST /api/auth/select-wedding`, body `weddingId` and
  `refreshToken`) scopes only the caller's refresh token. Other sessions of the
  same user keep their scope. A rotated token cannot be rescoped
  (`rotated_at IS NULL`); the call returns 401 and the client refreshes first.

### Rules

- Middleware is fail-closed. A Redis error on the version or blacklist check rejects
  the request with HTTP 503 "service temporarily unavailable".
- Token rejections (bad, expired, revoked, blacklisted, version mismatch, replayed,
  missing row) wrap `services.ErrTokenRejected` and return 401 with a fixed title.
  Any other Redis or DB error returns 503, never 401, so an outage does not log
  staff out. `middleware.WriteAuthError` does the mapping.
- The frontend has one refresh path: `refreshIfNeeded` in
  `frontend/src/lib/api/client.ts`. Only a 401 from refresh clears auth; a 503
  keeps the session. SSE reconnects call it before retrying.
- Tokens live in `sessionStorage` under `weddingdb_session` and are rehydrated when
  `frontend/src/lib/stores/index.ts` loads, so a page reload keeps the session and
  closing the tab ends it. Never `localStorage`: a refresh token there outlives the
  browser. Logout and a rejected refresh (`clearAuth`) remove the key. Test:
  `frontend/src/lib/stores/auth.test.ts`.
- Because the session survives a reload, a page refresh is a supported navigation;
  still prefer `goto`. A duplicated tab copies the stored refresh token, so both
  tabs share one rotation chain; the 60-second `refreshGraceWindow` successor is
  what keeps the second tab signed in.
- Logout is best-effort for the blacklist. A Redis error does not block logout. The
  access token lives until its expiry, at most 15 minutes.
- Revoke returns 500 on a Redis error. The admin retries.
- Self-revoke is rejected with a bad request.
- Blacklisting an expired token is a no-op.
- Deleting a user revokes their sessions, removes the account row and their
  `user_weddings` grants in one transaction, then revokes again. The second revoke
  closes the window where a login between the two calls mints a token at the new
  version. A retry that finds the row already gone revokes again and returns 404.
- Admin actions that end a session (account delete, wedding unassign, role change,
  password reset) and self-service change-password return 503 when revocation
  fails, instead of reporting success while the old session still works. Logout
  stays best-effort. Wedding assignment revokes only when it removes a grant;
  saving an unchanged set keeps every session.
  Test: `TestAssignWeddings_UnchangedGrantsKeepSessions`.
- An admin password reset sets `ForcePasswordChange`. The next change-password call
  skips the current-password proof once, clears the flag, and revokes sessions.
- Access tokens carry the flag as the `fpc` claim, set at mint. While it is set,
  `AuthMiddleware` answers every authenticated route except
  `/api/auth/change-password` with 403 "Password change required". Reset and
  change-password both revoke sessions, so the claim never goes stale. Tests:
  `TestAuthMiddleware_ForcePasswordChangeBlocksOtherRoutes`,
  `TestRegisteredGuestCreate_ForcePasswordAndClientID`.
- Revocation deletes refresh tokens before the token-version bump and again after
  it. A refresh token carries the version it was minted at. A token, or successor,
  older than the current version is deleted and rejected.

### Verify

```sh
cd backend && CGO_ENABLED=1 go test -race -p 1 ./internal/services/ ./internal/handlers/ ./internal/middleware/ ./internal/repository/
```

## Multi-tab and multi-device

Files: `frontend/src/lib/stores/index.ts`, `frontend/src/lib/api/client.ts`,
`frontend/src/lib/offline/**`, `backend/internal/services/auth_service.go`,
`backend/internal/repository/token_repo.go`.

- Each tab reads the shared store. Events from another tab or device arrive over
  SSE and update the same store.
- Signing out empties the guest stores and deletes every `offline_cache_{wid}`:
  the cache holds emails, notes, and angbao amounts. Queued edits stay, they follow
  their owner (invariant 9).
- A guest list fetched for one wedding is seeded under that wedding only. If the
  wedding changed while the request was in flight, the result is dropped, not
  shown and not cached (`seedGuests(list, wid)`).
- One queue drain at a time: `syncQueue` keeps one in-flight promise per
  wedding, so the mount drain, the SSE reconnect, `online` and the manual retry
  join the drain already running instead of replaying the same mutations. Across
  tabs the drain runs under the `offline_sync_{wid}` Web Lock.
- Revocation and refresh rotation apply to every tab through the 401 path in
  `client.ts`. A tab that retries a consumed refresh token gets the successor
  inside the grace window.

### Verify

```sh
cd frontend && npx vitest run
```

## Review rules

- Before handoff, run the verify block for each area you touched.
- Before commit, push, or PR, run the `change-verification` skill, or dispatch it to a subagent.
- Report failures you did not cause as unrelated, with the evidence.
