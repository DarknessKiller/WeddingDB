package services

import (
	"context"

	"weddingdb/internal/models"
	"weddingdb/internal/repository"

	"github.com/google/uuid"
)

type LayoutService struct {
	layoutRepo *repository.LayoutRepo
	sseHub     *SSEHub
}

func NewLayoutService(lr *repository.LayoutRepo, sseHub *SSEHub) *LayoutService {
	return &LayoutService{layoutRepo: lr, sseHub: sseHub}
}

func (s *LayoutService) Elements(ctx context.Context, weddingID uuid.UUID) ([]models.HallElement, error) {
	return s.layoutRepo.ElementsByWedding(ctx, weddingID)
}

// Save replaces the layout in one transaction: the stored elements are read and
// reconciled under the same lock as the write, so a concurrent save cannot
// duplicate or drop an element. knownElementIDs is the editor's baseline: stored
// elements outside it were added by another device and survive the save.
func (s *LayoutService) Save(
	ctx context.Context,
	weddingID uuid.UUID,
	hallWidth, hallHeight int,
	tables []models.TableUpdate,
	incoming []models.HallElement,
	knownElementIDs []uuid.UUID,
) error {
	if err := s.layoutRepo.SaveLayout(ctx, weddingID, hallWidth, hallHeight, tables, incoming, knownElementIDs, MaxLayoutElements); err != nil {
		return err
	}
	// The save can rename, move, resize and add tables, so clients refetch both.
	s.sseHub.publishTablesChanged(weddingID)
	return nil
}
