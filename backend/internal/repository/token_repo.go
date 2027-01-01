package repository

import (
	"context"
	"time"
	"weddingdb/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TokenRepo struct{ db *gorm.DB }

func NewTokenRepo(db *gorm.DB) *TokenRepo {
	return &TokenRepo{db: db}
}

// maxRetainedTokensPerAdmin bounds refresh_tokens rows per account. Every
// login and every rotation inserts a row, so without a cap a client looping on
// Refresh grows the table without bound for the full expiry plus retention
// window. 20 concurrent sessions per account is far above normal use.
const maxRetainedTokensPerAdmin = 20

// trimAdminTokens deletes this account's oldest rows beyond the cap. protect is
// the token just written: it stays even when created_at ties crowd the cutoff.
func trimAdminTokens(tx *gorm.DB, adminID uuid.UUID, protect string) error {
	var keep []string
	err := tx.Model(&models.RefreshToken{}).
		Where("admin_id = ?", adminID).
		Order("created_at DESC").
		Limit(maxRetainedTokensPerAdmin).
		Pluck("token", &keep).Error
	if err != nil {
		return err
	}
	if len(keep) < maxRetainedTokensPerAdmin {
		return nil
	}
	return tx.Where("admin_id = ? AND token <> ? AND token NOT IN ?", adminID, protect, keep).
		Delete(&models.RefreshToken{}).Error
}

func (r *TokenRepo) Save(ctx context.Context, token *models.RefreshToken) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		return trimAdminTokens(tx, token.AdminID, token.Token)
	})
}

// Rotate consumes token and stores its replacement in one transaction. The
// conditional update lets exactly one concurrent caller win; the loser gets
// ErrTokenClaimed and falls back to the replay path. Any failure rolls back, so
// a token is never consumed without its successor being stored.
// The replacement takes the consumed row's wedding_id as of the claim, so a
// wedding selection that commits after the caller read the row is kept.
func (r *TokenRepo) Rotate(ctx context.Context, token string, replacement *models.RefreshToken) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var consumed models.RefreshToken
		res := tx.Model(&consumed).
			Clauses(clause.Returning{Columns: []clause.Column{{Name: "wedding_id"}}}).
			Where("token = ? AND rotated_at IS NULL", token).
			Updates(map[string]any{"rotated_at": time.Now(), "replaced_by": replacement.Token})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrTokenClaimed
		}
		replacement.WeddingID = consumed.WeddingID
		if err := tx.Create(replacement).Error; err != nil {
			return err
		}
		return trimAdminTokens(tx, replacement.AdminID, replacement.Token)
	})
}

func (r *TokenRepo) FindByToken(ctx context.Context, token string) (*models.RefreshToken, error) {
	var t models.RefreshToken
	err := r.db.WithContext(ctx).Where("token = ? AND expires_at > ?", token, time.Now()).First(&t).Error
	return &t, err
}

func (r *TokenRepo) DeleteByToken(ctx context.Context, token string) (int64, error) {
	res := r.db.WithContext(ctx).Where("token = ?", token).Delete(&models.RefreshToken{})
	return res.RowsAffected, res.Error
}

// DeleteChain deletes token and every successor it was rotated into, so ending
// a session with an already-rotated token also ends the session it became.
// RETURNING reads replaced_by from the row as deleted, so a rotation that
// commits while the delete waits on its row lock is still followed.
func (r *TokenRepo) DeleteChain(ctx context.Context, token string) error {
	for token != "" {
		var deleted []models.RefreshToken
		err := r.db.WithContext(ctx).Clauses(clause.Returning{Columns: []clause.Column{{Name: "replaced_by"}}}).
			Where("token = ?", token).Delete(&deleted).Error
		if err != nil {
			return err
		}
		if len(deleted) == 0 || deleted[0].ReplacedBy == nil {
			return nil
		}
		token = *deleted[0].ReplacedBy
	}
	return nil
}

// UpdateWeddingScope persists the selected wedding onto the caller's own live
// refresh token, so Refresh re-mints a scoped access token instead of dropping
// back to an unscoped (nil) wedding. Other sessions of the same user keep theirs.
// A rotated token is not live: its successor carries the session, and scoping
// the consumed row would be lost on the next refresh.
// A token that matches no live row is reported as not found: silently returning
// success would hand back a token whose scope was never persisted.
func (r *TokenRepo) UpdateWeddingScope(ctx context.Context, adminID uuid.UUID, token string, weddingID uuid.UUID) error {
	res := r.db.WithContext(ctx).Model(&models.RefreshToken{}).
		Where("admin_id = ? AND token = ? AND expires_at > ? AND rotated_at IS NULL", adminID, token, time.Now()).
		Update("wedding_id", weddingID)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// DeleteExpired deletes refresh tokens that expired before the given cutoff.
// The migrate job runs the initial cleanup; the server repeats it on a timer.
func (r *TokenRepo) DeleteExpired(ctx context.Context, before time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Where("expires_at < ?", before).Delete(&models.RefreshToken{})
	return res.RowsAffected, res.Error
}

// DeleteByAdminID deletes all refresh tokens for the given admin user.
func (r *TokenRepo) DeleteByAdminID(ctx context.Context, adminID uuid.UUID) error {
	return r.db.WithContext(ctx).Where("admin_id = ?", adminID).Delete(&models.RefreshToken{}).Error
}
