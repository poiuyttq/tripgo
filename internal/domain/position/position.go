package position

import (
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
)

type Coordinates struct {
	Latitude  float64
	Longitude float64
}

type Position struct {
	TripID      string
	Coordinates Coordinates
	RecordedAt  time.Time
}

type ValidationError struct {
	Field  string
	Reason string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.Reason)
}

func New(tripID string, coordinates Coordinates, recordedAt, now time.Time) (Position, error) {
	if _, err := uuid.Parse(tripID); err != nil {
		return Position{}, &ValidationError{Field: "tripId", Reason: "must be a valid UUID"}
	}
	if math.IsNaN(coordinates.Latitude) || math.IsInf(coordinates.Latitude, 0) || coordinates.Latitude < -90 || coordinates.Latitude > 90 {
		return Position{}, &ValidationError{Field: "coordinates.latitude", Reason: "must be between -90 and 90"}
	}
	if math.IsNaN(coordinates.Longitude) || math.IsInf(coordinates.Longitude, 0) || coordinates.Longitude < -180 || coordinates.Longitude > 180 {
		return Position{}, &ValidationError{Field: "coordinates.longitude", Reason: "must be between -180 and 180"}
	}
	if recordedAt.IsZero() {
		return Position{}, &ValidationError{Field: "recorded_at", Reason: "is required"}
	}
	if recordedAt.After(now.Add(time.Minute)) {
		return Position{}, &ValidationError{Field: "recorded_at", Reason: "must not be more than one minute in the future"}
	}
	return Position{TripID: tripID, Coordinates: coordinates, RecordedAt: recordedAt}, nil
}
