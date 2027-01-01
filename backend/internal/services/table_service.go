package services

import (
	"context"
	"errors"
	"time"

	"weddingdb/internal/models"
	"weddingdb/internal/repository"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type TableService struct {
	tableRepo *repository.TableRepo
	sseHub    *SSEHub
	db        *gorm.DB
}

func NewTableService(tableRepo *repository.TableRepo, sseHub *SSEHub, db *gorm.DB) *TableService {
	return &TableService{tableRepo: tableRepo, sseHub: sseHub, db: db}
}

func (s *TableService) List(ctx context.Context, weddingID uuid.UUID) ([]models.BanquetTable, error) {
	return s.tableRepo.ListByWedding(ctx, weddingID)
}

func (s *TableService) Get(ctx context.Context, id, weddingID uuid.UUID) (*models.BanquetTable, error) {
	return s.tableRepo.FindByID(ctx, id, weddingID)
}

func (s *TableService) Create(ctx context.Context, t *models.BanquetTable) error {
	// There is no foreign key on wedding_id, so verify the wedding exists (under
	// the same lock guest writes take) before inserting an orphan table.
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockWedding(tx, t.WeddingID); err != nil {
			return err
		}
		// sqlite skips the row lock, so it needs the existence read; Postgres
		// learns the same fact from repository.LockWedding.
		if tx.Name() != "postgres" {
			var wedding models.WeddingEvent
			if err := tx.Select("id").Where("id = ?", t.WeddingID).First(&wedding).Error; err != nil {
				return err
			}
		}
		// The layout save rejects more tables than the cap, so creating one past
		// it would leave a wedding that can never save its layout again.
		var n int64
		if err := tx.Model(&models.BanquetTable{}).
			Where("wedding_id = ?", t.WeddingID).Count(&n).Error; err != nil {
			return err
		}
		if n >= MaxLayoutTables {
			return ErrTableCapExceeded
		}
		return repository.NewTableRepo(tx).Create(ctx, t)
	})
	if err != nil {
		return err
	}
	s.sseHub.publishTablesChanged(t.WeddingID)
	return nil
}

func (s *TableService) Update(ctx context.Context, t *models.BanquetTable) error {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockWedding(tx, t.WeddingID); err != nil {
			return err
		}
		if err := lockTable(tx, t.WeddingID, t.ID); err != nil {
			return err
		}
		repo := repository.NewTableRepo(tx)
		if err := repo.CheckCapacity(ctx, t.WeddingID, t.ID, t.Capacity); err != nil {
			return err
		}
		return repo.Update(ctx, t)
	})
	if err != nil {
		return err
	}
	s.sseHub.publishTablesChanged(t.WeddingID)
	return nil
}

func (s *TableService) Delete(ctx context.Context, id, weddingID uuid.UUID) error {
	var affected []models.GuestRecord
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Wedding lock, then table lock: the order every guest write uses, so a
		// concurrent seat move either lands before the unassign or sees no table.
		if err := repository.LockWedding(tx, weddingID); err != nil {
			return err
		}
		if err := lockTable(tx, weddingID, id); err != nil {
			return err
		}
		guests := repository.NewGuestRepo(tx)
		var err error
		// Lock the affected rows before snapshotting them: a check-in that
		// commits while this runs must either land before the read or wait for
		// it, never be reverted by the per-row write below.
		if affected, err = guests.FindByTableForUpdate(ctx, weddingID, id); err != nil {
			return err
		}
		// Unseating carries the tableId group, so it goes through the shared
		// merge: the group's field_times records this operation and an older
		// queued move loses instead of re-seating the guest on a deleted table.
		now := time.Now()
		for i := range affected {
			g := &affected[i]
			candidate := *g
			candidate.TableID = nil
			candidate.SeatNum = nil
			// A stored group time ahead of now (clock skew between replicas) must
			// not win here: the table is gone, so the unseat always applies.
			// Skipping would leave a dangling table_id.
			stamp := stampGroups(g, []string{groupTableID}, now, true)
			prevUpdated := g.UpdatedAt
			mergeGuestWrite(g, &candidate, stamp, []string{groupTableID})
			// updated_at must land strictly after the previous value.
			bumpUpdatedAt(g, prevUpdated, stamp)
			if err := guests.Update(ctx, g); err != nil {
				return err
			}
		}
		return repository.NewTableRepo(tx).Delete(ctx, id, weddingID)
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrTableNotFound
		}
		return err
	}
	if len(affected) > bulkResyncThreshold && s.sseHub != nil {
		// One resync instead of a burst that would overflow every client's
		// event buffer and force the same reconnect anyway. Published off the
		// request path so a slow Redis cannot delay the response.
		s.sseHub.reconnectWedding(weddingID)
		go s.sseHub.broadcastResync(context.Background(), weddingID)
	} else {
		for i := range affected {
			s.sseHub.publishGuest("update", &affected[i], weddingID)
		}
	}
	s.sseHub.publishTablesChanged(weddingID)
	return nil
}
