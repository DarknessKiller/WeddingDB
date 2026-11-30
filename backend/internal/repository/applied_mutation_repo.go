package repository

import (
	"context"
	"time"

	"weddingdb/internal/models"

	"gorm.io/gorm"
)

// AppliedMutationRepo holds the mutation ids that make a sync retry a no-op.
type AppliedMutationRepo struct{ db *gorm.DB }

func NewAppliedMutationRepo(db *gorm.DB) *AppliedMutationRepo {
	return &AppliedMutationRepo{db: db}
}

// DeleteAppliedBefore drops the ids applied before the cutoff. Every write
// records one, and only a replay still needs it.
func (r *AppliedMutationRepo) DeleteAppliedBefore(ctx context.Context, before time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Where("applied_at < ?", before).Delete(&models.AppliedMutation{})
	return res.RowsAffected, res.Error
}
