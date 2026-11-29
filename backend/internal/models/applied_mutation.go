package models

import (
	"time"

	"github.com/google/uuid"
)

// AppliedMutation records an offline sync mutation id written in its wedding,
// so a retry is answered without writing again, whatever its clamped time.
// shortcut: rows are kept until the wedding is deleted, prune by AppliedAt if the table grows large.
type AppliedMutation struct {
	WeddingID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	MutationID string    `gorm:"size:64;primaryKey"`
	AppliedAt  time.Time `gorm:"not null"`
}
