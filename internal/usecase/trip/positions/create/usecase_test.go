package create_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.uber.org/mock/gomock"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	"github.com/poiuyttq/tripgo/internal/model"
	createposition "github.com/poiuyttq/tripgo/internal/usecase/trip/positions/create"
)

const validTripID = "11111111-1111-4111-8111-111111111111"

func TestCreatePosition(t *testing.T) {
	recordedAt := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	position, err := domainposition.New(validTripID, domainposition.Coordinates{Latitude: 59.9, Longitude: 30.3}, recordedAt, recordedAt)
	if err != nil {
		t.Fatal(err)
	}
	insertFailure := errors.New("insert failed")
	updateFailure := errors.New("update failed")

	tests := []struct {
		name       string
		status     string
		getErr     error
		insertErr  error
		updateErr  error
		wantErr    error
		wantInsert bool
		wantUpdate bool
	}{
		{name: "saves active trip position", status: string(domaintrip.StatusActive), wantInsert: true, wantUpdate: true},
		{name: "rejects completed trip", status: string(domaintrip.StatusCompleted), wantErr: domaintrip.ErrTripCompleted},
		{name: "returns missing trip error", getErr: domaintrip.ErrTripNotFound, wantErr: domaintrip.ErrTripNotFound},
		{name: "does not update timestamp after insert failure", status: string(domaintrip.StatusActive), insertErr: insertFailure, wantErr: insertFailure, wantInsert: true},
		{name: "propagates timestamp update failure", status: string(domaintrip.StatusActive), updateErr: updateFailure, wantErr: updateFailure, wantInsert: true, wantUpdate: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			trips := NewMocktripRepository(controller)
			tx := NewMocktxManager(controller)
			observer := NewMockpositionObserver(controller)
			canceller := NewMockpositionCanceller(controller)
			tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
				return fn(ctx)
			})
			trips.EXPECT().GetByIDForUpdate(gomock.Any(), validTripID).Return(model.Trip{ID: validTripID, Status: tt.status}, tt.getErr)

			created := model.TripPosition{ID: 42, TripID: validTripID, Latitude: 59.9, Longitude: 30.3, RecordedAt: recordedAt}
			if tt.wantInsert {
				trips.EXPECT().CreatePosition(gomock.Any(), model.TripPosition{
					TripID: validTripID, Latitude: 59.9, Longitude: 30.3, RecordedAt: recordedAt,
				}).Return(created, tt.insertErr)
			}
			if tt.wantUpdate {
				trips.EXPECT().UpdateLastPositionAt(gomock.Any(), validTripID, recordedAt).Return(tt.updateErr)
			}
			if tt.wantErr == nil {
				observer.EXPECT().PositionSaved(gomock.Any())
				canceller.EXPECT().CancelTrip(validTripID)
			}

			useCase := createposition.New(trips, tx, observer, canceller)
			got, gotErr := useCase.CreatePosition(context.Background(), position)
			if tt.wantErr == nil && gotErr != nil {
				t.Fatalf("CreatePosition() error = %v", gotErr)
			}
			if tt.wantErr != nil && !errors.Is(gotErr, tt.wantErr) {
				t.Fatalf("CreatePosition() error = %v, want %v", gotErr, tt.wantErr)
			}
			if tt.wantErr == nil && got != created {
				t.Fatalf("CreatePosition() = %+v, want %+v", got, created)
			}
		})
	}
}
