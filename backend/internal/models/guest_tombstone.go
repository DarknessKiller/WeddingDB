package models

import (
	"time"

	"github.com/google/uuid"
)

// GuestTombstone records a guest delete, so a replayed offline create that is
// older than the delete cannot bring the guest back. The key is (guest_id,
// wedding_id): each wedding keeps its own tombstone for an id, so a delete in
// one wedding can neither block nor overwrite another wedding's tombstone.
// guest_id leads the key because every lookup is by guest id; wedding_id is
// indexed separately for the wedding-delete cleanup.
type GuestTombstone struct {
	GuestID   uuid.UUID `gorm:"type:uuid;primaryKey"`
	WeddingID uuid.UUID `gorm:"type:uuid;primaryKey;index"`
	DeletedAt time.Time `gorm:"not null"`
}
