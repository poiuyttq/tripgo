package create

//go:generate go tool mockgen -source contract.go -destination mocks_test.go -package create_test

import (
	"context"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	"github.com/poiuyttq/tripgo/internal/model"
)

type positionCreator interface {
	CreatePosition(ctx context.Context, position domainposition.Position) (model.TripPosition, error)
}
