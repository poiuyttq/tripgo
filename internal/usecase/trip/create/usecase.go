package create

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	"github.com/poiuyttq/tripgo/internal/model"
)

var errDuplicateCommand = errors.New("command already processed")

type UseCase struct {
	trips    tripRepository
	history  historyRepository
	tx       txManager
	observer tripObserver
	commands processedCommandRepository
}

func New(trips tripRepository, history historyRepository, tx txManager, observer tripObserver) *UseCase {
	return &UseCase{trips: trips, history: history, tx: tx, observer: observer}
}

func NewWithCommands(trips tripRepository, history historyRepository, tx txManager, observer tripObserver, commands processedCommandRepository) *UseCase {
	useCase := New(trips, history, tx, observer)
	useCase.commands = commands
	return useCase
}

func (u *UseCase) CreateTrip(ctx context.Context, trip model.Trip) (model.Trip, error) {
	_, err := domaintrip.NewTrip(domaintrip.TripParams{
		ID:       trip.ID,
		UserID:   trip.UserID,
		DriverID: trip.DriverID,
		StartPoint: domaintrip.Coordinates{
			Latitude:  trip.StartLat,
			Longitude: trip.StartLng,
		},
		EndPoint: domaintrip.Coordinates{
			Latitude:  trip.EndLat,
			Longitude: trip.EndLng,
		},
		Price:      trip.Price,
		Status:     domaintrip.Status(trip.Status),
		StartedAt:  trip.StartedAt,
		FinishedAt: trip.FinishedAt,
	})
	if err != nil {
		return model.Trip{}, err
	}

	_, err = u.createTrip(ctx, trip, "")
	if err != nil {
		return model.Trip{}, err
	}
	return trip, nil
}

func (u *UseCase) CreateTripFromCommand(ctx context.Context, command model.CreateTripCommand) (bool, error) {
	if u.commands == nil {
		return false, errors.New("processed command repository is not configured")
	}
	if _, err := uuid.Parse(command.CommandID); err != nil {
		return false, &domaintrip.ValidationError{Field: "command_id", Reason: "must be a valid UUID"}
	}
	if command.IssuedAt.IsZero() {
		return false, &domaintrip.ValidationError{Field: "issued_at", Reason: "is required"}
	}

	now := time.Now().UTC()
	trip := model.Trip{
		ID:        uuid.NewString(),
		UserID:    command.UserID,
		DriverID:  command.DriverID,
		StartLat:  command.StartLat,
		StartLng:  command.StartLng,
		EndLat:    command.EndLat,
		EndLng:    command.EndLng,
		Price:     command.Price,
		Status:    string(domaintrip.StatusActive),
		StartedAt: now,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := domaintrip.NewTrip(domaintrip.TripParams{
		ID:       trip.ID,
		UserID:   trip.UserID,
		DriverID: trip.DriverID,
		StartPoint: domaintrip.Coordinates{
			Latitude: trip.StartLat, Longitude: trip.StartLng,
		},
		EndPoint: domaintrip.Coordinates{
			Latitude: trip.EndLat, Longitude: trip.EndLng,
		},
		Price: trip.Price, Status: domaintrip.Status(trip.Status), StartedAt: trip.StartedAt,
	}); err != nil {
		return false, err
	}
	return u.createTrip(ctx, trip, command.CommandID)
}

func (u *UseCase) createTrip(ctx context.Context, trip model.Trip, commandID string) (bool, error) {
	duplicate := false
	err := u.tx.Do(ctx, func(ctx context.Context) error {
		if commandID != "" {
			processed, err := u.commands.Exists(ctx, commandID)
			if err != nil {
				return fmt.Errorf("check processed command: %w", err)
			}
			if processed {
				duplicate = true
				return errDuplicateCommand
			}
		}

		_, exists, err := u.trips.GetActiveByDriverID(ctx, trip.DriverID)
		if err != nil {
			return fmt.Errorf("check active trip: %w", err)
		}
		if exists {
			return domaintrip.ErrDriverBusy
		}

		if err := u.trips.Create(ctx, trip); err != nil {
			return fmt.Errorf("create trip: %w", err)
		}

		history := model.TripStatusHistory{
			TripID:    trip.ID,
			ToStatus:  trip.Status,
			ChangedAt: time.Now().UTC(),
		}
		if err := u.history.Add(ctx, history); err != nil {
			return fmt.Errorf("create trip status history: %w", err)
		}
		if commandID != "" {
			inserted, err := u.commands.MarkProcessed(ctx, commandID, trip.ID)
			if err != nil {
				return fmt.Errorf("mark command as processed: %w", err)
			}
			if !inserted {
				duplicate = true
				return errDuplicateCommand
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errDuplicateCommand) {
			return true, nil
		}
		return false, err
	}

	u.observer.TripCreated(ctx, trip.ID)
	return duplicate, nil
}
