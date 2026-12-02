package repository

import (
	"context"
	"testing"

	"weddingdb/internal/models"
	"weddingdb/internal/testutil"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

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
	testutil.NoErr(t, NewLayoutRepo(db).SaveLayout(ctx, wid, 1000, 1200, nil, incoming, nil))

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
	testutil.NoErr(t, NewLayoutRepo(db).SaveLayout(ctx, wid, 1000, 1000, nil, []models.HallElement{kept}, []uuid.UUID{kept.ID, known.ID}))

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
	testutil.NoErr(t, NewLayoutRepo(db).SaveLayout(context.Background(), wid, 1000, 1000, nil, []models.HallElement{hidden}, nil))

	var stored models.HallElement
	testutil.NoErr(t, db.Where("wedding_id = ?", wid).First(&stored).Error)
	if stored.Opacity != 0 {
		t.Fatalf("opacity = %v, want the stored 0", stored.Opacity)
	}
}
