package models

import (
	"time"

	"github.com/google/uuid"
)

// AppliedMutation records an offline sync mutation id written in its wedding,
// so a retry is answered without writing again, whatever its clamped time.
// Rows are pruned by AppliedAt after the sync retention.
type AppliedMutation struct {
	WeddingID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	MutationID string    `gorm:"size:64;primaryKey"`
	AppliedAt  time.Time `gorm:"not null;index"`
}
