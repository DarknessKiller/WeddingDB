package repository

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"weddingdb/internal/models"
	"weddingdb/internal/utils"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AdminRepo struct{ db *gorm.DB }

func NewAdminRepo(db *gorm.DB) *AdminRepo {
	return &AdminRepo{db: db}
}

// FindByEmail matches case-insensitively; idx_admin_users_email_lower keeps
// lower(email) unique, so at most one row matches.
func (r *AdminRepo) FindByEmail(ctx context.Context, email string) (*models.AdminUser, error) {
	var admin models.AdminUser
	err := r.db.WithContext(ctx).Where("lower(email) = ?", strings.ToLower(strings.TrimSpace(email))).First(&admin).Error
	return &admin, err
}

func (r *AdminRepo) FindByID(ctx context.Context, id uuid.UUID) (*models.AdminUser, error) {
	var admin models.AdminUser
	err := r.db.WithContext(ctx).First(&admin, id).Error
	return &admin, err
}

func (r *AdminRepo) Create(ctx context.Context, admin *models.AdminUser) error {
	return r.db.WithContext(ctx).Create(admin).Error
}

// CreateWithWeddings inserts the user and their wedding grants in one
// transaction, so a grant failure doesn't leave a user without the grants the
// request asked for.
func (r *AdminRepo) CreateWithWeddings(ctx context.Context, admin *models.AdminUser, weddingIDs []uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(admin).Error; err != nil {
			return err
		}
		for _, wid := range weddingIDs {
			uw := models.UserWedding{ID: uuid.New(), UserID: admin.ID, WeddingID: wid}
			if err := tx.Create(&uw).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// List returns up to limit+1 admin users after cursor, ordered by id; the extra
// row tells the caller whether a next page exists.
func (r *AdminRepo) List(ctx context.Context, cursor string, limit int) ([]models.AdminUser, error) {
	admins := make([]models.AdminUser, 0)
	q := r.db.WithContext(ctx).Order("id ASC").Limit(limit + 1)
	if cursor != "" {
		cid, err := utils.DecodeUUID(cursor)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidCursor, err)
		}
		q = q.Where("id > ?", cid)
	}
	err := q.Find(&admins).Error
	return admins, err
}

// CreateUserWithinLimit inserts a non-admin account only while fewer than max
// such accounts exist. On Postgres a table lock serializes the count with the
// insert, so concurrent public registrations cannot overshoot the cap; sqlite
// tests have one writer.
func (r *AdminRepo) CreateUserWithinLimit(ctx context.Context, admin *models.AdminUser, max int64) (bool, error) {
	created := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Name() == "postgres" {
			if err := tx.Exec("LOCK TABLE admin_users IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
				return err
			}
		}
		var n int64
		if err := tx.Model(&models.AdminUser{}).Where("role = ?", "user").Count(&n).Error; err != nil {
			return err
		}
		if n >= max {
			return nil
		}
		if err := tx.Create(admin).Error; err != nil {
			return err
		}
		created = true
		return nil
	})
	return created, err
}

// Update writes the credential columns only, so a stale struct cannot restore
// a role or name another request changed, and a deleted account stays deleted.
func (r *AdminRepo) Update(ctx context.Context, admin *models.AdminUser) error {
	return r.updateCredentials(ctx, admin, gorm.ErrRecordNotFound, "id = ?", admin.ID)
}

// UpdateIfPassword is Update guarded by the hash the caller verified, so an
// admin reset landing in between wins. A miss (changed or deleted) is
// ErrPasswordChanged.
func (r *AdminRepo) UpdateIfPassword(ctx context.Context, admin *models.AdminUser, oldHash string) error {
	return r.updateCredentials(ctx, admin, ErrPasswordChanged, "id = ? AND password = ?", admin.ID, oldHash)
}

func (r *AdminRepo) updateCredentials(ctx context.Context, admin *models.AdminUser, miss error, where string, args ...any) error {
	res := r.db.WithContext(ctx).Model(&models.AdminUser{}).
		Where(where, args...).
		Updates(map[string]any{
			"password":              admin.Password,
			"force_password_change": admin.ForcePasswordChange,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return miss
	}
	return nil
}

// TokenVersion returns the stored revocation counter. A missing account is
// gorm.ErrRecordNotFound, so a deleted user's token never matches version 0.
func (r *AdminRepo) TokenVersion(ctx context.Context, id uuid.UUID) (int, error) {
	var tv []int
	err := r.db.WithContext(ctx).Model(&models.AdminUser{}).Where("id = ?", id).Pluck("token_version", &tv).Error
	if err != nil {
		return 0, err
	}
	if len(tv) == 0 {
		return 0, gorm.ErrRecordNotFound
	}
	return tv[0], nil
}

// RaiseTokenVersion stores tv unless a higher value is already stored, so
// concurrent revokes never lower it.
func (r *AdminRepo) RaiseTokenVersion(ctx context.Context, id uuid.UUID, tv int) error {
	return r.db.WithContext(ctx).Model(&models.AdminUser{}).
		Where("id = ? AND token_version < ?", id, tv).
		Update("token_version", tv).Error
}

// keepAnotherAdmin locks every admin row and returns ErrLastAdmin when id is
// the only admin left. Two concurrent removals serialize on these locks, so
// they cannot both pass. The row lock is Postgres-only; sqlite has one writer.
func keepAnotherAdmin(tx *gorm.DB, id uuid.UUID) error {
	q := tx.Model(&models.AdminUser{}).Where("role = ?", "admin")
	if tx.Name() == "postgres" {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var ids []uuid.UUID
	if err := q.Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) <= 1 && slices.Contains(ids, id) {
		return ErrLastAdmin
	}
	return nil
}

// UpdateRole sets the account's role. Demoting the last admin fails with ErrLastAdmin.
func (r *AdminRepo) UpdateRole(ctx context.Context, id uuid.UUID, role string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if role != "admin" {
			if err := keepAnotherAdmin(tx, id); err != nil {
				return err
			}
		}
		res := tx.Model(&models.AdminUser{}).Where("id = ?", id).Update("role", role)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

// Delete removes the account and its wedding grants in one transaction.
// Deleting the last admin fails with ErrLastAdmin.
func (r *AdminRepo) Delete(ctx context.Context, id uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := keepAnotherAdmin(tx, id); err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&models.UserWedding{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.AdminUser{}, id).Error
	})
}

// GetUserWeddings returns all weddings a user has access to.
func (r *AdminRepo) GetUserWeddings(ctx context.Context, userID uuid.UUID) ([]models.WeddingEvent, error) {
	var weddings []models.WeddingEvent
	err := r.db.WithContext(ctx).Joins("JOIN user_weddings ON user_weddings.wedding_id = wedding_events.id").
		Where("user_weddings.user_id = ?", userID).
		Find(&weddings).Error
	return weddings, err
}

// CountExistingWeddings returns how many of the given wedding IDs exist in
// wedding_events. Grants are rejected when it is short of len(ids).
func (r *AdminRepo) CountExistingWeddings(ctx context.Context, ids []uuid.UUID) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&models.WeddingEvent{}).Where("id IN ?", ids).Count(&n).Error
	return n, err
}

// SetUserWeddings replaces a user's wedding associations in a single transaction.
func (r *AdminRepo) SetUserWeddings(ctx context.Context, userID uuid.UUID, weddingIDs []uuid.UUID) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id = ?", userID).Delete(&models.UserWedding{}).Error; err != nil {
			return err
		}
		for _, wid := range weddingIDs {
			uw := models.UserWedding{
				ID:        uuid.New(),
				UserID:    userID,
				WeddingID: wid,
			}
			if err := tx.Create(&uw).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// HasWeddingAccess checks if a user has access to a specific wedding.
func (r *AdminRepo) HasWeddingAccess(ctx context.Context, userID, weddingID uuid.UUID) (bool, error) {
	var count int64
	err := r.db.WithContext(ctx).Model(&models.UserWedding{}).
		Where("user_id = ? AND wedding_id = ?", userID, weddingID).
		Count(&count).Error
	return count > 0, err
}
