package list

//go:generate go tool mockgen -source contract.go -destination mocks_test.go -package list_test

import (
	"context"

	"github.com/poiuyttq/tripgo/internal/model"
)

type positionLister interface {
	ListPositions(ctx context.Context, tripID string) ([]model.TripPosition, error)
}
