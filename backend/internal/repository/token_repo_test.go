package repository

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"weddingdb/internal/models"
	"weddingdb/internal/testutil"

	"github.com/google/uuid"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Selecting a wedding must not report success when no live refresh token was
// rescoped: the caller would keep a session that forgets the wedding.
func TestTokenRepo_UpdateWeddingScopeMissingRow(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE refresh_tokens (
		id TEXT PRIMARY KEY, admin_id TEXT, wedding_id TEXT, token TEXT,
		expires_at DATETIME, created_at DATETIME, rotated_at DATETIME,
		replaced_by TEXT, token_version INTEGER)`).Error)
	repo := NewTokenRepo(db)
	ctx := context.Background()

	adminID := uuid.New()
	token := "live-token"
	testutil.NoErr(t, db.Create(&models.RefreshToken{
		ID:        uuid.New(),
		AdminID:   adminID,
		Token:     token,
		ExpiresAt: time.Now().Add(time.Hour),
	}).Error)

	if err := repo.UpdateWeddingScope(ctx, adminID, "unknown-token", uuid.New()); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("update scope of unknown token err = %v, want gorm.ErrRecordNotFound", err)
	}

	wid := uuid.New()
	testutil.NoErr(t, repo.UpdateWeddingScope(ctx, adminID, token, wid))
	var got models.RefreshToken
	testutil.NoErr(t, db.First(&got, "token = ?", token).Error)
	if got.WeddingID == nil || *got.WeddingID != wid {
		t.Fatalf("wedding scope = %v, want %s", got.WeddingID, wid)
	}
}

// Logging out with a rotated token also deletes every successor it was rotated
// into; other sessions stay. A rotated token cannot be rescoped.
func TestTokenRepo_DeleteChainFollowsSuccessors(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE refresh_tokens (
		id TEXT PRIMARY KEY, admin_id TEXT, wedding_id TEXT, token TEXT,
		expires_at DATETIME, created_at DATETIME, rotated_at DATETIME,
		replaced_by TEXT, token_version INTEGER)`).Error)
	repo := NewTokenRepo(db)
	ctx := t.Context()
	adminID := uuid.New()
	live := func(tok string) *models.RefreshToken {
		return &models.RefreshToken{ID: uuid.New(), AdminID: adminID, Token: tok, ExpiresAt: time.Now().Add(time.Hour)}
	}
	testutil.NoErr(t, db.Create(live("t0")).Error)
	testutil.NoErr(t, db.Create(live("other")).Error)
	testutil.NoErr(t, repo.Rotate(ctx, "t0", live("t1")))
	testutil.NoErr(t, repo.Rotate(ctx, "t1", live("t2")))

	if err := repo.UpdateWeddingScope(ctx, adminID, "t0", uuid.New()); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("rescope rotated token err = %v, want gorm.ErrRecordNotFound", err)
	}
	testutil.NoErr(t, repo.DeleteChain(ctx, "t0"))
	var left []string
	testutil.NoErr(t, db.Model(&models.RefreshToken{}).Order("token").Pluck("token", &left).Error)
	if len(left) != 1 || left[0] != "other" {
		t.Fatalf("tokens left = %v, want [other]", left)
	}
}

// A wedding selection that commits after Refresh read the row must reach the
// successor; Rotate copies the scope as of the claim.
func TestTokenRepo_RotateCarriesCurrentWeddingScope(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE refresh_tokens (
		id TEXT PRIMARY KEY, admin_id TEXT, wedding_id TEXT, token TEXT,
		expires_at DATETIME, created_at DATETIME, rotated_at DATETIME,
		replaced_by TEXT, token_version INTEGER)`).Error)
	repo := NewTokenRepo(db)
	ctx := t.Context()
	adminID := uuid.New()
	testutil.NoErr(t, db.Create(&models.RefreshToken{ID: uuid.New(), AdminID: adminID, Token: "t0", ExpiresAt: time.Now().Add(time.Hour)}).Error)
	wid := uuid.New()
	testutil.NoErr(t, repo.UpdateWeddingScope(ctx, adminID, "t0", wid))

	// The replacement was built from a read taken before the selection.
	next := &models.RefreshToken{ID: uuid.New(), AdminID: adminID, Token: "t1", ExpiresAt: time.Now().Add(time.Hour)}
	testutil.NoErr(t, repo.Rotate(ctx, "t0", next))
	if next.WeddingID == nil || *next.WeddingID != wid {
		t.Fatalf("replacement scope = %v, want %s", next.WeddingID, wid)
	}
	got, err := repo.FindByToken(ctx, "t1")
	testutil.NoErr(t, err)
	if got.WeddingID == nil || *got.WeddingID != wid {
		t.Fatalf("stored successor scope = %v, want %s", got.WeddingID, wid)
	}
}

// The timer cleanup deletes only rows past the cutoff: an expired session goes,
// a live one and a rotated one (already unusable, kept for debugging) stay.
func TestTokenRepo_DeleteExpired(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE refresh_tokens (
		id TEXT PRIMARY KEY, admin_id TEXT, wedding_id TEXT, token TEXT,
		expires_at DATETIME, created_at DATETIME, rotated_at DATETIME,
		replaced_by TEXT, token_version INTEGER)`).Error)
	repo := NewTokenRepo(db)
	ctx := t.Context()
	adminID := uuid.New()
	rotatedAt := time.Now().Add(-time.Hour)
	for _, tok := range []models.RefreshToken{
		{ID: uuid.New(), AdminID: adminID, Token: "expired", ExpiresAt: time.Now().Add(-time.Hour)},
		{ID: uuid.New(), AdminID: adminID, Token: "fresh", ExpiresAt: time.Now().Add(time.Hour)},
		{ID: uuid.New(), AdminID: adminID, Token: "rotated", ExpiresAt: time.Now().Add(time.Hour), RotatedAt: &rotatedAt},
	} {
		testutil.NoErr(t, db.Create(&tok).Error)
	}

	n, err := repo.DeleteExpired(ctx, time.Now())
	testutil.NoErr(t, err)
	if n != 1 {
		t.Fatalf("deleted = %d, want 1", n)
	}
	var left []string
	testutil.NoErr(t, db.Model(&models.RefreshToken{}).Order("token").Pluck("token", &left).Error)
	if len(left) != 2 || left[0] != "fresh" || left[1] != "rotated" {
		t.Fatalf("tokens left = %v, want [fresh rotated]", left)
	}
}

// Refresh rows per account stay bounded: a client rotating in a loop must not
// grow the table without limit, and other accounts' sessions stay untouched.
func TestTokenRepo_TrimBoundsRowsPerAdmin(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE refresh_tokens (
		id TEXT PRIMARY KEY, admin_id TEXT, wedding_id TEXT, token TEXT,
		expires_at DATETIME, created_at DATETIME, rotated_at DATETIME,
		replaced_by TEXT, token_version INTEGER)`).Error)
	repo := NewTokenRepo(db)
	ctx := context.Background()

	adminID := uuid.New()
	otherID := uuid.New()
	base := time.Now()
	for i := range maxRetainedTokensPerAdmin + 5 {
		testutil.NoErr(t, repo.Save(ctx, &models.RefreshToken{
			ID:        uuid.New(),
			AdminID:   adminID,
			Token:     fmt.Sprintf("tok-%03d", i),
			ExpiresAt: base.Add(time.Hour),
			CreatedAt: base.Add(time.Duration(i) * time.Second),
		}))
	}
	testutil.NoErr(t, repo.Save(ctx, &models.RefreshToken{
		ID:        uuid.New(),
		AdminID:   otherID,
		Token:     "other-admin",
		ExpiresAt: base.Add(time.Hour),
	}))

	var got []string
	testutil.NoErr(t, db.Model(&models.RefreshToken{}).Where("admin_id = ?", adminID).Order("token").Pluck("token", &got).Error)
	if len(got) != maxRetainedTokensPerAdmin {
		t.Fatalf("rows for admin = %d, want %d", len(got), maxRetainedTokensPerAdmin)
	}
	if got[0] != fmt.Sprintf("tok-%03d", 5) || got[len(got)-1] != fmt.Sprintf("tok-%03d", maxRetainedTokensPerAdmin+4) {
		t.Fatalf("kept = %v, want newest %d tokens only", got, maxRetainedTokensPerAdmin)
	}
	var other int64
	testutil.NoErr(t, db.Model(&models.RefreshToken{}).Where("token = ?", "other-admin").Count(&other).Error)
	if other != 1 {
		t.Fatalf("other admin's token count = %d, want 1", other)
	}
}
