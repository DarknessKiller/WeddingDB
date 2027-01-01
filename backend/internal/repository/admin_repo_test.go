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

// The guard runs inside the write's transaction; Postgres adds the row lock
// that stops two concurrent removals from both passing.
func TestAdminRepo_LastAdminGuard(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE admin_users (id TEXT PRIMARY KEY, email TEXT, password TEXT,
		name TEXT, role TEXT, force_password_change INTEGER, token_version INTEGER NOT NULL DEFAULT 0, created_at DATETIME, updated_at DATETIME)`).Error)
	testutil.NoErr(t, db.Exec(`CREATE TABLE user_weddings (id TEXT PRIMARY KEY, user_id TEXT, wedding_id TEXT)`).Error)
	a, b := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{a, b} {
		testutil.NoErr(t, db.Create(&models.AdminUser{ID: id, Email: id.String(), Role: "admin"}).Error)
	}
	repo := NewAdminRepo(db)
	ctx := context.Background()

	testutil.NoErr(t, repo.UpdateRole(ctx, a, "user"))
	if err := repo.UpdateRole(ctx, b, "user"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demote last admin err = %v, want ErrLastAdmin", err)
	}
	if err := repo.Delete(ctx, b); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("delete last admin err = %v, want ErrLastAdmin", err)
	}
	testutil.NoErr(t, repo.Delete(ctx, a))
}

// A role write that matched no row is a deleted user, not a successful update.
func TestAdminRepo_UpdateRoleDeletedIsNotFound(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE admin_users (id TEXT PRIMARY KEY, email TEXT, password TEXT,
		name TEXT, role TEXT, force_password_change INTEGER, token_version INTEGER NOT NULL DEFAULT 0, created_at DATETIME, updated_at DATETIME)`).Error)
	other := uuid.New()
	testutil.NoErr(t, db.Create(&models.AdminUser{ID: other, Email: other.String(), Role: "admin"}).Error)
	repo := NewAdminRepo(db)

	err = repo.UpdateRole(context.Background(), uuid.New(), "user")
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("update deleted account err = %v, want gorm.ErrRecordNotFound", err)
	}
}

// A password write must not carry the rest of a stale struct back to the row:
// the demoted account stays demoted, and a deleted account stays deleted
// instead of being re-inserted.
func TestAdminRepo_UpdateWritesCredentialsOnly(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE admin_users (id TEXT PRIMARY KEY, email TEXT, password TEXT,
		name TEXT, role TEXT, force_password_change INTEGER, token_version INTEGER NOT NULL DEFAULT 0, created_at DATETIME, updated_at DATETIME)`).Error)
	testutil.NoErr(t, db.Exec(`CREATE TABLE user_weddings (id TEXT PRIMARY KEY, user_id TEXT, wedding_id TEXT)`).Error)
	other, id := uuid.New(), uuid.New()
	for _, admin := range []models.AdminUser{
		{ID: other, Email: other.String(), Role: "admin", Password: "x"},
		{ID: id, Email: id.String(), Role: "admin", Password: "old"},
	} {
		testutil.NoErr(t, db.Create(&admin).Error)
	}
	repo := NewAdminRepo(db)
	ctx := context.Background()

	stale := models.AdminUser{ID: id, Email: id.String(), Role: "admin", Password: "new", ForcePasswordChange: true}
	testutil.NoErr(t, repo.UpdateRole(ctx, id, "user"))
	testutil.NoErr(t, repo.Update(ctx, &stale))

	var got models.AdminUser
	testutil.NoErr(t, db.First(&got, "id = ?", id).Error)
	if got.Role != "user" {
		t.Fatalf("role = %q, want user (stale row must not restore it)", got.Role)
	}
	if got.Password != "new" || !got.ForcePasswordChange {
		t.Fatalf("credentials = %q/%v, want new/true", got.Password, got.ForcePasswordChange)
	}

	testutil.NoErr(t, repo.Delete(ctx, id))
	if err := repo.Update(ctx, &stale); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("update deleted account err = %v, want gorm.ErrRecordNotFound", err)
	}
	var count int64
	testutil.NoErr(t, db.Model(&models.AdminUser{}).Where("id = ?", id).Count(&count).Error)
	if count != 0 {
		t.Fatalf("deleted account re-inserted: %d rows", count)
	}
}

// Change-password writes only over the hash it verified, so an admin reset that
// lands between the load and the write is not silently undone.
func TestAdminRepo_UpdateIfPasswordLosesToReset(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	testutil.NoErr(t, db.Exec(`CREATE TABLE admin_users (id TEXT PRIMARY KEY, email TEXT, password TEXT,
		name TEXT, role TEXT, force_password_change INTEGER, token_version INTEGER NOT NULL DEFAULT 0, created_at DATETIME, updated_at DATETIME)`).Error)
	id := uuid.New()
	testutil.NoErr(t, db.Create(&models.AdminUser{ID: id, Email: id.String(), Role: "admin", Password: "old"}).Error)
	repo := NewAdminRepo(db)
	ctx := context.Background()

	loaded, err := repo.FindByID(ctx, id)
	testutil.NoErr(t, err)
	testutil.NoErr(t, repo.Update(ctx, &models.AdminUser{ID: id, Password: "reset", ForcePasswordChange: true}))
	stale := loaded.Password
	loaded.Password, loaded.ForcePasswordChange = "attacker", false
	if err := repo.UpdateIfPassword(ctx, loaded, stale); !errors.Is(err, ErrPasswordChanged) {
		t.Fatalf("stale change err = %v, want ErrPasswordChanged", err)
	}
	var got models.AdminUser
	testutil.NoErr(t, db.First(&got, "id = ?", id).Error)
	if got.Password != "reset" || !got.ForcePasswordChange {
		t.Fatalf("credentials = %q/%v, want reset/true", got.Password, got.ForcePasswordChange)
	}

	loaded.Password = "mine"
	testutil.NoErr(t, repo.UpdateIfPassword(ctx, loaded, "reset"))
	testutil.NoErr(t, db.First(&got, "id = ?", id).Error)
	if got.Password != "mine" || got.ForcePasswordChange {
		t.Fatalf("credentials = %q/%v, want mine/false", got.Password, got.ForcePasswordChange)
	}
}

func newAdminRepoTestDB(t *testing.T) (*AdminRepo, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	testutil.NoErr(t, err)
	sqlDB, err := db.DB()
	testutil.NoErr(t, err)
	sqlDB.SetMaxOpenConns(1)
	testutil.NoErr(t, db.Exec(`CREATE TABLE admin_users (id TEXT PRIMARY KEY, email TEXT, password TEXT,
		name TEXT, role TEXT, force_password_change INTEGER, token_version INTEGER NOT NULL DEFAULT 0, created_at DATETIME, updated_at DATETIME)`).Error)
	return NewAdminRepo(db), db
}

// List returns limit+1 rows ordered by id, decodes the cursor, and rejects a
// malformed cursor so the handler can answer 400.
func TestAdminRepo_ListPaginates(t *testing.T) {
	repo, db := newAdminRepoTestDB(t)
	ctx := context.Background()
	ids := []uuid.UUID{
		uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		uuid.MustParse("00000000-0000-0000-0000-000000000002"),
		uuid.MustParse("00000000-0000-0000-0000-000000000003"),
	}
	for _, id := range ids {
		testutil.NoErr(t, db.Create(&models.AdminUser{ID: id, Email: id.String() + "@x.test", Role: "user"}).Error)
	}
	for _, tc := range []struct {
		name    string
		cursor  string
		limit   int
		wantIDs []string
		wantErr bool
	}{
		{"first page", "", 2, []string{ids[0].String(), ids[1].String(), ids[2].String()}, false},
		{"after cursor", ids[1].String(), 2, []string{ids[2].String()}, false},
		{"invalid cursor", "not-a-uuid", 2, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := repo.List(ctx, tc.cursor, tc.limit)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidCursor) {
					t.Fatalf("err = %v, want ErrInvalidCursor", err)
				}
				return
			}
			testutil.NoErr(t, err)
			var gotIDs []string
			for _, a := range got {
				gotIDs = append(gotIDs, a.ID.String())
			}
			if len(gotIDs) != len(tc.wantIDs) {
				t.Fatalf("ids = %v, want %v", gotIDs, tc.wantIDs)
			}
			for i := range tc.wantIDs {
				if gotIDs[i] != tc.wantIDs[i] {
					t.Fatalf("ids = %v, want %v", gotIDs, tc.wantIDs)
				}
			}
		})
	}
}

// The public registration cap counts non-admin accounts only; admins do not
// consume it, and a full cap inserts nothing.
func TestAdminRepo_CreateUserWithinLimit(t *testing.T) {
	for _, tc := range []struct {
		name       string
		seedUsers  int
		seedAdmins int
		max        int
		wantCreate bool
	}{
		{"under cap", 1, 0, 2, true},
		{"at cap", 2, 0, 2, false},
		{"admins not counted", 0, 2, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, db := newAdminRepoTestDB(t)
			for range tc.seedUsers {
				id := uuid.New()
				testutil.NoErr(t, db.Create(&models.AdminUser{ID: id, Email: id.String() + "@x.test", Role: "user"}).Error)
			}
			for range tc.seedAdmins {
				id := uuid.New()
				testutil.NoErr(t, db.Create(&models.AdminUser{ID: id, Email: id.String() + "@x.test", Role: "admin"}).Error)
			}
			newUser := &models.AdminUser{ID: uuid.New(), Email: "new@x.test", Role: "user"}
			created, err := repo.CreateUserWithinLimit(context.Background(), newUser, int64(tc.max))
			testutil.NoErr(t, err)
			if created != tc.wantCreate {
				t.Fatalf("created = %v, want %v", created, tc.wantCreate)
			}
			var n int64
			testutil.NoErr(t, db.Model(&models.AdminUser{}).Where("role = ?", "user").Count(&n).Error)
			want := tc.seedUsers
			if tc.wantCreate {
				want++
			}
			if int(n) != want {
				t.Fatalf("user accounts = %d, want %d", n, want)
			}
		})
	}
}
