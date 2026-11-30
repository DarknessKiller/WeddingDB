package repository

import (
	"context"
	"hash/fnv"
	"slices"

	"weddingdb/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type LayoutRepo struct{ db *gorm.DB }

func NewLayoutRepo(db *gorm.DB) *LayoutRepo { return &LayoutRepo{db: db} }

func (r *LayoutRepo) ElementsByWedding(ctx context.Context, weddingID uuid.UUID) ([]models.HallElement, error) {
	return elementsByWedding(r.db.WithContext(ctx), weddingID)
}

func elementsByWedding(db *gorm.DB, weddingID uuid.UUID) ([]models.HallElement, error) {
	els := make([]models.HallElement, 0)
	err := db.Where("wedding_id = ?", weddingID).Order("z_index").Find(&els).Error
	return els, err
}

// SaveLayout writes the hall size, tables and the reconciled element set in one
// transaction. The stored elements are read inside it after the wedding row
// lock, so a concurrent save cannot reconcile against a stale list and leave
// duplicates behind. A nil knownElementIDs is the legacy full replace; a
// non-nil one only deletes stored elements the editor had when it opened.
// maxElements caps the stored total the save would leave behind, not just the
// payload: a baseline keeps elements other devices added.
func (r *LayoutRepo) SaveLayout(
	ctx context.Context,
	weddingID uuid.UUID,
	hallWidth, hallHeight int,
	tables []models.TableUpdate,
	incoming []models.HallElement,
	knownElementIDs []uuid.UUID,
	maxElements int,
) error {
	var known map[uuid.UUID]bool
	if knownElementIDs != nil {
		known = make(map[uuid.UUID]bool, len(knownElementIDs))
		for _, id := range knownElementIDs {
			known[id] = true
		}
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// One locked read: the probe is the lock, so a concurrent delete cannot
		// land between an existence check and the lock.
		var exists models.WeddingEvent
		q := tx.Select("id").Where("id = ?", weddingID)
		if tx.Name() == "postgres" {
			if err := setLockTimeout(tx); err != nil {
				return err
			}
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := q.First(&exists).Error; err != nil {
			return err
		}
		existing, err := elementsByWedding(tx.WithContext(ctx), weddingID)
		if err != nil {
			return err
		}
		toCreate, toUpdate, toDelete := models.ReconcileElements(existing, incoming, known)
		// A hall already over the cap must stay editable, so only growth is refused.
		if after := len(existing) - len(toDelete) + len(toCreate); after > maxElements && after > len(existing) {
			return ErrLayoutTooManyElements
		}
		if hallWidth > 0 && hallHeight > 0 {
			if err := tx.Model(&models.WeddingEvent{}).Where("id = ?", weddingID).
				Updates(map[string]any{"hall_width": hallWidth, "hall_height": hallHeight}).Error; err != nil {
				return err
			}
		}
		for _, t := range tables {
			if err := NewTableRepo(tx.WithContext(ctx)).CheckCapacity(ctx, weddingID, t.ID, t.Capacity); err != nil {
				return err
			}
			res := tx.Model(&models.BanquetTable{}).Where("id = ? AND wedding_id = ?", t.ID, weddingID).
				Updates(map[string]any{
					"x": t.X, "y": t.Y, "degree": t.Degree,
					"capacity": t.Capacity, "is_vip": t.IsVip,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrLayoutTableNotFound
			}
		}
		for i := range toCreate {
			toCreate[i].WeddingID = weddingID
			if err := tx.Create(&toCreate[i]).Error; err != nil {
				return err
			}
		}
		for i := range toUpdate {
			res := tx.Model(&models.HallElement{}).Where("id = ? AND wedding_id = ?", toUpdate[i].ID, weddingID).
				Updates(map[string]any{
					"type": toUpdate[i].Type, "x": toUpdate[i].X, "y": toUpdate[i].Y,
					"degree": toUpdate[i].Degree, "width": toUpdate[i].Width, "height": toUpdate[i].Height,
					"name": toUpdate[i].Name, "color": toUpdate[i].Color,
					"text_color": toUpdate[i].TextColor, "stroke_color": toUpdate[i].StrokeColor,
					"opacity": toUpdate[i].Opacity, "z_index": toUpdate[i].ZIndex,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrLayoutElementNotFound
			}
		}
		if len(toDelete) > 0 {
			if err := tx.Where("id IN ? AND wedding_id = ?", toDelete, weddingID).
				Delete(&models.HallElement{}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// LockWedding takes the wedding row lock every guest, table and layout write
// shares. The row lock is Postgres-only; sqlite has one writer.
func LockWedding(tx *gorm.DB, weddingID uuid.UUID) error {
	if tx.Name() != "postgres" {
		return nil
	}
	if err := setLockTimeout(tx); err != nil {
		return err
	}
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id").Where("id = ?", weddingID).First(&models.WeddingEvent{}).Error
}

// setLockTimeout bounds every lock wait for the rest of tx, so a write queued
// behind a slow one fails fast (SQLSTATE 55P03) instead of holding a pool
// connection until the holder commits.
func setLockTimeout(tx *gorm.DB) error {
	return tx.Exec("SET LOCAL lock_timeout = '5s'").Error
}

const (
	// GuestIDLockNamespace is the class key of the two-int4 advisory lock space,
	// which is separate from the single-bigint space migrateAdvisoryLockID
	// (8421337) uses, so the two cannot collide. It only has to be unique among
	// this code's two-key locks, and it is the only one. Exported so the Postgres
	// lock tests can scope pg_locks to these locks.
	GuestIDLockNamespace = 8421338
	// guestIDLockBuckets bounds the shared lock table: ids share one bucket, so
	// a big import takes at most this many locks instead of one per row.
	guestIDLockBuckets = 256
)

// guestIDLockBucketsFor maps ids to the buckets they lock, deduplicated and in
// ascending order: bucket sharing means a big import cannot exhaust the lock
// table, and one order means two imports cannot deadlock each other.
func guestIDLockBucketsFor(ids []uuid.UUID) []int {
	seen := make(map[int]bool, len(ids))
	buckets := make([]int, 0, len(ids))
	for _, id := range ids {
		h := fnv.New32a()
		h.Write(id[:])
		bucket := int(h.Sum32() % guestIDLockBuckets)
		if !seen[bucket] {
			seen[bucket] = true
			buckets = append(buckets, bucket)
		}
	}
	slices.Sort(buckets)
	return buckets
}

// LockGuestIDs serializes writes to one guest id across weddings, since guest
// ids are global. Postgres-only, like LockWedding, and called right after it in
// the same transaction: that call sets the lock_timeout this wait relies on.
func LockGuestIDs(tx *gorm.DB, ids ...uuid.UUID) error {
	if tx.Name() != "postgres" {
		return nil
	}
	for _, bucket := range guestIDLockBucketsFor(ids) {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?, ?)", GuestIDLockNamespace, bucket).Error; err != nil {
			return err
		}
	}
	return nil
}
