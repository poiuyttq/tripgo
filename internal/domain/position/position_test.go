package position_test

import (
	"math"
	"testing"
	"time"

	"github.com/poiuyttq/tripgo/internal/domain/position"
)

const testTripID = "11111111-1111-4111-8111-111111111111"

func TestNewPositionValidation(t *testing.T) {
	now := time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)
	valid := position.Coordinates{Latitude: 59.9, Longitude: 30.3}
	tests := []struct {
		name        string
		tripID      string
		coordinates position.Coordinates
		recordedAt  time.Time
		wantErr     bool
	}{
		{name: "valid position", tripID: testTripID, coordinates: valid, recordedAt: now},
		{name: "invalid trip id", tripID: "not-a-uuid", coordinates: valid, recordedAt: now, wantErr: true},
		{name: "latitude out of range", tripID: testTripID, coordinates: position.Coordinates{Latitude: 91, Longitude: 30}, recordedAt: now, wantErr: true},
		{name: "non-finite latitude", tripID: testTripID, coordinates: position.Coordinates{Latitude: math.NaN(), Longitude: 30}, recordedAt: now, wantErr: true},
		{name: "longitude out of range", tripID: testTripID, coordinates: position.Coordinates{Latitude: 50, Longitude: 181}, recordedAt: now, wantErr: true},
		{name: "missing recorded time", tripID: testTripID, coordinates: valid, wantErr: true},
		{name: "too far in future", tripID: testTripID, coordinates: valid, recordedAt: now.Add(time.Minute + time.Nanosecond), wantErr: true},
		{name: "one minute in future is allowed", tripID: testTripID, coordinates: valid, recordedAt: now.Add(time.Minute)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := position.New(tt.tripID, tt.coordinates, tt.recordedAt, now)
			if (err != nil) != tt.wantErr {
				t.Fatalf("New() error = %v, wantErr %t", err, tt.wantErr)
			}
			if err == nil && (got.TripID != tt.tripID || got.RecordedAt != tt.recordedAt) {
				t.Fatalf("New() = %+v, want trip id %s and recorded time %s", got, tt.tripID, tt.recordedAt)
			}
		})
	}
}
