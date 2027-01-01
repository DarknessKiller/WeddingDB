package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/testutil"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newGuestSyncService(t *testing.T) (*GuestService, *gorm.DB, uuid.UUID) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("sqlite open: %v", err)
	}
	db.Exec(`CREATE TABLE guest_records (
		id TEXT PRIMARY KEY,
		wedding_id TEXT NOT NULL,
		name TEXT NOT NULL,
		name_pinyin TEXT,
		phone TEXT,
		email TEXT,
		pax INTEGER NOT NULL DEFAULT 1,
		table_id TEXT,
		seat_num INTEGER,
		rsvp TEXT DEFAULT 'no_response',
		checked_in_at DATETIME,
		notes TEXT,
		dietary TEXT,
		is_vip INTEGER,
		angbao_amt INTEGER,
		gift_item TEXT,
		field_times TEXT,
		created_at DATETIME,
		updated_at DATETIME
	)`)
	db.Exec(`CREATE TABLE guest_tombstones (
		guest_id TEXT NOT NULL,
		wedding_id TEXT NOT NULL,
		deleted_at DATETIME NOT NULL,
		PRIMARY KEY (guest_id, wedding_id)
	)`)
	db.Exec(`CREATE TABLE applied_mutations (
		wedding_id TEXT NOT NULL,
		mutation_id TEXT NOT NULL,
		applied_at DATETIME NOT NULL,
		PRIMARY KEY (wedding_id, mutation_id)
	)`)
	db.Exec(`CREATE TABLE banquet_tables (
		id TEXT PRIMARY KEY,
		wedding_id TEXT NOT NULL,
		name TEXT NOT NULL,
		capacity INTEGER,
		x REAL NOT NULL DEFAULT 0,
		y REAL NOT NULL DEFAULT 0,
		degree REAL NOT NULL DEFAULT 0,
		is_vip INTEGER,
		created_at DATETIME,
		updated_at DATETIME
	)`)
	guestRepo := repository.NewGuestRepo(db)
	svc := NewGuestService(guestRepo, nil, db)
	wid := uuid.New()
	return svc, db, wid
}

func TestSync_NewestWins(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	// seed server guest with newer time
	seed := &models.GuestRecord{
		ID:        gid,
		WeddingID: wid,
		Name:      "Alice",
		Pax:       1,
		CreatedAt: base.Add(5 * time.Minute),
		UpdatedAt: base.Add(5 * time.Minute),
	}
	// direct create via repo bypass
	db.Create(seed)

	// try update with older client time -> should be skipped
	older := base
	m1 := SyncMutation{
		Op:              SyncOpUpdate,
		GuestID:         gid.String(),
		ClientUpdatedAt: older,
		Payload:         &SyncPayload{Name: "Alice-old", Pax: 1},
	}
	res, err := svc.Sync(ctx, wid, []SyncMutation{m1})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" {
		t.Fatalf("older update should be skipped, got %v", res[0])
	}
	// verify server unchanged
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Name != "Alice" {
		t.Fatalf("name should stay Alice, got %q", g.Name)
	}

	// newer update -> applied
	newer := base.Add(10 * time.Minute)
	m2 := SyncMutation{
		Op:              SyncOpUpdate,
		GuestID:         gid.String(),
		ClientUpdatedAt: newer,
		Payload:         &SyncPayload{Name: "Alice-new", Pax: 2},
	}
	res, err = svc.Sync(ctx, wid, []SyncMutation{m2})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("newer update should be applied, got %v", res[0])
	}
	g, err = svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Name != "Alice-new" || g.Pax != 2 {
		t.Fatalf("expected Alice-new pax2, got %q pax %d", g.Name, g.Pax)
	}
}

func TestSync_Create(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	now := time.Now()
	m := SyncMutation{
		Op:              SyncOpCreate,
		GuestID:         gid.String(),
		ClientUpdatedAt: now,
		Payload:         &SyncPayload{Name: "Bob", Pax: 1},
	}
	res, err := svc.Sync(ctx, wid, []SyncMutation{m})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("create should be applied, got %v", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	if err != nil || g.Name != "Bob" {
		t.Fatalf("get after create failed: %v name %q", err, g.Name)
	}
}

func TestSync_CheckInLWW(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	seed := &models.GuestRecord{
		ID:        gid,
		WeddingID: wid,
		Name:      "Check",
		Pax:       1,
		CreatedAt: base,
		UpdatedAt: base,
	}
	db.Create(seed)
	// first checkin newer
	t1 := base.Add(5 * time.Minute)
	m1 := SyncMutation{Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: t1}
	res, err := svc.Sync(ctx, wid, []SyncMutation{m1})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("checkin should apply")
	}
	// older checkin should be skipped (even though would overwrite checkedInAt)
	older := base.Add(1 * time.Minute)
	m2 := SyncMutation{Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: older}
	res, err = svc.Sync(ctx, wid, []SyncMutation{m2})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" {
		t.Fatalf("older checkin should be skipped")
	}
	// checkout newer should win
	t2 := base.Add(10 * time.Minute)
	m3 := SyncMutation{Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: t2}
	res, err = svc.Sync(ctx, wid, []SyncMutation{m3})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("checkout should apply")
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.CheckedInAt != nil {
		t.Fatalf("should be checked out")
	}
}

// TestSync_CheckInReplayDoesNotDuplicateNotes covers invariant 5: replaying a
// check-in after a checkout must not append its note a second time.
func TestSync_CheckInReplayDoesNotDuplicateNotes(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Replay", Pax: 1, CreatedAt: base, UpdatedAt: base})

	t1 := base.Add(time.Minute)
	var note SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"notes":"no gift"}`), &note))
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: t1, Payload: &note,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("first checkin should apply, got %v", res[0])
	}

	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: base.Add(2 * time.Minute),
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("checkout should apply, got %v", res[0])
	}

	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: t1, Payload: &note,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("replay should report applied, got %v", res[0])
	}

	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.CheckedInAt != nil {
		t.Fatalf("replay must not re-check-in, got %v", g.CheckedInAt)
	}
	if g.Notes != "no gift" {
		t.Fatalf("replay duplicated the note: %q", g.Notes)
	}
}

// TestSync_UnassignViaNullPointer covers presence semantics: an absent tableId
// keeps the stored seat, while an explicit JSON null clears table and seat as
// one group. SeatNum must never survive with a nil TableID.
func TestSync_UnassignViaNullPointer(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	base := time.Now().Add(-10 * time.Minute)

	seedSeated := func(name string) uuid.UUID {
		gid := uuid.New()
		tableID := uuid.New()
		seat := 2
		db.Create(&models.BanquetTable{ID: tableID, WeddingID: wid, Name: "Seat-" + name, Capacity: 8})
		db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: name, Pax: 1, TableID: &tableID, SeatNum: &seat, CreatedAt: base, UpdatedAt: base})
		return gid
	}

	// Absent tableId preserves the seat assignment.
	gid := seedSeated("AbsentTable")
	var present SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"name":"AbsentTable","pax":1}`), &present))
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: base.Add(time.Minute),
		Payload:         &present,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("sparse update should apply, got %v", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.TableID == nil || g.SeatNum == nil {
		t.Fatalf("absent tableId must preserve the seat, got table=%v seat=%v", g.TableID, g.SeatNum)
	}

	// Explicit JSON null clears both.
	var cleared SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"tableId":null,"seatNum":null}`), &cleared))
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: base.Add(2 * time.Minute),
		Payload:         &cleared,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("null tableId update should apply, got %v", res[0])
	}
	g, err = svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.TableID != nil || g.SeatNum != nil {
		t.Fatalf("null tableId should clear table and seat, got table=%v seat=%v", g.TableID, g.SeatNum)
	}

	// A stray seatNum without a tableId must not recreate a seat.
	var stray SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"seatNum":3}`), &stray))
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: base.Add(3 * time.Minute),
		Payload:         &stray,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" {
		t.Fatalf("seat-only patch must win no group, got %v", res[0])
	}
	g, err = svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.TableID != nil || g.SeatNum != nil {
		t.Fatalf("seat must not appear without a table, got table=%v seat=%v", g.TableID, g.SeatNum)
	}
}

// TestSync_PartialUpdatePreservesFields proves a newer edit to one column does
// not discard an older edit to a different column.
func TestSync_PartialUpdatePreservesFields(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Partial", Pax: 1, CreatedAt: base, UpdatedAt: base})

	var dietary, notes SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"dietary":["vegan"]}`), &dietary))
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: base.Add(time.Minute),
		Payload:         &dietary,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("dietary update should apply, got %v", res[0])
	}

	testutil.NoErr(t, json.Unmarshal([]byte(`{"notes":"late note"}`), &notes))
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: base.Add(2 * time.Minute),
		Payload:         &notes,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("notes update should apply, got %v", res[0])
	}

	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Notes != "late note" {
		t.Fatalf("notes = %q, want late note", g.Notes)
	}
	if len(g.Dietary) != 1 || g.Dietary[0] != "vegan" {
		t.Fatalf("older dietary edit must survive, got %v", g.Dietary)
	}
}

// TestSync_TableAndSeatWinTogether proves an older table move cannot half-apply
// its table or its seat.
func TestSync_TableAndSeatWinTogether(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	base := time.Now().Add(-10 * time.Minute)
	newTable := &models.BanquetTable{ID: uuid.New(), WeddingID: wid, Name: "T1", Capacity: 10}
	db.Create(newTable)
	gid := uuid.New()
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "SeatMove", Pax: 1, CreatedAt: base, UpdatedAt: base})

	newer := newTable.ID.String()
	var win SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"tableId":"`+newer+`","seatNum":4}`), &win))
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: base.Add(2 * time.Minute),
		Payload:         &win,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("newer table+seat should apply, got %v", res[0])
	}

	older := uuid.New().String()
	var lose SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"tableId":"`+older+`","seatNum":7}`), &lose))
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: base.Add(time.Minute),
		Payload:         &lose,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" {
		t.Fatalf("older table+seat should be skipped, got %v", res[0])
	}

	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.TableID == nil || *g.TableID != newTable.ID || g.SeatNum == nil || *g.SeatNum != 4 {
		t.Fatalf("stale group must not half-apply: table=%v seat=%v", g.TableID, g.SeatNum)
	}
}

// TestSync_UndoBeatsUnrelatedNewerEdit proves checkout keeps the row checked
// out even when a newer edit touches a different column.
func TestSync_UndoBeatsUnrelatedNewerEdit(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	checkedIn := base
	db.Create(&models.GuestRecord{
		ID: gid, WeddingID: wid, Name: "Undo", Pax: 1,
		CheckedInAt: &checkedIn, CreatedAt: base, UpdatedAt: base,
	})

	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute),
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("checkout should apply, got %v", res[0])
	}

	var notes SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"notes":"newer note"}`), &notes))
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: base.Add(2 * time.Minute),
		Payload:         &notes,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("unrelated edit should apply, got %v", res[0])
	}

	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.CheckedInAt != nil {
		t.Fatalf("unrelated newer edit reverted the checkout: %v", g.CheckedInAt)
	}
	if g.Notes != "newer note" {
		t.Fatalf("notes = %q, want newer note", g.Notes)
	}
}

// TestSync_ZeroClientTimeFails rejects a mutation that carries no timestamp.
func TestSync_ZeroClientTimeFails(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "NoClock", Pax: 1, CreatedAt: time.Now(), UpdatedAt: time.Now()})

	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		Payload: &SyncPayload{Name: "NoClock"},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "failed" || res[0].Reason != "clientUpdatedAt required" {
		t.Fatalf("zero client time should fail with the required reason, got %v", res[0])
	}
}

// TestUpdatePatch_PreservesAbsentFields proves a sparse online PUT keeps every
// field the client did not send.
func TestUpdatePatch_PreservesAbsentFields(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	table := &models.BanquetTable{ID: uuid.New(), WeddingID: wid, Name: "T1", Capacity: 10}
	db.Create(table)
	gid := uuid.New()
	seat := 2
	db.Create(&models.GuestRecord{
		ID: gid, WeddingID: wid, Name: "Sparse", Email: "keep@example.com", Pax: 1,
		TableID: &table.ID, SeatNum: &seat, Notes: "keep note", Dietary: []string{"fish"}, IsVip: true,
	})

	var patch GuestPatch
	testutil.NoErr(t, json.Unmarshal([]byte(`{"pax":3}`), &patch))
	merged, err := svc.UpdatePatch(ctx, gid, wid, &patch)
	testutil.NoErr(t, err)
	if merged.Pax != 3 {
		t.Fatalf("pax = %d, want 3", merged.Pax)
	}
	if merged.Notes != "keep note" || merged.Email != "keep@example.com" || !merged.IsVip {
		t.Fatalf("absent fields were not preserved: %+v", merged)
	}
	if merged.TableID == nil || *merged.TableID != table.ID || merged.SeatNum == nil || *merged.SeatNum != seat {
		t.Fatalf("seat was not preserved: table=%v seat=%v", merged.TableID, merged.SeatNum)
	}
	if len(merged.Dietary) != 1 || merged.Dietary[0] != "fish" {
		t.Fatalf("dietary = %v, want fish", merged.Dietary)
	}
}

// TestSync_DeleteLosesLWW_Skipped covers invariant 4: a delete older than a
// column write is skipped with the server row, so the client restores the guest
// and drops the delete instead of retrying a write that can never win.
func TestSync_DeleteLosesLWW_Skipped(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Doomed", Pax: 1, CreatedAt: base, UpdatedAt: base})

	// Older delete loses LWW -> skipped with the surviving row
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpDelete, GuestID: gid.String(), ClientUpdatedAt: base.Add(-time.Minute),
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" || res[0].ServerRecord == nil || res[0].ServerRecord.ID != gid {
		t.Fatalf("losing delete should be skipped with serverRecord, got %+v", res[0])
	}
	if _, err := svc.Get(ctx, gid, wid); err != nil {
		t.Fatalf("guest should still exist after losing delete: %v", err)
	}

	// Equal timestamps win the tie-break: the delete applies
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpDelete, GuestID: gid.String(), ClientUpdatedAt: base,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("equal-timestamp delete should apply, got %v", res[0])
	}
	if _, err := svc.Get(ctx, gid, wid); err == nil {
		t.Fatal("guest should be deleted after winning delete")
	}
}

// TestSync_FutureClockClamped covers fix 3a: an op timestamped in the future
// is clamped to server time so a skewed client cannot win every future LWW.
func TestSync_FutureClockClamped(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Skewy", Pax: 1, CreatedAt: base, UpdatedAt: base})

	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: time.Now().Add(time.Hour),
		Payload:         &SyncPayload{Name: "Skewy-new", Pax: 1},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("future-dated update should still apply, got %v", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.UpdatedAt.After(time.Now()) {
		t.Fatalf("record UpdatedAt must be clamped to server time, got %v", g.UpdatedAt)
	}
	if g.FieldTimes[groupName].After(time.Now()) {
		t.Fatalf("stored field time must be the clamped time, got %v", g.FieldTimes[groupName])
	}
}

// TestSync_WriteError_Failed covers fix 1: a repo write failure must surface
// as "failed" so the client keeps (and retries) the mutation instead of
// dequeuing an op that never landed.
func TestSync_WriteError_Failed(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	base := time.Now().Add(-10 * time.Minute)
	// Same guest id already exists in a different wedding: the sync for wid
	// sees "not found" but the insert then collides on the primary key.
	otherWid := uuid.New()
	collideID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	db.Create(&models.GuestRecord{ID: collideID, WeddingID: otherWid, Name: "Collision", Pax: 1, CreatedAt: base, UpdatedAt: base})

	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCreate, GuestID: collideID.String(),
		ClientUpdatedAt: base.Add(time.Minute),
		Payload:         &SyncPayload{Name: "Collision", Pax: 1},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "failed" {
		t.Fatalf("write error should report failed, got %v", res[0])
	}
	if res[0].Reason == "" {
		t.Fatal("failed result should carry a reason")
	}
}

func TestSyncDatabaseErrorIsGeneric(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	testutil.NoErr(t, db.Exec("DROP TABLE guest_records").Error)
	results, err := svc.Sync(context.Background(), wid, []SyncMutation{
		{Op: SyncOpCreate, GuestID: uuid.NewString(), ClientUpdatedAt: time.Now(), Payload: &SyncPayload{Name: "Test"}},
		{Op: "unknown", GuestID: uuid.NewString(), ClientUpdatedAt: time.Now()},
	})
	testutil.NoErr(t, err)
	if results[0].Status != "failed" || results[0].Reason != "Internal error" || results[1].Status != "skipped" {
		t.Fatalf("results = %+v", results)
	}
}

// TestSync_TableSeatValidation covers fix 4: sync seat assignment validates
// the table (scoped to the wedding) and capacity instead of blindly writing.
func TestSync_TableSeatValidation(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	base := time.Now().Add(-10 * time.Minute)
	table := &models.BanquetTable{ID: uuid.New(), WeddingID: wid, Name: "T1", Capacity: 4}
	db.Create(table)
	missing := uuid.New()

	seed := func(name string) uuid.UUID {
		gid := uuid.New()
		db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: name, Pax: 1, CreatedAt: base, UpdatedAt: base})
		return gid
	}
	tID := table.ID.String()
	missingID := missing.String()

	// Valid assignment applies
	gid := seed("ValidSeat")
	seat := 3
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute),
		Payload: &SyncPayload{Name: "ValidSeat", Pax: 1, TableID: &tID, SeatNum: &seat},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("valid seat assign should apply, got %v", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.TableID == nil || *g.TableID != table.ID || g.SeatNum == nil || *g.SeatNum != 3 {
		t.Fatalf("expected table+seat assigned, got table=%v seat=%v", g.TableID, g.SeatNum)
	}

	// A table that is gone, or a seat that no longer fits, never writes the
	// seat: the guest lands unseated and the rest of the write applies.
	angbao := 200
	bigSeat := 5
	unseated := func(name string, gid uuid.UUID, res []SyncResult) {
		t.Helper()
		if res[0].Status != "applied" {
			t.Fatalf("%s: want applied unseated, got %+v", name, res[0])
		}
		g, err := svc.Get(ctx, gid, wid)
		testutil.NoErr(t, err)
		if g.TableID != nil || g.SeatNum != nil {
			t.Fatalf("%s: seat written: table=%v seat=%v", name, g.TableID, g.SeatNum)
		}
		if g.AngbaoAmt == nil || *g.AngbaoAmt != angbao {
			t.Fatalf("%s: angbao lost: %v", name, g.AngbaoAmt)
		}
	}
	for _, tc := range []struct {
		name  string
		table *string
		seat  *int
	}{{"GhostTable", &missingID, &seat}, {"TooDeep", &tID, &bigSeat}} {
		gid = seed(tc.name)
		res, err = svc.Sync(ctx, wid, []SyncMutation{{
			Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute),
			Payload: &SyncPayload{Name: tc.name, Pax: 1, TableID: tc.table, SeatNum: tc.seat, AngbaoAmt: &angbao},
		}})
		testutil.NoErr(t, err)
		unseated("update "+tc.name, gid, res)

		gid = uuid.New()
		res, err = svc.Sync(ctx, wid, []SyncMutation{{
			Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute),
			Payload: &SyncPayload{Name: "Fresh" + tc.name, Pax: 1, TableID: tc.table, SeatNum: tc.seat, AngbaoAmt: &angbao},
		}})
		testutil.NoErr(t, err)
		unseated("create "+tc.name, gid, res)
	}
}

// TestBulkCreate_RollsBackOnError covers fix 5: a bad row mid-batch must roll
// back the whole transaction so no partial import survives a retry.
func TestBulkCreate_RollsBackOnError(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	table := &models.BanquetTable{ID: uuid.New(), WeddingID: wid, Name: "T1", Capacity: 2}
	db.Create(table)
	missing := uuid.New()

	// First guest is fine, second references a missing table -> whole batch rolls back.
	seat := 1
	batch := []models.GuestRecord{
		{ID: uuid.New(), WeddingID: wid, Name: "Ok", Pax: 1},
		{ID: uuid.New(), WeddingID: wid, Name: "Bad", Pax: 1, TableID: &missing, SeatNum: &seat},
	}
	count, err := svc.BulkCreate(ctx, batch)
	if err == nil {
		t.Fatal("expected error from batch with missing table")
	}
	if count != 0 {
		t.Fatalf("rolled-back batch should report 0 created, got %d", count)
	}
	var total int64
	db.Model(&models.GuestRecord{}).Where("wedding_id = ?", wid).Count(&total)
	if total != 0 {
		t.Fatalf("rolled-back batch must leave no rows, got %d", total)
	}

	// A clean batch still commits fully.
	clean := []models.GuestRecord{
		{ID: uuid.New(), WeddingID: wid, Name: "A", Pax: 1},
		{ID: uuid.New(), WeddingID: wid, Name: "B", Pax: 1},
	}
	count, err = svc.BulkCreate(ctx, clean)
	if err != nil || count != 2 {
		t.Fatalf("clean batch should create 2, got %d err %v", count, err)
	}
}

func TestCreate_RejectsOversizedParty(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	_, err := svc.Create(context.Background(), &models.GuestRecord{
		ID: uuid.New(), WeddingID: wid, Name: "Big", Pax: MaxGuestPartySize + 1,
	})
	if err == nil {
		t.Fatal("expected oversized party size to be rejected")
	}
}

// Offline sync invariant 7: a negative angbao amount fails online and offline.
func TestSync_NegativeAngbaoRejected(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Gift", Pax: 1, CreatedAt: base, UpdatedAt: base})

	var patch SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"angbaoAmt":-5}`), &patch))
	if _, err := svc.UpdatePatch(ctx, gid, wid, &patch); !errors.Is(err, ErrGuestPatchInvalid) {
		t.Fatalf("online err = %v, want ErrGuestPatchInvalid", err)
	}
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute), Payload: &patch,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "failed" {
		t.Fatalf("offline result = %+v, want failed", res[0])
	}
}

// TestSync_ArrivalAndUndoFollowTime covers invariant 3: a check-in and its undo
// are ordinary timed writes on their own columns. A newer undo wins, an older
// one loses, and neither touches a column it does not carry.
func TestSync_ArrivalAndUndoFollowTime(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{
		ID: gid, WeddingID: wid, Name: "Arrival", Pax: 1, RSVP: "pending", Notes: "keep",
		CreatedAt: base, UpdatedAt: base,
	})

	arrive := base.Add(2 * time.Minute)
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: arrive,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("check-in should apply, got %v", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.CheckedInAt == nil || g.CheckedInAt.Sub(arrive).Abs() > time.Second {
		t.Fatalf("checkedInAt = %v, want the check-in time %v", g.CheckedInAt, arrive)
	}
	if g.RSVP != "confirmed" {
		t.Fatalf("rsvp = %q, want confirmed", g.RSVP)
	}
	if g.Notes != "keep" {
		t.Fatalf("check-in changed notes: %q", g.Notes)
	}

	// An undo older than the arrival loses and leaves the check-in in place.
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute),
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" {
		t.Fatalf("older check-out should be skipped, got %v", res[0])
	}
	g, err = svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.CheckedInAt == nil {
		t.Fatal("older check-out reverted the check-in")
	}

	// A newer undo wins.
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: base.Add(3 * time.Minute),
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("newer check-out should apply, got %v", res[0])
	}
	g, err = svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.CheckedInAt != nil {
		t.Fatalf("checkedInAt = %v, want nil after the undo", g.CheckedInAt)
	}
	if g.Notes != "keep" {
		t.Fatalf("undo changed notes: %q", g.Notes)
	}
}

// TestSync_CheckInReplayWhileCheckedInIsSkipped covers a replay whose device
// clock runs ahead: it looks newer than the stored check-in, yet the guest is
// already in, so it must not append the note again or move the arrival time.
// A check-in after an undo still applies.
func TestSync_CheckInReplayWhileCheckedInIsSkipped(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	testutil.NoErr(t, db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Ahead", Pax: 1, CreatedAt: base, UpdatedAt: base}).Error)
	var note SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"notes":"no gift"}`), &note))
	checkIn := func(at time.Time) SyncResult {
		res, err := svc.Sync(ctx, wid, []SyncMutation{{Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: at, Payload: &note}})
		testutil.NoErr(t, err)
		return res[0]
	}

	arrive := base.Add(time.Minute)
	if r := checkIn(arrive); r.Status != "applied" {
		t.Fatalf("first check-in = %+v, want applied", r)
	}
	r := checkIn(base.Add(2 * time.Minute))
	if r.Status != "skipped" || r.ServerRecord == nil {
		t.Fatalf("replay = %+v, want skipped with serverRecord", r)
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Notes != "no gift" || g.CheckedInAt == nil || !g.CheckedInAt.Equal(arrive) {
		t.Fatalf("after replay notes %q checkedInAt %v, want one note and %v", g.Notes, g.CheckedInAt, arrive)
	}

	// A later check-in carrying angbao still merges it, without a second note.
	var withAngbao SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"notes":"no gift","angbaoAmt":88}`), &withAngbao))
	res, err := svc.Sync(ctx, wid, []SyncMutation{{Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: base.Add(150 * time.Second), Payload: &withAngbao}})
	testutil.NoErr(t, err)
	g, err = svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if res[0].Status != "applied" || g.AngbaoAmt == nil || *g.AngbaoAmt != 88 || g.Notes != "no gift" || !g.CheckedInAt.Equal(arrive) {
		t.Fatalf("angbao on checked-in guest = %+v, angbao %v notes %q checkedInAt %v", res[0], g.AngbaoAmt, g.Notes, g.CheckedInAt)
	}

	res, err = svc.Sync(ctx, wid, []SyncMutation{{Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: base.Add(3 * time.Minute)}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("undo = %+v, want applied", res[0])
	}
	if r := checkIn(base.Add(4 * time.Minute)); r.Status != "applied" {
		t.Fatalf("check-in after undo = %+v, want applied", r)
	}
}

// TestSync_ReplayOfAppliedBatchIsApplied covers invariant 5: a batch that
// already applied answers "applied" for every mutation and changes nothing,
// notes included.
func TestSync_ReplayOfAppliedBatchIsApplied(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{
		ID: gid, WeddingID: wid, Name: "Replay", Pax: 1, Notes: "keep",
		CreatedAt: base, UpdatedAt: base,
	})

	var notes, dietary SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"notes":"no gift"}`), &notes))
	testutil.NoErr(t, json.Unmarshal([]byte(`{"dietary":["vegan"]}`), &dietary))
	batch := []SyncMutation{
		{Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute), Payload: &notes},
		{Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: base.Add(2 * time.Minute), Payload: &dietary},
	}
	first, err := svc.Sync(ctx, wid, batch)
	testutil.NoErr(t, err)
	for i, r := range first {
		if r.Status != "applied" {
			t.Fatalf("first run mutation %d = %+v, want applied", i, r)
		}
	}
	before, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)

	replay, err := svc.Sync(ctx, wid, batch)
	testutil.NoErr(t, err)
	for i, r := range replay {
		if r.Status != "applied" {
			t.Fatalf("replay mutation %d = %+v, want applied", i, r)
		}
	}

	after, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if after.Notes != "no gift" {
		t.Fatalf("replay changed notes: %q", after.Notes)
	}
	if len(after.Dietary) != 1 || after.Dietary[0] != "vegan" {
		t.Fatalf("replay changed dietary: %v", after.Dietary)
	}
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("replay moved updatedAt from %v to %v", before.UpdatedAt, after.UpdatedAt)
	}
	if !after.FieldTimes[groupNotes].Equal(before.FieldTimes[groupNotes]) {
		t.Fatalf("replay moved the notes write time from %v to %v", before.FieldTimes[groupNotes], after.FieldTimes[groupNotes])
	}
}

// TestSync_CheckOutReplayIsApplied covers invariant 5 for the undo op:
// replaying an applied check-out answers "applied" and leaves the row as the
// checkout left it.
func TestSync_CheckOutReplayIsApplied(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	checkedIn := base.Add(time.Minute)
	db.Create(&models.GuestRecord{
		ID: gid, WeddingID: wid, Name: "Undo", Pax: 1, Notes: "arrived",
		CheckedInAt: &checkedIn, CreatedAt: base, UpdatedAt: checkedIn,
	})

	undo := time.Time(base.Add(2 * time.Minute))
	m := SyncMutation{Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: undo}
	res, err := svc.Sync(ctx, wid, []SyncMutation{m})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("check-out should apply, got %v", res[0])
	}

	res, err = svc.Sync(ctx, wid, []SyncMutation{m})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("replayed check-out should report applied, got %v", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.CheckedInAt != nil {
		t.Fatalf("replay re-checked-in the guest: %v", g.CheckedInAt)
	}
	if g.Notes != "arrived" {
		t.Fatalf("replay changed notes: %q", g.Notes)
	}
}

// TestSync_UpdateValidatesLikeOnline covers invariant 7: a value the online API
// refuses fails the mutation without retry and leaves the row alone.
func TestSync_UpdateValidatesLikeOnline(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{
		ID: gid, WeddingID: wid, Name: "Validated", Pax: 1, RSVP: "pending",
		CreatedAt: base, UpdatedAt: base,
	})

	for _, body := range []string{`{"pax":0}`, `{"rsvp":"maybe"}`, `{"name":""}`, `{"name":"   "}`, `{"email":"not-an-email"}`, `{"email":"Tan <tan@x.io>"}`} {
		var patch SyncPayload
		testutil.NoErr(t, json.Unmarshal([]byte(body), &patch))
		if _, err := svc.UpdatePatch(ctx, gid, wid, &patch); !errors.Is(err, ErrGuestPatchInvalid) {
			t.Fatalf("online %s err = %v, want ErrGuestPatchInvalid", body, err)
		}
		res, err := svc.Sync(ctx, wid, []SyncMutation{{
			Op: SyncOpUpdate, GuestID: gid.String(),
			ClientUpdatedAt: base.Add(time.Minute), Payload: &patch,
		}})
		testutil.NoErr(t, err)
		if res[0].Status != "failed" || res[0].Retryable == nil || *res[0].Retryable {
			t.Fatalf("offline %s = %+v, want failed without retry", body, res[0])
		}
	}

	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Name != "Validated" || g.Pax != 1 || g.RSVP != "pending" {
		t.Fatalf("rejected writes changed the row: %+v", g)
	}
}

// TestSync_TableUnassignLosesToTableDelete proves the table delete stamps the
// tableId group: a queued seat move older than the delete must be skipped
// instead of re-seating the guest on a table that no longer exists.
func TestSync_TableUnassignLosesToTableDelete(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	tableID := uuid.New()
	seat := 3
	testutil.NoErr(t, db.Create(&models.BanquetTable{ID: tableID, WeddingID: wid, Name: "T1", Capacity: 8}).Error)
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	testutil.NoErr(t, db.Create(&models.GuestRecord{
		ID: gid, WeddingID: wid, Name: "Seated", Pax: 1,
		TableID: &tableID, SeatNum: &seat, CreatedAt: base, UpdatedAt: base,
		// A row written through the merge already carries its group times.
		FieldTimes: models.FieldTimes{groupTableID: base, groupPax: base, groupName: base},
	}).Error)

	queued := time.Now().Add(-10 * time.Second)
	testutil.NoErr(t, NewTableService(repository.NewTableRepo(db), nil, db).Delete(ctx, tableID, wid))

	moved := tableID.String()
	var move SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"tableId":"`+moved+`","seatNum":4}`), &move))
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: queued, Payload: &move,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" {
		t.Fatalf("queued move older than the table delete = %+v, want skipped", res[0])
	}
	if res[0].ServerRecord == nil || res[0].ServerRecord.TableID != nil || res[0].ServerRecord.SeatNum != nil {
		t.Fatalf("skipped record must be the unassigned row, got %+v", res[0].ServerRecord)
	}

	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.TableID != nil || g.SeatNum != nil {
		t.Fatalf("guest was re-seated on a deleted table: table=%v seat=%v", g.TableID, g.SeatNum)
	}
	if g.FieldTimes[groupTableID].Before(queued) {
		t.Fatalf("table delete left the tableId write time at %v, before the queued move %v", g.FieldTimes[groupTableID], queued)
	}
}

// TestCreate_StampsEveryFieldGroup covers the create rule in the LWW standard:
// a row created outside sync must carry its own time for every group.
func TestCreate_StampsEveryFieldGroup(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	g := &models.GuestRecord{ID: uuid.New(), WeddingID: wid, Name: "Alice", Pax: 1}
	_, err := svc.Create(ctx, g)
	testutil.NoErr(t, err)
	stored, err := svc.Get(ctx, g.ID, wid)
	testutil.NoErr(t, err)
	if len(stored.FieldTimes) != len(guestGroups()) {
		t.Fatalf("field_times = %v, want %d groups", stored.FieldTimes, len(guestGroups()))
	}
	for _, key := range guestGroups() {
		if stored.FieldTimes[key].IsZero() {
			t.Fatalf("field_times[%s] is zero, want the create time", key)
		}
	}
}

// TestBulkCreate_StampsEveryFieldGroup covers the import path of the create
// rule: every bulk-created row carries its own time per group.
func TestBulkCreate_StampsEveryFieldGroup(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	g := models.GuestRecord{ID: uuid.New(), WeddingID: wid, Name: "Bulk", Pax: 1}
	_, err := svc.BulkCreate(ctx, []models.GuestRecord{g})
	testutil.NoErr(t, err)
	stored, err := svc.Get(ctx, g.ID, wid)
	testutil.NoErr(t, err)
	if len(stored.FieldTimes) != len(guestGroups()) {
		t.Fatalf("field_times = %v, want %d groups", stored.FieldTimes, len(guestGroups()))
	}
	for _, key := range guestGroups() {
		if stored.FieldTimes[key].IsZero() {
			t.Fatalf("field_times[%s] is zero, want the create time", key)
		}
	}
}

// TestSync_CreateRetryOfExistingGuestMerges pins the create path's in-transaction
// existence check: a retried offline create for a stored guest must merge, not
// fail on the primary key.
func TestSync_CreateRetryOfExistingGuestMerges(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	base := time.Now().Add(-10 * time.Minute)
	gid := uuid.New()
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Old", Pax: 1, RSVP: "no_response", CreatedAt: base, UpdatedAt: base})

	var patch SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"name":"New"}`), &patch))
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute),
		Payload: &patch,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" || res[0].ServerRecord == nil || res[0].ServerRecord.Name != "New" {
		t.Fatalf("retried create = %+v, want applied with merged name", res[0])
	}
}

// TestSyncErrorRetryable_TransientConflicts pins that a full guest cap, a full
// table or a taken seat stays queued: each can clear while the edit waits offline.
func TestSyncErrorRetryable_TransientConflicts(t *testing.T) {
	if !errors.Is(ErrTableFull, ErrSeatRange) {
		t.Fatal("ErrTableFull must wrap ErrSeatRange for the HTTP mapping")
	}
	for _, err := range []error{ErrGuestCapExceeded, ErrSeatOverlap, ErrTableFull} {
		if !syncErrorRetryable(err) {
			t.Fatalf("%v must be retryable", err)
		}
	}
	for _, err := range []error{ErrGuestPatchInvalid, ErrInvalidGuestPax, ErrSeatRange, ErrGuestIDTaken, ErrTableNotFound} {
		if syncErrorRetryable(err) {
			t.Fatalf("%v must not be retryable", err)
		}
	}
}

// TestSync_CreateIDOwnedByOtherWeddingFailsWithoutRetry mirrors the online 409:
// a create whose id another wedding owns can never succeed, so the client drops it.
func TestSync_CreateIDOwnedByOtherWeddingFailsWithoutRetry(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	other := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: other, Name: "Theirs", Pax: 1, CreatedAt: base, UpdatedAt: base})

	var patch SyncPayload
	testutil.NoErr(t, json.Unmarshal([]byte(`{"name":"Mine","pax":1}`), &patch))
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute), Payload: &patch,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "failed" || res[0].Retryable == nil || *res[0].Retryable {
		t.Fatalf("taken id = %+v, want failed without retry", res[0])
	}
	g, err := svc.Get(ctx, gid, other)
	testutil.NoErr(t, err)
	if g.Name != "Theirs" {
		t.Fatalf("other wedding's guest changed: %+v", g)
	}
}

// A create whose response was lost replays after another device deleted the
// guest. The newer delete must win (invariants 4 and 5): no resurrection.
func TestSync_ReplayedCreateAfterDeleteIsSkipped(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	create := SyncMutation{
		Op:              SyncOpCreate,
		GuestID:         gid.String(),
		ClientUpdatedAt: time.Now().Add(-time.Minute),
		Payload:         &SyncPayload{Name: "Ghost", Pax: 1},
	}
	res, err := svc.Sync(ctx, wid, []SyncMutation{create})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("first create = %+v, want applied", res[0])
	}
	testutil.NoErr(t, svc.Delete(ctx, gid, wid))

	res, err = svc.Sync(ctx, wid, []SyncMutation{create})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" || res[0].Reason != "deleted" {
		t.Fatalf("replayed create = %+v, want skipped/deleted", res[0])
	}
	if _, err := svc.Get(ctx, gid, wid); err == nil {
		t.Fatal("replayed create brought the deleted guest back")
	}
}

// An edit queued behind a create that failed retryably reaches the server
// before its guest exists. It must stay queued, not be dropped as skipped.
func TestSync_EditOfNotYetCreatedGuestStaysQueued(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	at := time.Now().Add(-time.Minute)
	checkin := SyncMutation{Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: at}

	res, err := svc.Sync(ctx, wid, []SyncMutation{checkin})
	testutil.NoErr(t, err)
	if res[0].Status != "failed" || res[0].Retryable != nil {
		t.Fatalf("checkin before create = %+v, want retryable failed", res[0])
	}
	res, err = svc.Sync(ctx, wid, []SyncMutation{
		{Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: at.Add(-time.Second), Payload: &SyncPayload{Name: "Late", Pax: 1}},
		checkin,
	})
	testutil.NoErr(t, err)
	if res[1].Status != "applied" {
		t.Fatalf("checkin after create = %+v, want applied", res[1])
	}
}

// A delete that reaches the server before its guest's create must tombstone
// the id, so the later create cannot bring the guest back.
func TestSync_DeleteBeforeCreateBlocksCreate(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	at := time.Now().Add(-time.Minute)

	res, err := svc.Sync(ctx, wid, []SyncMutation{
		{Op: SyncOpDelete, GuestID: gid.String(), ClientUpdatedAt: at},
		{Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: at.Add(-time.Second), Payload: &SyncPayload{Name: "Ghost", Pax: 1}},
		{Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: at.Add(-time.Second)},
	})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("delete = %+v, want applied", res[0])
	}
	if res[1].Status != "skipped" || res[1].Reason != "deleted" {
		t.Fatalf("create = %+v, want skipped/deleted", res[1])
	}
	if res[2].Status != "skipped" || res[2].Reason != "deleted" {
		t.Fatalf("checkin = %+v, want skipped/deleted", res[2])
	}
	if _, err := svc.Get(ctx, gid, wid); err == nil {
		t.Fatal("create resurrected a deleted guest")
	}
}

// A check-in note that would push notes past the cap is dropped; the check-in
// and its angbao still apply.
func TestSync_CheckInNoteOverflowKeepsAngbao(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	full := strings.Repeat("n", MaxNotesLen)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Full", Pax: 1, Notes: full, CreatedAt: base, UpdatedAt: base})

	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute),
		Payload: &SyncPayload{Notes: "late note", AngbaoAmt: new(100)},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("checkin = %+v, want applied", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.CheckedInAt == nil || g.AngbaoAmt == nil || *g.AngbaoAmt != 100 || g.Notes != full {
		t.Fatalf("guest = checkedIn %v angbao %v notesLen %d", g.CheckedInAt, g.AngbaoAmt, len(g.Notes))
	}
}

// Online check-in drops a note that would push notes past the cap, like sync,
// so the guest is still checked in.
func TestCheckIn_NoteOverflowStillChecksIn(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	existing := strings.Repeat("n", MaxNotesLen-10)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Long", Pax: 1, Notes: existing, CreatedAt: time.Now(), UpdatedAt: time.Now()})

	g, err := svc.CheckIn(ctx, gid, wid, strings.Repeat("x", 20))
	testutil.NoErr(t, err)
	if g.CheckedInAt == nil || g.Notes != existing {
		t.Fatalf("guest = checkedIn %v notesLen %d", g.CheckedInAt, len(g.Notes))
	}
}

// A future-dated mutation replayed after a newer edit must not win again
// (invariant 5): its clamped time is the same on every attempt.
func TestSync_FutureClockReplayIsNoOp(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Skewy", Pax: 1, CreatedAt: base, UpdatedAt: base})
	skewed := SyncMutation{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: time.Now().Add(time.Hour), BaseUpdatedAt: &base,
		Payload: &SyncPayload{Name: "FromSkewed", Pax: 1},
	}
	res, err := svc.Sync(ctx, wid, []SyncMutation{skewed})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("first attempt = %+v, want applied", res[0])
	}
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: time.Now(),
		Payload: &SyncPayload{Name: "Newer", Pax: 1},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("newer edit = %+v, want applied", res[0])
	}
	if _, err = svc.Sync(ctx, wid, []SyncMutation{skewed}); err != nil {
		t.Fatal(err)
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Name != "Newer" {
		t.Fatalf("replay overwrote newer edit: name %q", g.Name)
	}
}

// A fast-clock check-in clamps its merge time to just after an old base, but
// the arrival it stores is the server time it reached, not that base.
func TestSync_FutureClockCheckInStoresArrivalNotBase(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-48 * time.Hour)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Door", Pax: 1, CreatedAt: base, UpdatedAt: base})
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCheckIn, GuestID: gid.String(),
		ClientUpdatedAt: time.Now().Add(time.Minute), BaseUpdatedAt: &base,
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("check-in = %+v, want applied", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.CheckedInAt == nil || time.Since(*g.CheckedInAt).Abs() > 5*time.Second {
		t.Fatalf("checkedInAt = %v, want close to server now", g.CheckedInAt)
	}
}

// The client sends baseUpdatedAt cut to ms (toISOString), so a future-clock
// edit or delete clamped near it must still beat the sub-ms write it saw.
func TestSync_FutureClockClampBeatsMsCutBase(t *testing.T) {
	stored := time.Now().Add(-10 * time.Minute).Truncate(time.Millisecond).Add(500 * time.Microsecond)
	base := stored.Truncate(time.Millisecond)
	for _, op := range []SyncOp{SyncOpUpdate, SyncOpDelete} {
		t.Run(string(op), func(t *testing.T) {
			svc, db, wid := newGuestSyncService(t)
			ctx := context.Background()
			gid := uuid.New()
			db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Seen", Pax: 1, CreatedAt: stored, UpdatedAt: stored,
				FieldTimes: models.FieldTimes{groupName: stored}})
			res, err := svc.Sync(ctx, wid, []SyncMutation{{
				Op: op, GuestID: gid.String(),
				ClientUpdatedAt: time.Now().Add(time.Hour), BaseUpdatedAt: &base,
				Payload: &SyncPayload{Name: "Edited", Pax: 1},
			}})
			testutil.NoErr(t, err)
			if res[0].Status != "applied" {
				t.Fatalf("%s = %+v, want applied", op, res[0])
			}
		})
	}
}

// A future-clock create (no base) whose response was lost must not overwrite
// a later online edit when retried: the clamp moves with server time.
func TestSync_FutureClockCreateRetryKeepsLaterEdit(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	create := SyncMutation{
		Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: time.Now().Add(time.Hour),
		Payload: &SyncPayload{Name: "Offline", Pax: 1},
	}
	res, err := svc.Sync(ctx, wid, []SyncMutation{create})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("create = %+v, want applied", res[0])
	}
	_, err = svc.UpdatePatch(ctx, gid, wid, &GuestPatch{Name: "Online", Pax: 1})
	testutil.NoErr(t, err)
	res, err = svc.Sync(ctx, wid, []SyncMutation{create})
	testutil.NoErr(t, err)
	if res[0].Status == "failed" {
		t.Fatalf("retry = %+v, want applied or skipped", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Name != "Online" {
		t.Fatalf("create retry overwrote later edit: name %q", g.Name)
	}
}

// A future-clock create retried after the guest was deleted must not bring it back.
func TestSync_FutureClockCreateRetryAfterDeleteSkipped(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	create := SyncMutation{
		Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: time.Now().Add(time.Hour),
		Payload: &SyncPayload{Name: "Offline", Pax: 1},
	}
	res, err := svc.Sync(ctx, wid, []SyncMutation{create})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("create = %+v, want applied", res[0])
	}
	testutil.NoErr(t, svc.Delete(ctx, gid, wid))
	res, err = svc.Sync(ctx, wid, []SyncMutation{create})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" || res[0].Reason != "deleted" {
		t.Fatalf("retry = %+v, want skipped deleted", res[0])
	}
	if _, err := svc.Get(ctx, gid, wid); err == nil {
		t.Fatal("create retry resurrected a deleted guest")
	}
}

// A future-clock edit of a guest with no server stamp has no base either. Its
// retry after a lost response must not take a later time than the first attempt.
func TestSync_FutureClockBaselessEditRetryKeepsLaterEdit(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	future := time.Now().Add(time.Hour)
	batch := []SyncMutation{
		{Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: future, Payload: &SyncPayload{Name: "Offline", Pax: 1}},
		{Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: future, Payload: &SyncPayload{Name: "Edited", Pax: 1}},
		{Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: future},
		{Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: future},
	}
	res, err := svc.Sync(ctx, wid, batch)
	testutil.NoErr(t, err)
	for i, r := range res {
		if r.Status != "applied" {
			t.Fatalf("first attempt %s = %+v, want applied", batch[i].Op, r)
		}
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Name != "Edited" || g.CheckedInAt != nil {
		t.Fatalf("first attempt: name %q checkedInAt %v", g.Name, g.CheckedInAt)
	}
	_, err = svc.UpdatePatch(ctx, gid, wid, &GuestPatch{Name: "Online", Pax: 1})
	testutil.NoErr(t, err)
	_, err = svc.CheckIn(ctx, gid, wid, "")
	testutil.NoErr(t, err)
	res, err = svc.Sync(ctx, wid, batch)
	testutil.NoErr(t, err)
	for i, r := range res {
		if r.Status == "failed" {
			t.Fatalf("retry %s = %+v, want applied or skipped", batch[i].Op, r)
		}
	}
	g, err = svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Name != "Online" || g.CheckedInAt == nil {
		t.Fatalf("retry overwrote later edits: name %q checkedInAt %v", g.Name, g.CheckedInAt)
	}
}

// A clamped batch retried after the device's lead has passed is no longer
// clamped. Its mutation ids, not its times, must make the retry a no-op, or it
// beats the edits other devices made in between (invariant 5).
func TestSync_RetryAfterClockLeadPassedIsNoOp(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	future := time.Now().Add(300 * time.Millisecond)
	batch := []SyncMutation{
		{MutationID: "c1", Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: future, Payload: &SyncPayload{Name: "Offline", Pax: 1}},
		{MutationID: "k1", Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: future, Payload: &SyncPayload{Notes: "brought hamper"}},
	}
	res, err := svc.Sync(ctx, wid, batch)
	testutil.NoErr(t, err)
	for i, r := range res {
		if r.Status != "applied" {
			t.Fatalf("first attempt %s = %+v, want applied", batch[i].Op, r)
		}
	}
	_, err = svc.UpdatePatch(ctx, gid, wid, &GuestPatch{Name: "Online", Pax: 1})
	testutil.NoErr(t, err)
	testutil.NoErr(t, svc.CheckOut(ctx, gid, wid))
	before, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	time.Sleep(time.Until(future) + 10*time.Millisecond)
	res, err = svc.Sync(ctx, wid, batch)
	testutil.NoErr(t, err)
	for i, r := range res {
		if r.Status != "applied" {
			t.Fatalf("retry %s = %+v, want applied", batch[i].Op, r)
		}
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Name != "Online" || g.CheckedInAt != nil || g.Notes != before.Notes {
		t.Fatalf("retry overwrote later edits: name %q checkedInAt %v notes %q", g.Name, g.CheckedInAt, g.Notes)
	}
}

// A future-clock base-less check-in ties its own create's time and must still
// write its note, once, when its batch is retried after a lost response.
func TestSync_FutureClockBaselessCheckInKeepsNote(t *testing.T) {
	future := time.Now().Add(time.Hour)
	for _, checkOut := range []bool{false, true} {
		t.Run(map[bool]string{false: "checked in", true: "checked out"}[checkOut], func(t *testing.T) {
			svc, _, wid := newGuestSyncService(t)
			ctx := context.Background()
			gid := uuid.New()
			batch := []SyncMutation{
				{Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: future, Payload: &SyncPayload{Name: "Walk-in", Pax: 1}},
				{Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: future, Payload: &SyncPayload{Notes: "brought hamper"}},
			}
			if checkOut {
				batch = append(batch, SyncMutation{Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: future})
			}
			for attempt := range 2 {
				res, err := svc.Sync(ctx, wid, batch)
				testutil.NoErr(t, err)
				if attempt == 0 && res[1].Status != "applied" {
					t.Fatalf("checkin = %+v, want applied", res[1])
				}
				g, err := svc.Get(ctx, gid, wid)
				testutil.NoErr(t, err)
				if g.Notes != "brought hamper" || (g.CheckedInAt == nil) != checkOut {
					t.Fatalf("attempt %d: notes %q checkedInAt %v", attempt, g.Notes, g.CheckedInAt)
				}
			}
		})
	}
}

// A base-less check-in from a device whose clock runs ahead ties its own
// create's time, so a note that was already the end of the stored notes looked
// like a replay and was dropped. A mutation id makes the replay exact, so the
// note is appended, once, and the retry does not append it again.
func TestSync_FutureClockBaselessCheckInKeepsSuffixNote(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	future := time.Now().Add(time.Hour)
	batch := []SyncMutation{
		{MutationID: "c1", Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: future,
			Payload: &SyncPayload{Name: "Walk-in", Pax: 1, Notes: "no shellfish\nbrought hamper"}},
		{MutationID: "k1", Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: future,
			Payload: &SyncPayload{Notes: "brought hamper"}},
	}
	const want = "no shellfish\nbrought hamper\nbrought hamper"
	for attempt := range 2 {
		res, err := svc.Sync(ctx, wid, batch)
		testutil.NoErr(t, err)
		if res[1].Status != "applied" {
			t.Fatalf("attempt %d checkin = %+v, want applied", attempt, res[1])
		}
		g, err := svc.Get(ctx, gid, wid)
		testutil.NoErr(t, err)
		if g.Notes != want || g.CheckedInAt == nil {
			t.Fatalf("attempt %d: notes %q checkedInAt %v", attempt, g.Notes, g.CheckedInAt)
		}
	}
}

// A legacy client sends no mutation id, so a tie can only be read from the
// notes: a note the stored notes already end with is treated as a replay and
// not appended again, on the first attempt or after a check-out.
func TestSync_FutureClockLegacyCheckInTieKeepsNoteOnce(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	future := time.Now().Add(time.Hour)
	checkin := SyncMutation{Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: future,
		Payload: &SyncPayload{Notes: "brought hamper"}}
	batch := []SyncMutation{
		{Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: future,
			Payload: &SyncPayload{Name: "Walk-in", Pax: 1, Notes: "no shellfish\nbrought hamper"}},
		checkin,
	}
	notes := func() string {
		g, err := svc.Get(ctx, gid, wid)
		testutil.NoErr(t, err)
		return g.Notes
	}
	const want = "no shellfish\nbrought hamper"
	for attempt := range 2 {
		_, err := svc.Sync(ctx, wid, batch)
		testutil.NoErr(t, err)
		if got := notes(); got != want {
			t.Fatalf("attempt %d: notes %q, want the note once", attempt, got)
		}
	}
	// Checked out again, the replay reaches the note path with the check-in at a
	// tie and must still not append its note.
	res, err := svc.Sync(ctx, wid, []SyncMutation{{Op: SyncOpCheckOut, GuestID: gid.String(), ClientUpdatedAt: future}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("checkout = %+v, want applied", res[0])
	}
	res, err = svc.Sync(ctx, wid, []SyncMutation{checkin})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("replay = %+v, want applied", res[0])
	}
	if got := notes(); got != want {
		t.Fatalf("replay: notes %q, want the note once", got)
	}
}

// A device whose clock runs ahead sends the same base for every queued op, so
// all three clamp to one instant. The check-out stamps checkedInAt at that
// instant, so the next check-in ties it. The mutation id rules out a replay, so
// the tie writes its note instead of reporting applied without it.
func TestSync_FutureClockTiedCheckInKeepsNote(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	base := time.Now().Add(-10 * time.Minute).Truncate(time.Millisecond)
	future := time.Now().Add(time.Hour)
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Skewy", Pax: 1, CreatedAt: base, UpdatedAt: base})
	mut := func(id string, op SyncOp, notes string) SyncMutation {
		m := SyncMutation{MutationID: id, Op: op, GuestID: gid.String(), ClientUpdatedAt: future, BaseUpdatedAt: &base}
		if notes != "" {
			m.Payload = &SyncPayload{Notes: notes}
		}
		return m
	}
	res, err := svc.Sync(ctx, wid, []SyncMutation{
		mut("k1", SyncOpCheckIn, "first"),
		mut("k2", SyncOpCheckOut, ""),
		mut("k3", SyncOpCheckIn, "second"),
	})
	testutil.NoErr(t, err)
	for i, r := range res {
		if r.Status != "applied" {
			t.Fatalf("op %d = %+v, want applied", i, r)
		}
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Notes != "first\nsecond" || g.CheckedInAt == nil {
		t.Fatalf("notes %q checkedInAt %v, want both notes once", g.Notes, g.CheckedInAt)
	}
}

// A slow-clock edit made after the device saw a server write must beat that
// write: its base proves it came later.
func TestSync_SlowClockEditBeatsSeenBase(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	stored := time.Now().Add(-time.Minute).Truncate(time.Microsecond)
	base := stored.Truncate(time.Millisecond)
	angbao := 100
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Seen", Pax: 1, AngbaoAmt: &angbao,
		CreatedAt: stored, UpdatedAt: stored, FieldTimes: models.FieldTimes{groupAngbaoAmt: stored}})
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: stored.Add(-3 * time.Minute), BaseUpdatedAt: &base,
		Payload: &SyncPayload{Name: "Seen", Pax: 1, AngbaoAmt: new(200)},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("update = %+v, want applied", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.AngbaoAmt == nil || *g.AngbaoAmt != 200 {
		t.Fatalf("angbao = %v, want 200", g.AngbaoAmt)
	}
}

// A slow-clock edit made after the device saw a server write must beat that
// write even when the write came from a replica whose clock runs ahead of this
// one: the raise caps at the stored time the server issued, not at now.
func TestSync_SlowClockEditBeatsFutureStoredTime(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	stored := time.Now().Add(2 * time.Minute).Truncate(time.Millisecond)
	base := stored
	angbao := 100
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Seen", Pax: 1, AngbaoAmt: &angbao,
		CreatedAt: stored.Add(-time.Hour), UpdatedAt: stored, FieldTimes: models.FieldTimes{groupAngbaoAmt: stored}})
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: stored.Add(-time.Hour), BaseUpdatedAt: &base,
		Payload: &SyncPayload{Name: "Seen", Pax: 1, AngbaoAmt: new(200)},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("update = %+v, want applied", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.AngbaoAmt == nil || *g.AngbaoAmt != 200 {
		t.Fatalf("angbao = %v, want 200", g.AngbaoAmt)
	}
}

// The fast-clock twin: a device ahead of this server saw a time a faster replica
// stored. Its clamp must still beat that stored time, not stop at server now.
func TestSync_FastClockEditBeatsFutureStoredTime(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	stored := time.Now().Add(2 * time.Minute).Truncate(time.Millisecond)
	base := stored
	angbao := 100
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Seen", Pax: 1, AngbaoAmt: &angbao,
		CreatedAt: stored.Add(-time.Hour), UpdatedAt: stored, FieldTimes: models.FieldTimes{groupAngbaoAmt: stored}})
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: stored.Add(time.Minute), BaseUpdatedAt: &base,
		Payload: &SyncPayload{Name: "Seen", Pax: 1, AngbaoAmt: new(200)},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("update = %+v, want applied", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.AngbaoAmt == nil || *g.AngbaoAmt != 200 {
		t.Fatalf("angbao = %v, want 200", g.AngbaoAmt)
	}
}

// A base far beyond anything stored is still client-supplied, so the raise caps
// at the newest stored write, not at the base.
func TestSync_SlowClockRaiseCappedAtStoredTime(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	stored := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	base := time.Now().Add(time.Hour)
	angbao := 100
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Seen", Pax: 1, AngbaoAmt: &angbao,
		CreatedAt: stored, UpdatedAt: stored, FieldTimes: models.FieldTimes{groupAngbaoAmt: stored}})
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(),
		ClientUpdatedAt: stored.Add(-time.Hour), BaseUpdatedAt: &base,
		Payload: &SyncPayload{Name: "Seen", Pax: 1, AngbaoAmt: new(200)},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("update = %+v, want applied", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if got := g.FieldTimes[groupAngbaoAmt]; !got.Before(base) {
		t.Fatalf("angbao time = %v, want capped below the client base %v", got, base)
	}
}

// Two import rows with one client id are a bad request, not "ID in use".
func TestBulkCreate_DuplicateIDRejected(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	id := uuid.New()
	_, err := svc.BulkCreate(context.Background(), []models.GuestRecord{
		{ID: id, WeddingID: wid, Name: "A", Pax: 1},
		{ID: id, WeddingID: wid, Name: "B", Pax: 1},
	})
	if !errors.Is(err, ErrGuestPatchInvalid) {
		t.Fatalf("err = %v, want ErrGuestPatchInvalid", err)
	}
}

// A delete for an id tombstoned in another wedding must leave that wedding's
// tombstone as it was: each wedding keeps its own delete time. The delete
// records its own tombstone beside it.
func TestSync_DeleteOfForeignIDLeavesTombstone(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid, other := uuid.New(), uuid.New()
	at := time.Now().Add(-time.Hour).UTC()
	testutil.NoErr(t, db.Create(&models.GuestTombstone{GuestID: gid, WeddingID: other, DeletedAt: at}).Error)

	res, err := svc.Sync(ctx, wid, []SyncMutation{{Op: SyncOpDelete, GuestID: gid.String(), ClientUpdatedAt: time.Now().Add(-time.Minute)}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("delete = %+v, want applied", res[0])
	}
	var theirs models.GuestTombstone
	testutil.NoErr(t, db.Take(&theirs, "guest_id = ? AND wedding_id = ?", gid, other).Error)
	if !theirs.DeletedAt.Equal(at) {
		t.Fatalf("other wedding's tombstone deleted_at = %v, want %v", theirs.DeletedAt, at)
	}
	var ours models.GuestTombstone
	testutil.NoErr(t, db.Take(&ours, "guest_id = ? AND wedding_id = ?", gid, wid).Error)
}

// A guest update carrying text Postgres cannot store fails without retry, or the
// offline queue would replay it forever on a 22021 write error.
func TestSync_RejectsUndecodableText(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	g := seedGuest(t, svc, wid, "Nul")

	res, err := svc.Sync(context.Background(), wid, []SyncMutation{{
		Op:              SyncOpUpdate,
		GuestID:         g.ID.String(),
		ClientUpdatedAt: time.Now().Add(time.Minute),
		Payload:         &SyncPayload{Notes: "late\x00arrival"},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "failed" || res[0].Retryable == nil || *res[0].Retryable {
		t.Fatalf("NUL notes update = %+v, want failed with retryable false", res[0])
	}
	var stored models.GuestRecord
	testutil.NoErr(t, db.First(&stored, "id = ?", g.ID).Error)
	if stored.Notes != "" {
		t.Fatalf("notes = %q, want the refused write to leave it empty", stored.Notes)
	}
}

// A mutation id Postgres cannot store (NUL, invalid UTF-8) or that is not a
// plain ASCII token inside maxMutationIDLen fails the mutation non-retryably.
// Left unchecked, the seen lookup raises SQLSTATE 22021 and the mutation stays
// retryably queued forever (Offline sync invariant 8).
func TestSync_RejectsInvalidMutationID(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	g := seedGuest(t, svc, wid, "Base")
	at := time.Now().Add(time.Minute)
	for _, id := range []string{"a\x00b", "bad\xffutf8", "café", strings.Repeat("x", maxMutationIDLen+1)} {
		res, err := svc.Sync(context.Background(), wid, []SyncMutation{{
			MutationID: id, Op: SyncOpUpdate, GuestID: g.ID.String(), ClientUpdatedAt: at,
			Payload: &SyncPayload{Name: "Renamed", Pax: 1},
		}})
		testutil.NoErr(t, err)
		if res[0].Status != "failed" || res[0].Retryable == nil || *res[0].Retryable {
			t.Fatalf("mutationId %q = %+v, want failed without retry", id, res[0])
		}
	}
	stored, err := svc.Get(context.Background(), g.ID, wid)
	testutil.NoErr(t, err)
	if stored.Name != "Base" {
		t.Fatalf("refused mutations changed the row: name %q", stored.Name)
	}
	var applied int64
	testutil.NoErr(t, db.Model(&models.AppliedMutation{}).Where("wedding_id = ?", wid).Count(&applied).Error)
	if applied != 0 {
		t.Fatalf("applied_mutations rows = %d, want 0", applied)
	}
}

// An online write carrying an X-Mutation-Id the database cannot store or that
// is not a plain ASCII token under maxMutationIDLen is refused and rolled back
// instead of silently skipping the id or failing as a 500.
func TestOnlineWrite_RejectsInvalidMutationID(t *testing.T) {
	svc, _, wid := newGuestSyncService(t)
	ctx := context.Background()
	g := seedGuest(t, svc, wid, "Base")
	long := strings.Repeat("x", maxMutationIDLen+1)

	if _, err := svc.UpdatePatch(ctx, g.ID, wid, &GuestPatch{Name: "Renamed", Pax: 1}, "a\x00b"); !errors.Is(err, ErrGuestPatchInvalid) {
		t.Fatalf("NUL mutation id err = %v, want ErrGuestPatchInvalid", err)
	}
	if _, err := svc.UpdatePatch(ctx, g.ID, wid, &GuestPatch{Name: "Renamed", Pax: 1}, "bad\xffutf8"); !errors.Is(err, ErrGuestPatchInvalid) {
		t.Fatalf("non-UTF-8 mutation id err = %v, want ErrGuestPatchInvalid", err)
	}
	if _, err := svc.UpdatePatch(ctx, g.ID, wid, &GuestPatch{Name: "Renamed", Pax: 1}, "café"); !errors.Is(err, ErrGuestPatchInvalid) {
		t.Fatalf("non-ASCII mutation id err = %v, want ErrGuestPatchInvalid", err)
	}
	if _, err := svc.UpdatePatch(ctx, g.ID, wid, &GuestPatch{Name: "Renamed", Pax: 1}, long); !errors.As(err, new(FieldLenError)) {
		t.Fatalf("oversized mutation id err = %v, want FieldLenError", err)
	}

	gid := uuid.New()
	if _, err := svc.Create(ctx, &models.GuestRecord{ID: gid, WeddingID: wid, Name: "Nul", Pax: 1, RSVP: "no_response"}, "a\x00b"); !errors.Is(err, ErrGuestPatchInvalid) {
		t.Fatalf("create with NUL mutation id err = %v, want ErrGuestPatchInvalid", err)
	}

	stored, err := svc.Get(ctx, g.ID, wid)
	testutil.NoErr(t, err)
	if stored.Name != "Base" {
		t.Fatalf("refused online writes changed the row: name %q", stored.Name)
	}
	if _, err := svc.Get(ctx, gid, wid); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("create with invalid mutation id was stored: err = %v", err)
	}
}

// Offline sync invariant 7: a seatNum below 1 is refused by the online API, so
// sync fails it without retry instead of dropping the seat as a stale table and
// landing the guest unseated (TestSync_TableSeatValidation's stale-table case
// stays the exception).
func TestSync_ZeroSeatFailsLikeOnline(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	base := time.Now().Add(-10 * time.Minute)
	table := &models.BanquetTable{ID: uuid.New(), WeddingID: wid, Name: "T1", Capacity: 4}
	testutil.NoErr(t, db.Create(table).Error)
	tID := table.ID.String()
	zero := 0
	seat := 3

	gid := uuid.New()
	testutil.NoErr(t, db.Create(&models.GuestRecord{
		ID: gid, WeddingID: wid, Name: "Seated", Pax: 1, TableID: &table.ID, SeatNum: &seat,
		CreatedAt: base, UpdatedAt: base,
	}).Error)
	if _, err := svc.UpdatePatch(ctx, gid, wid, &GuestPatch{
		TableID: &tID, SeatNum: &zero, set: map[string]bool{"tableId": true, "seatNum": true},
	}); !errors.Is(err, ErrGuestPatchInvalid) {
		t.Fatalf("online zero seat err = %v, want ErrGuestPatchInvalid", err)
	}
	if err := svc.AssignSeat(ctx, gid, wid, table.ID, 0); !errors.Is(err, ErrGuestPatchInvalid) {
		t.Fatalf("online AssignSeat(0) err = %v, want ErrGuestPatchInvalid", err)
	}

	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: base.Add(time.Minute),
		Payload: &SyncPayload{Name: "Seated", Pax: 1, TableID: &tID, SeatNum: &zero},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "failed" || res[0].Retryable == nil || *res[0].Retryable {
		t.Fatalf("sync zero seat update = %+v, want failed without retry", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.TableID == nil || *g.TableID != table.ID || g.SeatNum == nil || *g.SeatNum != seat {
		t.Fatalf("refused update moved the seat: table=%v seat=%v", g.TableID, g.SeatNum)
	}

	fresh := uuid.New()
	res, err = svc.Sync(ctx, wid, []SyncMutation{{
		Op: SyncOpCreate, GuestID: fresh.String(), ClientUpdatedAt: base.Add(time.Minute),
		Payload: &SyncPayload{Name: "Fresh", Pax: 1, TableID: &tID, SeatNum: &zero},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "failed" || res[0].Retryable == nil || *res[0].Retryable {
		t.Fatalf("sync zero seat create = %+v, want failed without retry", res[0])
	}
	if _, err := svc.Get(ctx, fresh, wid); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("refused create stored a guest: err = %v", err)
	}
}

// An overlapping delivery of the same mutation merges in both requests, because
// the seen check reads outside the write transaction. The second markApplied
// must be a no-op, not a 23505 that rolls back a write the server applied
// (Offline sync invariant 5).
func TestMarkApplied_DuplicateIsIdempotent(t *testing.T) {
	_, db, wid := newGuestSyncService(t)
	for range 2 {
		if err := db.Transaction(func(tx *gorm.DB) error {
			return markApplied(tx, wid, "mutation-1")
		}); err != nil {
			t.Fatalf("markApplied: %v", err)
		}
	}
	var n int64
	testutil.NoErr(t, db.Model(&models.AppliedMutation{}).
		Where("wedding_id = ? AND mutation_id = ?", wid, "mutation-1").Count(&n).Error)
	if n != 1 {
		t.Fatalf("applied_mutations rows = %d, want 1", n)
	}
}

// An online write carries the id its queued replay will use, and records it with
// the write. The replay is then answered from applied_mutations instead of
// landing again: a device whose clock runs ahead would otherwise re-apply the
// write after its lead passed and revert an edit another device made meanwhile.
func TestOnlineWrite_MutationIDMakesQueuedReplayNoOp(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	// The device's clock is an hour ahead; the queue drains after its lead passed.
	ahead := time.Now().Add(time.Hour)

	t.Run("create", func(t *testing.T) {
		gid := uuid.New()
		// The POST landed; only its response was lost.
		_, err := svc.Create(ctx, &models.GuestRecord{ID: gid, WeddingID: wid, Name: "Mine", Pax: 1, RSVP: "no_response"}, "c1")
		testutil.NoErr(t, err)
		// Another device renames the guest before the queue drains.
		_, err = svc.UpdatePatch(ctx, gid, wid, &GuestPatch{Name: "Theirs", Pax: 1})
		testutil.NoErr(t, err)

		res, err := svc.Sync(ctx, wid, []SyncMutation{{
			MutationID: "c1", Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: ahead,
			Payload: &SyncPayload{Name: "Mine", Pax: 1},
		}})
		testutil.NoErr(t, err)
		if res[0].Status != "applied" {
			t.Fatalf("replay of a landed create = %+v, want applied", res[0])
		}
		g, err := svc.Get(ctx, gid, wid)
		testutil.NoErr(t, err)
		if g.Name != "Theirs" {
			t.Fatalf("replay of a landed create reverted the rename: name %q, want %q", g.Name, "Theirs")
		}
	})

	// The clock lead has passed by the time this queue drains: the replay is no
	// longer clamped, so its pre-attempt time beats the edit another device made
	// in between. Only the recorded id keeps it a no-op.
	t.Run("update", func(t *testing.T) {
		old := time.Now().Add(-2 * time.Hour)
		// seedEdit writes a guest as another device left it: name Theirs, written
		// 5 minutes after the online write at old. Seeded directly because the
		// test cannot wait out the hours before the fast device's queue drains.
		seedEdit := func(t *testing.T, name string) uuid.UUID {
			t.Helper()
			gid := uuid.New()
			times := make(models.FieldTimes, len(guestGroups()))
			for _, key := range guestGroups() {
				times[key] = old
			}
			testutil.NoErr(t, db.Create(&models.GuestRecord{
				ID: gid, WeddingID: wid, Name: name, Pax: 1, RSVP: "no_response",
				CreatedAt: old, UpdatedAt: old.Add(5 * time.Minute), FieldTimes: times,
			}).Error)
			return gid
		}

		gid := seedEdit(t, "Mine")
		// The PUT landed with its mutation id; only its response was lost.
		_, err := svc.UpdatePatch(ctx, gid, wid, &GuestPatch{Name: "Mine", Pax: 1}, "u1")
		testutil.NoErr(t, err)
		// Another device renames the guest before the queue drains.
		testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("id = ?", gid).Update("name", "Theirs").Error)

		replay := []SyncMutation{{
			MutationID: "u1", Op: SyncOpUpdate, GuestID: gid.String(), ClientUpdatedAt: old.Add(30 * time.Minute),
			Payload: &SyncPayload{Name: "Mine", Pax: 1},
		}}
		res, err := svc.Sync(ctx, wid, replay)
		testutil.NoErr(t, err)
		if res[0].Status != "applied" {
			t.Fatalf("replay of a landed update = %+v, want applied", res[0])
		}
		g, err := svc.Get(ctx, gid, wid)
		testutil.NoErr(t, err)
		if g.Name != "Theirs" {
			t.Fatalf("replay of a landed update reverted the rename: name %q, want %q", g.Name, "Theirs")
		}

		// Control: the same replay without the recorded id does revert the
		// rename, so the assertion above is not vacuous.
		control := seedEdit(t, "Mine")
		testutil.NoErr(t, db.Model(&models.GuestRecord{}).Where("id = ?", control).Update("name", "Theirs").Error)
		replay[0].MutationID, replay[0].GuestID = "", control.String()
		res, err = svc.Sync(ctx, wid, replay)
		testutil.NoErr(t, err)
		g, err = svc.Get(ctx, control, wid)
		testutil.NoErr(t, err)
		if res[0].Status != "applied" || g.Name != "Mine" {
			t.Fatalf("control replay = %+v, name %q; want applied and the unsaved rename", res[0], g.Name)
		}
	})

	t.Run("checkin", func(t *testing.T) {
		gid := uuid.New()
		_, err := svc.Create(ctx, &models.GuestRecord{ID: gid, WeddingID: wid, Name: "Mine", Pax: 1, RSVP: "no_response"})
		testutil.NoErr(t, err)
		// The check-in landed with its note; only its response was lost.
		_, err = svc.CheckIn(ctx, gid, wid, "brought hamper", "k1")
		testutil.NoErr(t, err)
		before, err := svc.Get(ctx, gid, wid)
		testutil.NoErr(t, err)

		res, err := svc.Sync(ctx, wid, []SyncMutation{{
			MutationID: "k1", Op: SyncOpCheckIn, GuestID: gid.String(), ClientUpdatedAt: ahead,
			Payload: &SyncPayload{Notes: "brought hamper"},
		}})
		testutil.NoErr(t, err)
		if res[0].Status != "applied" {
			t.Fatalf("replay of a landed check-in = %+v, want applied", res[0])
		}
		g, err := svc.Get(ctx, gid, wid)
		testutil.NoErr(t, err)
		if g.Notes != before.Notes || g.CheckedInAt == nil || !g.CheckedInAt.Equal(*before.CheckedInAt) {
			t.Fatalf("replay of a landed check-in changed the row: notes %q arrival %v", g.Notes, g.CheckedInAt)
		}
	})
}

// A sync create that finds its guest already stored merges at the row's
// created_at: the create already happened, so its payload cannot postdate the
// edits made since, whatever the device's clock says.
func TestSync_CreateOfStoredGuestMergesAtCreatedAt(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	stored := time.Now().Add(-10 * time.Minute)
	// A row written through the create path: created_at, then its group times
	// stamped a moment after.
	times := make(models.FieldTimes, len(guestGroups()))
	for _, key := range guestGroups() {
		times[key] = stored.Add(time.Minute)
	}
	testutil.NoErr(t, db.Create(&models.GuestRecord{
		ID: gid, WeddingID: wid, Name: "Theirs", Pax: 1,
		CreatedAt: stored, UpdatedAt: stored.Add(time.Minute), FieldTimes: times,
	}).Error)

	// A slow device replays the create whose response it lost, five minutes
	// after the row was written and before now, so nothing is clamped.
	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		MutationID: "c2", Op: SyncOpCreate, GuestID: gid.String(), ClientUpdatedAt: stored.Add(5 * time.Minute),
		Payload: &SyncPayload{Name: "Mine", Pax: 1},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" {
		t.Fatalf("replayed create = %+v, want skipped", res[0])
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if g.Name != "Theirs" {
		t.Fatalf("replayed create reverted the later edit: name %q, want %q", g.Name, "Theirs")
	}
}

// A check-in or check-out that wins no group still records its id: the queued
// replay of that same online write must not land later at a skewed time.
func TestOnlineCheckInOut_NoWinPathRecordsMutationID(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	// Every group's write time is in the future, so both writes win nothing.
	future := func(gid uuid.UUID) {
		t.Helper()
		times := make(models.FieldTimes, len(guestGroups()))
		for _, key := range guestGroups() {
			times[key] = time.Now().Add(time.Hour)
		}
		testutil.NoErr(t, db.Create(&models.GuestRecord{
			ID: gid, WeddingID: wid, Name: "Alice", Pax: 1, RSVP: "no_response",
			CreatedAt: time.Now(), UpdatedAt: time.Now(), FieldTimes: times,
		}).Error)
	}
	applied := func(t *testing.T, mutationID string) {
		t.Helper()
		var n int64
		testutil.NoErr(t, db.Model(&models.AppliedMutation{}).
			Where("wedding_id = ? AND mutation_id = ?", wid, mutationID).Count(&n).Error)
		if n != 1 {
			t.Fatalf("applied_mutations rows for %s = %d, want 1", mutationID, n)
		}
	}

	checkIn := uuid.New()
	future(checkIn)
	_, err := svc.CheckIn(ctx, checkIn, wid, "", "k1")
	testutil.NoErr(t, err)
	applied(t, "k1")

	checkOut := uuid.New()
	future(checkOut)
	testutil.NoErr(t, svc.CheckOut(ctx, checkOut, wid, "o1"))
	applied(t, "o1")
}

// A replayed offline create of an id tombstoned under another wedding is
// applied here: the tombstone is that wedding's, and the id is a random UUID,
// so it never collides with an honest client's.
func TestSync_CreateAfterForeignTombstoneSucceeds(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid, other := uuid.New(), uuid.New()
	tombstoneElsewhere(t, svc, other, gid)

	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op:              SyncOpCreate,
		GuestID:         gid.String(),
		ClientUpdatedAt: time.Now().UTC(),
		Payload:         &SyncPayload{Name: "A", Pax: 1},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "applied" {
		t.Fatalf("create = %+v, want applied", res[0])
	}
	if _, err := svc.Get(ctx, gid, wid); err != nil {
		t.Fatalf("guest missing after create: %v", err)
	}
	var ts models.GuestTombstone
	testutil.NoErr(t, db.Take(&ts, "guest_id = ?", gid).Error)
	if ts.WeddingID != other {
		t.Fatalf("tombstone moved to wedding %s, want %s", ts.WeddingID, other)
	}
}

// tombstoneElsewhere records wedding other's sync delete of an id it has no
// guest for: the tombstone that used to block another wedding's create.
func tombstoneElsewhere(t *testing.T, svc *GuestService, other, id uuid.UUID) {
	t.Helper()
	res, err := svc.Sync(t.Context(), other, []SyncMutation{{Op: SyncOpDelete, GuestID: id.String(), ClientUpdatedAt: time.Now()}})
	testutil.NoErr(t, err)
	if len(res) != 1 || res[0].Status != "applied" {
		t.Fatalf("tombstone delete = %v, want one applied result", res)
	}
}

// A sync create must match online Create: any tombstone this wedding owns on
// the id skips the create, even when the create's time is later.
func TestSync_CreateAfterOwnTombstoneIsSkipped(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	at := time.Now().Add(-time.Hour)
	testutil.NoErr(t, db.Create(&models.GuestTombstone{GuestID: gid, WeddingID: wid, DeletedAt: at}).Error)

	res, err := svc.Sync(ctx, wid, []SyncMutation{{
		Op:              SyncOpCreate,
		GuestID:         gid.String(),
		ClientUpdatedAt: at.Add(time.Minute),
		Payload:         &SyncPayload{Name: "Ghost", Pax: 1},
	}})
	testutil.NoErr(t, err)
	if res[0].Status != "skipped" || res[0].Reason != "deleted" {
		t.Fatalf("create = %+v, want skipped/deleted", res[0])
	}
	if _, err := svc.Get(ctx, gid, wid); err == nil {
		t.Fatal("create resurrected a guest the tombstone blocks")
	}
}

// A base far in the future is a time the client could not have seen, so the
// raise caps at now. Repeated writes cannot push the stored times ahead.
func TestSync_FutureBaseDoesNotMoveStoredTimesPastNow(t *testing.T) {
	svc, db, wid := newGuestSyncService(t)
	ctx := context.Background()
	gid := uuid.New()
	stored := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	base := time.Now().Add(24 * time.Hour)
	angbao := 100
	db.Create(&models.GuestRecord{ID: gid, WeddingID: wid, Name: "Seen", Pax: 1, AngbaoAmt: &angbao,
		CreatedAt: stored, UpdatedAt: stored, FieldTimes: models.FieldTimes{groupAngbaoAmt: stored}})

	for i := range 200 {
		res, err := svc.Sync(ctx, wid, []SyncMutation{{
			Op:              SyncOpUpdate,
			GuestID:         gid.String(),
			ClientUpdatedAt: stored.Add(-time.Hour),
			BaseUpdatedAt:   &base,
			Payload:         &SyncPayload{AngbaoAmt: new(200 + i), Name: "Seen", Pax: 1},
		}})
		testutil.NoErr(t, err)
		if res[0].Status != "applied" {
			t.Fatalf("write %d = %+v, want applied", i, res[0])
		}
	}
	g, err := svc.Get(ctx, gid, wid)
	testutil.NoErr(t, err)
	if newest := newestWriteTime(g); newest.After(time.Now()) {
		t.Fatalf("newest stored write = %v, want not past now", newest)
	}
}
