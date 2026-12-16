package create

//go:generate go tool mockgen -source contract.go -destination mocks_test.go -package create_test

import (
	"context"
	"time"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	"github.com/poiuyttq/tripgo/internal/model"
)

type tripRepository interface {
	GetByIDForUpdate(ctx context.Context, id string) (model.Trip, error)
	CreatePosition(ctx context.Context, position model.TripPosition) (model.TripPosition, error)
	UpdateLastPositionAt(ctx context.Context, tripID string, recordedAt time.Time) error
}

type txManager interface {
	Do(ctx context.Context, fn func(ctx context.Context) error) error
}

type positionObserver interface {
	PositionSaved(ctx context.Context)
}

type positionCanceller interface {
	CancelTrip(tripID string)
}

type positionCreator interface {
	CreatePosition(ctx context.Context, position domainposition.Position) (model.TripPosition, error)
}
