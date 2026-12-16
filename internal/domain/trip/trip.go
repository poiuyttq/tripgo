package trip

import (
	"math"
	"time"

	"github.com/google/uuid"
)

type Status string

const (
	StatusActive    Status = "active"
	StatusCompleted Status = "completed"
)

type Coordinates struct {
	Latitude  float64
	Longitude float64
}

type TripParams struct {
	ID         string
	UserID     string
	DriverID   string
	StartPoint Coordinates
	EndPoint   Coordinates
	Price      int64
	Status     Status
	StartedAt  time.Time
	FinishedAt *time.Time
}

type Trip struct {
	id         string
	userID     string
	driverID   string
	startPoint Coordinates
	endPoint   Coordinates
	price      int64
	status     Status
	startedAt  time.Time
	finishedAt *time.Time
}

func NewTrip(params TripParams) (Trip, error) {
	trip := Trip{
		id:         params.ID,
		userID:     params.UserID,
		driverID:   params.DriverID,
		startPoint: params.StartPoint,
		endPoint:   params.EndPoint,
		price:      params.Price,
		status:     params.Status,
		startedAt:  params.StartedAt,
	}
	if params.FinishedAt != nil {
		finishedAt := *params.FinishedAt
		trip.finishedAt = &finishedAt
	}

	if err := trip.validate(); err != nil {
		return Trip{}, err
	}
	return trip, nil
}

func (t Trip) Status() Status {
	return t.status
}

func (t Trip) FinishedAt() (time.Time, bool) {
	if t.finishedAt == nil {
		return time.Time{}, false
	}
	return *t.finishedAt, true
}

func (t Trip) validate() error {
	if err := validateUUID("id", t.id); err != nil {
		return err
	}
	if err := validateUUID("user_id", t.userID); err != nil {
		return err
	}
	if err := validateUUID("driver_id", t.driverID); err != nil {
		return err
	}
	if t.startedAt.IsZero() {
		return &ValidationError{Field: "started_at", Reason: requiredFieldReason}
	}
	if t.price < 0 {
		return &ValidationError{Field: "price", Reason: "must be greater than or equal to 0"}
	}
	if err := validateCoordinates("start_point", t.startPoint); err != nil {
		return err
	}
	if err := validateCoordinates("end_point", t.endPoint); err != nil {
		return err
	}

	switch t.status {
	case StatusActive:
		if t.finishedAt != nil {
			return &ValidationError{Field: "finished_at", Reason: "must be absent for an active trip"}
		}
	case StatusCompleted:
		if t.finishedAt == nil {
			return &ValidationError{Field: "finished_at", Reason: "is required for a completed trip"}
		}
	default:
		return &ValidationError{Field: "status", Reason: "must be active or completed"}
	}
	return nil
}

func validateUUID(field, value string) error {
	if value == "" {
		return &ValidationError{Field: field, Reason: requiredFieldReason}
	}
	id, err := uuid.Parse(value)
	if err != nil {
		return &ValidationError{Field: field, Reason: "must be a valid UUID"}
	}
	if id == uuid.Nil {
		return &ValidationError{Field: field, Reason: "must not be the zero UUID"}
	}
	return nil
}

func validateCoordinates(field string, coordinates Coordinates) error {
	if math.IsNaN(coordinates.Latitude) || math.IsInf(coordinates.Latitude, 0) || coordinates.Latitude < -90 || coordinates.Latitude > 90 {
		return &ValidationError{Field: field + ".latitude", Reason: "must be between -90 and 90"}
	}
	if math.IsNaN(coordinates.Longitude) || math.IsInf(coordinates.Longitude, 0) || coordinates.Longitude < -180 || coordinates.Longitude > 180 {
		return &ValidationError{Field: field + ".longitude", Reason: "must be between -180 and 180"}
	}
	return nil
}

func (t *Trip) Finish(at time.Time) error {
	switch t.status {
	case StatusCompleted:
		return ErrTripCompleted
	case StatusActive:
	default:
		return ErrTripNotActive
	}

	t.status = StatusCompleted
	finishedAt := at
	t.finishedAt = &finishedAt
	return nil
}
