package create

import (
	"context"
	"fmt"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	"github.com/poiuyttq/tripgo/internal/model"
)

type UseCase struct {
	trips     tripRepository
	tx        txManager
	observer  positionObserver
	canceller positionCanceller
}

func New(trips tripRepository, tx txManager, observer positionObserver, canceller positionCanceller) *UseCase {
	return &UseCase{trips: trips, tx: tx, observer: observer, canceller: canceller}
}

func (u *UseCase) CreatePosition(ctx context.Context, position domainposition.Position) (model.TripPosition, error) {
	var created model.TripPosition
	err := u.tx.Do(ctx, func(ctx context.Context) error {
		trip, err := u.trips.GetByIDForUpdate(ctx, position.TripID)
		if err != nil {
			return fmt.Errorf("get trip for position: %w", err)
		}
		switch trip.Status {
		case string(domaintrip.StatusActive):
		case string(domaintrip.StatusCompleted):
			return domaintrip.ErrTripCompleted
		default:
			return domaintrip.ErrTripNotActive
		}

		created, err = u.trips.CreatePosition(ctx, model.TripPosition{
			TripID:     position.TripID,
			Latitude:   position.Coordinates.Latitude,
			Longitude:  position.Coordinates.Longitude,
			RecordedAt: position.RecordedAt,
		})
		if err != nil {
			return fmt.Errorf("save trip position: %w", err)
		}
		if err := u.trips.UpdateLastPositionAt(ctx, position.TripID, position.RecordedAt); err != nil {
			return fmt.Errorf("update trip position timestamp: %w", err)
		}
		return nil
	})
	if err != nil {
		return model.TripPosition{}, err
	}
	u.observer.PositionSaved(ctx)
	u.canceller.CancelTrip(position.TripID)
	return created, nil
}

var _ positionCreator = (*UseCase)(nil)
