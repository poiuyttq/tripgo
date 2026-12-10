package model

import "time"

type Trip struct {
	ID             string
	UserID         string
	DriverID       string
	StartLat       float64
	StartLng       float64
	EndLat         float64
	EndLng         float64
	Price          int64
	Status         string
	StartedAt      time.Time
	FinishedAt     *time.Time
	LastPositionAt *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type CreateTripCommand struct {
	CommandID string
	UserID    string
	DriverID  string
	StartLat  float64
	StartLng  float64
	EndLat    float64
	EndLng    float64
	Price     int64
	IssuedAt  time.Time
}

type TripPosition struct {
	ID         int64
	TripID     string
	Latitude   float64
	Longitude  float64
	RecordedAt time.Time
	CreatedAt  time.Time
}

type StaleTrip struct {
	ID             string
	DriverID       string
	LastPositionAt time.Time
}
