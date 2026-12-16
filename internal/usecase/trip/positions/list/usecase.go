package list

import (
	"context"
	"fmt"

	"github.com/poiuyttq/tripgo/internal/model"
)

type UseCase struct {
	positions positionRepository
}

func New(positions positionRepository) *UseCase {
	return &UseCase{positions: positions}
}

func (u *UseCase) ListPositions(ctx context.Context, tripID string) ([]model.TripPosition, error) {
	if _, err := u.positions.GetByID(ctx, tripID); err != nil {
		return nil, fmt.Errorf("get trip for route: %w", err)
	}
	return u.positions.ListPositions(ctx, tripID)
}

var _ positionLister = (*UseCase)(nil)
