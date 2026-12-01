# 003. Per-column last-write-wins for guest edits

Status: Accepted. Supersedes the per-field rejection in [001](001-offline-sync.md).

## Context

Offline edits replay after reconnect. Online edits arrive as they happen. Both
write to the same `guest_records` row. Two devices can edit one guest while
apart, for example one sets `pax` and the other sets `notes`.

Today the two paths resolve conflicts differently:

- Offline `Sync` compares the mutation's `clientUpdatedAt` with the row's
  `UpdatedAt` and skips the whole mutation when it is older.
- Online `Update` has no timestamp check, so the last request to reach the
  database wins the whole row.

A whole-row rule drops an unrelated edit when a newer write touches a different
column. Example: one device edits `dietary`, another moves the table a second
later. The row-level rule keeps the table move and discards the dietary edit.

## Decision

Every guest column keeps its own write time. A write changes only the columns
it carries. It wins a column when its time is not older than that column's
stored time. Online and offline writes use this same rule.

- Storage: `guest_records.field_times`, a JSON text map from column group to
  RFC 3339 time, using the same text-JSON pattern as `StringSlice`. Added by
  `AutoMigrate`, no backfill. A column with no entry falls back to `updated_at`,
  so a row that predates the column seeds every group from `updated_at` on its
  first merged write.
- Presence: a write changes only the groups it carries. An absent field keeps
  its stored value, an explicit `null` clears a nullable field, and a sparse
  client payload never touches the rest of the row. Patches built in Go rather
  than decoded carry every group.
- Online writes stamp server time on each column they change, raised to 1ms
  after any stored group time it does not exceed, and move the row's `updated_at`
  forward by at least 1ms at millisecond precision, because clients compare and
  drop an older row at millisecond precision. Offline writes
  stamp `clientUpdatedAt`, clamped when in the future to 1ms after
  `baseUpdatedAt` cut to ms (or server time without one), so a replay keeps its
  time. The client sends `baseUpdatedAt` cut to ms, so the next ms is the first
  instant that beats the write it saw. A clamped create has no base: a retry
  reuses the stored `created_at` and writes nothing. A sync create for an id
  this wedding tombstoned is skipped with reason "deleted", whatever the times,
  same as online `Create`. A clamped update, check-in or check-out without a
  base edits a guest it created offline, so it takes that guest's `created_at`
  too; such a
  check-in writes its note on that tie. A seen `mutationId` is answered from
  `applied_mutations` before the write, so a tie carrying an id writes its
  note; only a legacy client without one guesses from the notes suffix.
  A slow `clientUpdatedAt` that is not past that same 1ms-after-base instant
  is raised to it, because the edit came after the write it saw. A clamped or
  raised time passes server time only when the base is not past the stored
  row's `updated_at`, a time the client could have seen. A larger base caps at
  server time. A base within the stored time caps at 1ms past the newest write
  time stored for the guest, or at server time, whichever is later. That cap
  reads server time, so when it lands below the base instant the replay time is
  not the same on every attempt. Stability there relies on the `mutationId`, and
  a legacy client without one can overwrite a newer edit on retry. A replica
  whose clock runs ahead stores times past this server's clock, and an edit
  made against one of those must still win. A client sending a base past every
  stored time cannot push stored times past server time.
  The clamp sets only the merge time. A check-in stores its arrival as
  `clientUpdatedAt` capped at server time, never the base it was clamped to.
- A retry can run after the device's clock lead has passed, so its time is no
  longer clamped and is later than its first attempt. The server stores each
  written `mutationId` per wedding (`applied_mutations`) in the write's
  transaction and answers a seen id `applied` with the stored row, without
  writing. The time rules above cover clients that send no id.
- Column groups: `name`, `email`, `pax`, `tableId`+`seatNum`, `rsvp`,
  `checkedInAt`, `notes`, `dietary`, `isVip`, `angbaoAmt`, `giftItem`.
  - `tableId` and `seatNum` form one group with one time. A seat only means
    something with its table, so one device's table move never pairs with
    another device's seat.
- A create stamps every group with its operation time.
- Delete stays row-level. A delete applies only when newer than every column
  write on the row. An older delete is skipped and returns the row, so the
  client restores the guest; kept queued, it could never win and would block
  the queue counter forever.
- Online delete stamps its tombstone at server time, raised to 1ms after the
  newest stored group time, so a queued create replay can never predate it.
- Seat overlap and the guest cap are checked on the merged result, not per
  mutation. An offline seat whose table is gone, or that no longer fits it,
  lands the guest unseated with the rest of the write applied: another device
  deleted or shrank the table, and dropping the write would lose the guest.
- Ties count as newer, matching current offline code.
- Check-in on a guest already checked in keeps `checkedInAt`, `rsvp` and
  `notes`. A replay from a device whose clock runs ahead would otherwise win and
  append its note twice. `angbaoAmt` and `giftItem` still merge by this rule.
- A check-in note is appended to the stored notes as a `notes` write. It loses
  like any write when another device wrote `notes` later, and it is dropped
  when the joined notes would pass the notes cap. The check-in still reports
  `applied` because `checkedInAt` won.

## Alternatives

- **Row-level LWW (keep the current rule).** Simplest, but one newer write
  discards unrelated edits on other columns. Rejected: it loses data the
  couple typed.
- **Field-level CRDT.** Overkill for one night and a small door team. Rejected
  in ADR 001 and still rejected.

## Consequences

- `Sync` and `Update` share one merge function. Tests cover that function once.
- A mutation can apply some columns and skip others. Status `skipped` now means
  no column won.
- A sparse online put keeps the fields it omits. Only an explicit `null` clears
  a nullable field.
- Rows that predate the column fall back to `updated_at` until their first merged
  write, which seeds every group with that `updated_at`. After the seed, a sparse
  write moves only the groups it carries.
- A mutation that wins no column returns `serverRecord`, and the client
  reverts. A mutation that wins some columns reports `applied` and does not
  list the columns it lost, so a dropped check-in note goes unreported.
- Behaviour rules live in
  [CODING_STANDARDS.md#offline-sync](../../CODING_STANDARDS.md#offline-sync).
