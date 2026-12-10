package finish

import (
	"context"
	"fmt"
	"time"

	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	"github.com/poiuyttq/tripgo/internal/model"
)

type UseCase struct {
	trips     tripRepository
	history   historyRepository
	tx        txManager
	observer  tripObserver
	publisher tripEventPublisher
}

func New(trips tripRepository, history historyRepository, tx txManager, observer tripObserver) *UseCase {
	return &UseCase{trips: trips, history: history, tx: tx, observer: observer}
}

func NewWithPublisher(trips tripRepository, history historyRepository, tx txManager, observer tripObserver, publisher tripEventPublisher) *UseCase {
	useCase := New(trips, history, tx, observer)
	useCase.publisher = publisher
	return useCase
}

func (u *UseCase) FinishTrip(ctx context.Context, tripID string) error {
	var finishedTrip model.Trip
	err := u.tx.Do(ctx, func(ctx context.Context) error {
		current, err := u.trips.GetByIDForUpdate(ctx, tripID)
		if err != nil {
			return fmt.Errorf("get trip: %w", err)
		}

		entity, err := domaintrip.NewTrip(domaintrip.TripParams{
			ID:       current.ID,
			UserID:   current.UserID,
			DriverID: current.DriverID,
			StartPoint: domaintrip.Coordinates{
				Latitude:  current.StartLat,
				Longitude: current.StartLng,
			},
			EndPoint: domaintrip.Coordinates{
				Latitude:  current.EndLat,
				Longitude: current.EndLng,
			},
			Price:      current.Price,
			Status:     domaintrip.Status(current.Status),
			StartedAt:  current.StartedAt,
			FinishedAt: current.FinishedAt,
		})
		if err != nil {
			return err
		}
		finishedAt := time.Now().UTC()
		if err := entity.Finish(finishedAt); err != nil {
			return err
		}

		if err := u.trips.Finish(ctx, tripID, finishedAt); err != nil {
			return fmt.Errorf("finish trip: %w", err)
		}

		fromStatus := current.Status
		history := model.TripStatusHistory{
			TripID:     current.ID,
			FromStatus: &fromStatus,
			ToStatus:   string(entity.Status()),
			ChangedAt:  finishedAt,
		}
		if err := u.history.Add(ctx, history); err != nil {
			return fmt.Errorf("write trip status history: %w", err)
		}
		finishedTrip = current
		finishedTrip.Status = string(entity.Status())
		finishedTrip.FinishedAt = &finishedAt
		return nil
	})
	if err != nil {
		return err
	}
	if u.publisher != nil {
		_ = u.publisher.PublishTripCompleted(ctx, finishedTrip)
	}
	u.observer.TripCompleted(ctx, tripID)
	return nil
}
