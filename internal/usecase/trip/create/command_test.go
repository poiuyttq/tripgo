package create_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.uber.org/mock/gomock"

	"github.com/poiuyttq/tripgo/internal/domain/trip"
	"github.com/poiuyttq/tripgo/internal/model"
	create "github.com/poiuyttq/tripgo/internal/usecase/trip/create"
)

const activeTripStatus = "active"

func TestCreateTripFromCommandIsTransactionalAndIdempotent(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(*testing.T, *MocktripRepository, *MockhistoryRepository, *MocktxManager, *MocktripObserver, *MockprocessedCommandRepository)
		wantDup bool
		wantErr error
	}{
		{
			name: "creates trip and records command atomically",
			setup: func(t *testing.T, trips *MocktripRepository, history *MockhistoryRepository, tx *MocktxManager, observer *MocktripObserver, commands *MockprocessedCommandRepository) {
				tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runTransaction)
				commands.EXPECT().Exists(gomock.Any(), "44444444-4444-4444-8444-444444444444").Return(false, nil)
				trips.EXPECT().GetActiveByDriverID(gomock.Any(), "33333333-3333-4333-8333-333333333333").Return(model.Trip{}, false, nil)
				var createdID string
				trips.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, value model.Trip) error {
					createdID = value.ID
					if value.Status != activeTripStatus || value.StartedAt.IsZero() || value.Price != 1450 {
						t.Errorf("unexpected created trip: %+v", value)
					}
					return nil
				})
				history.EXPECT().Add(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, value model.TripStatusHistory) error {
					if value.TripID != createdID || value.ToStatus != activeTripStatus {
						t.Errorf("unexpected trip history: %+v", value)
					}
					return nil
				})
				commands.EXPECT().MarkProcessed(gomock.Any(), "44444444-4444-4444-8444-444444444444", gomock.Any()).DoAndReturn(func(_ context.Context, _, tripID string) (bool, error) {
					if tripID != createdID {
						t.Errorf("processed command trip ID = %q, want %q", tripID, createdID)
					}
					return true, nil
				})
				observer.EXPECT().TripCreated(gomock.Any(), gomock.Any()).Do(func(_ context.Context, id string) {
					if id != createdID {
						t.Errorf("observed trip ID = %q, want %q", id, createdID)
					}
				})
			},
		},
		{
			name: "returns duplicate without creating another trip",
			setup: func(_ *testing.T, _ *MocktripRepository, _ *MockhistoryRepository, tx *MocktxManager, _ *MocktripObserver, commands *MockprocessedCommandRepository) {
				tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runTransaction)
				commands.EXPECT().Exists(gomock.Any(), "44444444-4444-4444-8444-444444444444").Return(true, nil)
			},
			wantDup: true,
		},
		{
			name: "rolls back trip when inbox insert reports duplicate",
			setup: func(_ *testing.T, trips *MocktripRepository, history *MockhistoryRepository, tx *MocktxManager, _ *MocktripObserver, commands *MockprocessedCommandRepository) {
				tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runTransaction)
				commands.EXPECT().Exists(gomock.Any(), "44444444-4444-4444-8444-444444444444").Return(false, nil)
				trips.EXPECT().GetActiveByDriverID(gomock.Any(), "33333333-3333-4333-8333-333333333333").Return(model.Trip{}, false, nil)
				trips.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
				history.EXPECT().Add(gomock.Any(), gomock.Any()).Return(nil)
				commands.EXPECT().MarkProcessed(gomock.Any(), "44444444-4444-4444-8444-444444444444", gomock.Any()).Return(false, nil)
			},
			wantDup: true,
		},
		{
			name: "returns driver busy for a new command",
			setup: func(_ *testing.T, trips *MocktripRepository, _ *MockhistoryRepository, tx *MocktxManager, _ *MocktripObserver, commands *MockprocessedCommandRepository) {
				tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runTransaction)
				commands.EXPECT().Exists(gomock.Any(), "44444444-4444-4444-8444-444444444444").Return(false, nil)
				trips.EXPECT().GetActiveByDriverID(gomock.Any(), "33333333-3333-4333-8333-333333333333").Return(model.Trip{}, true, nil)
			},
			wantErr: trip.ErrDriverBusy,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			trips := NewMocktripRepository(controller)
			history := NewMockhistoryRepository(controller)
			tx := NewMocktxManager(controller)
			observer := NewMocktripObserver(controller)
			commands := NewMockprocessedCommandRepository(controller)
			tt.setup(t, trips, history, tx, observer, commands)

			duplicate, err := create.NewWithCommands(trips, history, tx, observer, commands).CreateTripFromCommand(context.Background(), validCommand())
			if duplicate != tt.wantDup || !errors.Is(err, tt.wantErr) {
				t.Fatalf("CreateTripFromCommand() = (%t, %v), want (%t, %v)", duplicate, err, tt.wantDup, tt.wantErr)
			}
		})
	}
}

func TestCreateTripFromCommandRejectsInvalidCommandID(t *testing.T) {
	controller := gomock.NewController(t)
	trips := NewMocktripRepository(controller)
	history := NewMockhistoryRepository(controller)
	tx := NewMocktxManager(controller)
	observer := NewMocktripObserver(controller)
	commands := NewMockprocessedCommandRepository(controller)
	command := validCommand()
	command.CommandID = "invalid"

	_, err := create.NewWithCommands(trips, history, tx, observer, commands).CreateTripFromCommand(context.Background(), command)
	var validationErr *trip.ValidationError
	if !errors.As(err, &validationErr) || validationErr.Field != "command_id" {
		t.Fatalf("CreateTripFromCommand() error = %v, want command_id validation error", err)
	}
}

func validCommand() model.CreateTripCommand {
	return model.CreateTripCommand{
		CommandID: "44444444-4444-4444-8444-444444444444",
		UserID:    "22222222-2222-4222-8222-222222222222",
		DriverID:  "33333333-3333-4333-8333-333333333333",
		StartLat:  59.9, StartLng: 30.3, EndLat: 59.8, EndLng: 30.4,
		Price: 1450, IssuedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
	}
}
