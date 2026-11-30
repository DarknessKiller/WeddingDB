package repository

import (
	"testing"
	"time"

	"weddingdb/internal/models"
	"weddingdb/internal/testutil"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// The prune deletes only rows past the cutoff: a recent id still answers a replay.
func TestAppliedMutationRepo_DeleteAppliedBefore(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE applied_mutations (
		wedding_id TEXT, mutation_id TEXT, applied_at DATETIME,
		PRIMARY KEY (wedding_id, mutation_id))`).Error)
	repo := NewAppliedMutationRepo(db)
	wid := uuid.New()
	for _, m := range []models.AppliedMutation{
		{WeddingID: wid, MutationID: "old", AppliedAt: time.Now().AddDate(0, 0, -120)},
		{WeddingID: wid, MutationID: "recent", AppliedAt: time.Now().Add(-time.Hour)},
	} {
		testutil.NoErr(t, db.Create(&m).Error)
	}

	n, err := repo.DeleteAppliedBefore(t.Context(), time.Now().AddDate(0, 0, -90))
	testutil.NoErr(t, err)
	if n != 1 {
		t.Fatalf("deleted = %d, want 1", n)
	}
	var left []string
	testutil.NoErr(t, db.Model(&models.AppliedMutation{}).Pluck("mutation_id", &left).Error)
	if len(left) != 1 || left[0] != "recent" {
		t.Fatalf("ids left = %v, want [recent]", left)
	}
}
