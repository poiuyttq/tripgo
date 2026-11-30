package trip_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/poiuyttq/tripgo/internal/domain/trip"
)

func TestTripFinish(t *testing.T) {
	finishedAt := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name         string
		status       trip.Status
		wantErr      error
		wantStatus   trip.Status
		wantFinished bool
	}{
		{
			name:         "active trip finishes",
			status:       trip.StatusActive,
			wantStatus:   trip.StatusCompleted,
			wantFinished: true,
		},
		{
			name:         "completed trip cannot finish again",
			status:       trip.StatusCompleted,
			wantErr:      trip.ErrTripCompleted,
			wantStatus:   trip.StatusCompleted,
			wantFinished: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			params := validTripParams(finishedAt)
			params.Status = tt.status
			if tt.status == trip.StatusCompleted {
				params.FinishedAt = &finishedAt
			}
			entity, err := trip.NewTrip(params)
			if err != nil {
				t.Fatalf("NewTrip() error = %v", err)
			}
			err = entity.Finish(finishedAt)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Finish() error = %v, want %v", err, tt.wantErr)
			}
			if entity.Status() != tt.wantStatus {
				t.Fatalf("status = %q, want %q", entity.Status(), tt.wantStatus)
			}
			gotFinishedAt, hasFinishedAt := entity.FinishedAt()
			if hasFinishedAt != tt.wantFinished {
				t.Fatalf("finished timestamp present = %t, want %t", hasFinishedAt, tt.wantFinished)
			}
			if hasFinishedAt && !gotFinishedAt.Equal(finishedAt) {
				t.Fatalf("finished timestamp = %v, want %v", gotFinishedAt, finishedAt)
			}
		})
	}
}

func TestTripFinishRejectsUninitializedTrip(t *testing.T) {
	var entity trip.Trip
	if err := entity.Finish(time.Now()); !errors.Is(err, trip.ErrTripNotActive) {
		t.Fatalf("Finish() error = %v, want %v", err, trip.ErrTripNotActive)
	}
}

func TestNewTrip(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		mutate    func(*trip.TripParams)
		wantField string
	}{
		{name: "active trip is valid"},
		{name: "completed trip with timestamp is valid", mutate: func(params *trip.TripParams) {
			finishedAt := params.StartedAt.Add(time.Minute)
			params.Status = trip.StatusCompleted
			params.FinishedAt = &finishedAt
		}},
		{name: "coordinate boundaries are inclusive", mutate: func(params *trip.TripParams) {
			params.StartPoint = trip.Coordinates{Latitude: 90, Longitude: -180}
			params.EndPoint = trip.Coordinates{Latitude: -90, Longitude: 180}
		}},
		{name: "id is required", mutate: func(params *trip.TripParams) { params.ID = "" }, wantField: "id"},
		{name: "id must be a UUID", mutate: func(params *trip.TripParams) { params.ID = "not-a-uuid" }, wantField: "id"},
		{name: "id cannot be zero UUID", mutate: func(params *trip.TripParams) { params.ID = uuidZero }, wantField: "id"},
		{name: "user id is required", mutate: func(params *trip.TripParams) { params.UserID = "" }, wantField: "user_id"},
		{name: "user id must be a UUID", mutate: func(params *trip.TripParams) { params.UserID = "not-a-uuid" }, wantField: "user_id"},
		{name: "driver id is required", mutate: func(params *trip.TripParams) { params.DriverID = "" }, wantField: "driver_id"},
		{name: "driver id cannot be zero UUID", mutate: func(params *trip.TripParams) { params.DriverID = uuidZero }, wantField: "driver_id"},
		{name: "started at is required", mutate: func(params *trip.TripParams) { params.StartedAt = time.Time{} }, wantField: "started_at"},
		{name: "price cannot be negative", mutate: func(params *trip.TripParams) { params.Price = -1 }, wantField: "price"},
		{name: "start latitude is bounded", mutate: func(params *trip.TripParams) { params.StartPoint.Latitude = 91 }, wantField: "start_point.latitude"},
		{name: "start latitude cannot be NaN", mutate: func(params *trip.TripParams) { params.StartPoint.Latitude = math.NaN() }, wantField: "start_point.latitude"},
		{name: "end longitude is bounded", mutate: func(params *trip.TripParams) { params.EndPoint.Longitude = -181 }, wantField: "end_point.longitude"},
		{name: "end longitude cannot be infinite", mutate: func(params *trip.TripParams) { params.EndPoint.Longitude = math.Inf(1) }, wantField: "end_point.longitude"},
		{name: "active trip cannot have finished timestamp", mutate: func(params *trip.TripParams) { params.FinishedAt = &now }, wantField: "finished_at"},
		{name: "completed trip requires finished timestamp", mutate: func(params *trip.TripParams) { params.Status = trip.StatusCompleted }, wantField: "finished_at"},
		{name: "status must be known", mutate: func(params *trip.TripParams) { params.Status = "cancelled" }, wantField: "status"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			params := validTripParams(now)
			if tt.mutate != nil {
				tt.mutate(&params)
			}

			entity, err := trip.NewTrip(params)
			if tt.wantField == "" {
				if err != nil {
					t.Fatalf("NewTrip() error = %v, want nil", err)
				}
				if entity.Status() != params.Status {
					t.Fatalf("status = %q, want %q", entity.Status(), params.Status)
				}
				return
			}

			var validationErr *trip.ValidationError
			if !errors.As(err, &validationErr) {
				t.Fatalf("NewTrip() error = %v, want *ValidationError", err)
			}
			if validationErr.Field != tt.wantField {
				t.Fatalf("validation field = %q, want %q", validationErr.Field, tt.wantField)
			}
		})
	}
}

const uuidZero = "00000000-0000-0000-0000-000000000000"

func validTripParams(startedAt time.Time) trip.TripParams {
	return trip.TripParams{
		ID:       "11111111-1111-4111-8111-111111111111",
		UserID:   "22222222-2222-4222-8222-222222222222",
		DriverID: "33333333-3333-4333-8333-333333333333",
		StartPoint: trip.Coordinates{
			Latitude:  59.9,
			Longitude: 30.3,
		},
		EndPoint: trip.Coordinates{
			Latitude:  59.8,
			Longitude: 30.4,
		},
		Price:     1450,
		Status:    trip.StatusActive,
		StartedAt: startedAt,
	}
}
