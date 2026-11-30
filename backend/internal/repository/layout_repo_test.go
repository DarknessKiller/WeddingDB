package repository

import (
	"context"
	"errors"
	"testing"

	"weddingdb/internal/models"
	"weddingdb/internal/testutil"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// testLayoutElementsCap mirrors services.MaxLayoutElements; repository cannot
// import services (services imports repository).
const testLayoutElementsCap = 200

// layoutDB is a sqlite layout store: one wedding row and an empty element table.
func layoutDB(t *testing.T) (*gorm.DB, uuid.UUID) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE wedding_events (
		id TEXT PRIMARY KEY, name TEXT, hall_width INTEGER, hall_height INTEGER, updated_at DATETIME)`).Error)
	testutil.NoErr(t, db.Exec(`CREATE TABLE hall_elements (
		id TEXT PRIMARY KEY, wedding_id TEXT, type TEXT, x REAL, y REAL, degree REAL,
		width REAL, height REAL, name TEXT, color TEXT, text_color TEXT, stroke_color TEXT,
		opacity REAL, z_index INTEGER, created_at DATETIME, updated_at DATETIME)`).Error)
	sqlDB, err := db.DB()
	testutil.NoErr(t, err)
	sqlDB.SetMaxOpenConns(1)
	wid := uuid.New()
	testutil.NoErr(t, db.Exec(`INSERT INTO wedding_events (id, name, hall_width, hall_height) VALUES (?, 'W', 860, 1000)`, wid.String()).Error)
	return db, wid
}

// The layout save reconciles inside its transaction: a stored element missing
// from the payload is deleted, a new one is created and an existing one updated
// in one write.
func TestLayoutRepo_SaveLayoutReplacesElementSet(t *testing.T) {
	db, wid := layoutDB(t)
	ctx := context.Background()

	keep := models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "stage", Width: 10, Height: 10}
	drop := models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "tv", Width: 10, Height: 10}
	testutil.NoErr(t, db.Create(&keep).Error)
	testutil.NoErr(t, db.Create(&drop).Error)

	updated := keep
	updated.X = 42
	incoming := []models.HallElement{
		updated,
		{WeddingID: wid, Type: "box", X: 10, Y: 10, Width: 20, Height: 20},
	}
	testutil.NoErr(t, NewLayoutRepo(db).SaveLayout(ctx, wid, 1000, 1200, nil, incoming, nil, testLayoutElementsCap))

	var stored []models.HallElement
	testutil.NoErr(t, db.Where("wedding_id = ?", wid).Order("type").Find(&stored).Error)
	if len(stored) != 2 {
		t.Fatalf("elements = %+v, want stage and box", stored)
	}
	var stage *models.HallElement
	for i := range stored {
		if stored[i].ID == keep.ID {
			stage = &stored[i]
		}
	}
	if stage == nil || stage.X != 42 {
		t.Fatalf("stage = %+v, want X updated to 42", stage)
	}

	var w models.WeddingEvent
	testutil.NoErr(t, db.Model(&models.WeddingEvent{}).Select("hall_width", "hall_height").Where("id = ?", wid).Scan(&w).Error)
	if w.HallWidth != 1000 || w.HallHeight != 1200 {
		t.Fatalf("hall = %dx%d, want 1000x1200", w.HallWidth, w.HallHeight)
	}
}

// A baseline keeps a stored element the editor never saw: another device added
// it after the editor opened, so the full replace must not delete it.
func TestLayoutRepo_SaveLayoutKeepsUnknownElement(t *testing.T) {
	db, wid := layoutDB(t)
	ctx := context.Background()

	kept := models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "stage", Width: 10, Height: 10}
	known := models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "tv", Width: 10, Height: 10}
	remote := models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "box", Width: 10, Height: 10}
	for _, e := range []models.HallElement{kept, known, remote} {
		testutil.NoErr(t, db.Create(&e).Error)
	}

	// Both absent from the payload: only the known one is deleted.
	testutil.NoErr(t, NewLayoutRepo(db).SaveLayout(ctx, wid, 1000, 1000, nil, []models.HallElement{kept}, []uuid.UUID{kept.ID, known.ID}, testLayoutElementsCap))

	var stored []models.HallElement
	testutil.NoErr(t, db.Where("wedding_id = ?", wid).Find(&stored).Error)
	ids := map[uuid.UUID]bool{}
	for _, e := range stored {
		ids[e.ID] = true
	}
	if !ids[kept.ID] || !ids[remote.ID] {
		t.Fatalf("stored = %+v, want the kept stage and the unknown remote box", stored)
	}
	if ids[known.ID] {
		t.Fatalf("stored = %+v, want the known tv deleted", stored)
	}
}

// A new element saved with opacity 0 must read back as 0: a column default of 1
// used to resurrect every fully transparent element on the next save.
func TestLayoutRepo_SaveLayoutKeepsZeroOpacity(t *testing.T) {
	db, wid := layoutDB(t)
	hidden := models.HallElement{WeddingID: wid, Type: "box", X: 10, Y: 10, Width: 20, Height: 20}
	testutil.NoErr(t, NewLayoutRepo(db).SaveLayout(context.Background(), wid, 1000, 1000, nil, []models.HallElement{hidden}, nil, testLayoutElementsCap))

	var stored models.HallElement
	testutil.NoErr(t, db.Where("wedding_id = ?", wid).First(&stored).Error)
	if stored.Opacity != 0 {
		t.Fatalf("opacity = %v, want the stored 0", stored.Opacity)
	}
}

// The cap counts the stored total, not the payload: a baseline keeps the
// elements another device added, so the second editor save can push the store
// past the cap even though its own body is small.
func TestLayoutRepo_SaveLayoutRejectsStoredTotalOverCap(t *testing.T) {
	db, wid := layoutDB(t)
	ctx := context.Background()
	repo := NewLayoutRepo(db)

	const maxElements = 10
	// Seven stored elements, all known to both editors.
	base := make([]models.HallElement, 0, 7)
	knownIDs := make([]uuid.UUID, 0, 7)
	for range 7 {
		el := models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "box", Width: 10, Height: 10}
		testutil.NoErr(t, db.Create(&el).Error)
		base = append(base, el)
		knownIDs = append(knownIDs, el.ID)
	}
	// Each device adds three, from the same baseline.
	payload := func() []models.HallElement {
		out := make([]models.HallElement, 0, len(base)+3)
		out = append(out, base...)
		for range 3 {
			out = append(out, models.HallElement{WeddingID: wid, Type: "box", Width: 10, Height: 10})
		}
		return out
	}

	// Lands exactly at the cap.
	testutil.NoErr(t, repo.SaveLayout(ctx, wid, 1000, 1000, nil, payload(), knownIDs, maxElements))

	err := repo.SaveLayout(ctx, wid, 1000, 1000, nil, payload(), knownIDs, maxElements)
	if !errors.Is(err, ErrLayoutTooManyElements) {
		t.Fatalf("second save err = %v, want ErrLayoutTooManyElements", err)
	}

	var stored int64
	testutil.NoErr(t, db.Model(&models.HallElement{}).Where("wedding_id = ?", wid).Count(&stored).Error)
	if stored != maxElements {
		t.Fatalf("stored elements = %d, want the rejected save to leave %d", stored, maxElements)
	}
}

// A save at the cap that deletes as many as it creates stays within the cap.
func TestLayoutRepo_SaveLayoutDeletesMakeRoomAtCap(t *testing.T) {
	db, wid := layoutDB(t)
	ctx := context.Background()
	repo := NewLayoutRepo(db)

	const maxElements = 10
	stored := make([]models.HallElement, 0, maxElements)
	knownIDs := make([]uuid.UUID, 0, maxElements)
	for range maxElements {
		el := models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "box", Width: 10, Height: 10}
		testutil.NoErr(t, db.Create(&el).Error)
		stored = append(stored, el)
		knownIDs = append(knownIDs, el.ID)
	}

	// Keep three, drop seven, add seven: still at the cap.
	incoming := make([]models.HallElement, 0, maxElements)
	incoming = append(incoming, stored[:3]...)
	for range 7 {
		incoming = append(incoming, models.HallElement{WeddingID: wid, Type: "box", Width: 10, Height: 10})
	}
	testutil.NoErr(t, repo.SaveLayout(ctx, wid, 1000, 1000, nil, incoming, knownIDs, maxElements))

	var count int64
	testutil.NoErr(t, db.Model(&models.HallElement{}).Where("wedding_id = ?", wid).Count(&count).Error)
	if count != maxElements {
		t.Fatalf("stored elements = %d, want %d", count, maxElements)
	}
}

// A hall over the cap must stay editable: the old race could leave the store
// above it, and an editor only knowing part of the elements could not repair it.
func overCapLayout(t *testing.T, maxElements int) (*gorm.DB, uuid.UUID, []models.HallElement) {
	t.Helper()
	db, wid := layoutDB(t)
	stored := make([]models.HallElement, 0, maxElements+5)
	for range maxElements + 5 {
		stored = append(stored, models.HallElement{ID: uuid.New(), WeddingID: wid, Type: "box", Width: 10, Height: 10})
	}
	testutil.NoErr(t, db.Create(&stored).Error)
	return db, wid, stored
}

func elementIDs(elements []models.HallElement) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(elements))
	for _, e := range elements {
		out = append(out, e.ID)
	}
	return out
}

func countElements(t *testing.T, db *gorm.DB, wid uuid.UUID) int64 {
	t.Helper()
	var stored int64
	testutil.NoErr(t, db.Model(&models.HallElement{}).Where("wedding_id = ?", wid).Count(&stored).Error)
	return stored
}

// A save that neither creates nor deletes still succeeds over the cap: a pure
// table move or capacity edit must not 400.
func TestLayoutRepo_SaveLayoutAllowsSaveOverCapThatDoesNotGrow(t *testing.T) {
	const maxElements = 10
	db, wid, stored := overCapLayout(t, maxElements)
	known := elementIDs(stored[:5])

	testutil.NoErr(t, NewLayoutRepo(db).SaveLayout(context.Background(), wid, 1000, 1000, nil, stored[:5], known, maxElements))

	if got := countElements(t, db, wid); got != maxElements+5 {
		t.Fatalf("stored elements = %d, want the unchanged %d", got, maxElements+5)
	}
}

// An editor can repair an over-cap hall: deleting more than it creates lowers
// the count, even though it stays above the cap.
func TestLayoutRepo_SaveLayoutAllowsShrinkingOverCapHall(t *testing.T) {
	const maxElements = 10
	db, wid, stored := overCapLayout(t, maxElements)

	incoming := append([]models.HallElement{}, stored[:12]...)
	for range 2 {
		incoming = append(incoming, models.HallElement{WeddingID: wid, Type: "box", Width: 10, Height: 10})
	}
	testutil.NoErr(t, NewLayoutRepo(db).
		SaveLayout(context.Background(), wid, 1000, 1000, nil, incoming, elementIDs(stored), maxElements))

	if got := countElements(t, db, wid); got != maxElements+4 {
		t.Fatalf("stored elements = %d, want %d after deleting 3 and creating 2", got, maxElements+4)
	}
}

// Growth past the cap is still refused, even from an over-cap hall.
func TestLayoutRepo_SaveLayoutRejectsGrowthOverCap(t *testing.T) {
	const maxElements = 10
	db, wid, stored := overCapLayout(t, maxElements)

	incoming := append([]models.HallElement{}, stored...)
	incoming = append(incoming, models.HallElement{WeddingID: wid, Type: "box", Width: 10, Height: 10})
	err := NewLayoutRepo(db).
		SaveLayout(context.Background(), wid, 1000, 1000, nil, incoming, elementIDs(stored), maxElements)
	if !errors.Is(err, ErrLayoutTooManyElements) {
		t.Fatalf("err = %v, want ErrLayoutTooManyElements", err)
	}
	if got := countElements(t, db, wid); got != maxElements+5 {
		t.Fatalf("stored elements = %d, want the rejected save to leave %d", got, maxElements+5)
	}
}
