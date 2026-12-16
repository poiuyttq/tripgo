package trip

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	tripv1 "github.com/poiuyttq/tripgo/internal/generated/trip/v1"
	"github.com/poiuyttq/tripgo/internal/model"
)

const requiredReason = "is required"

func toProtoTrip(value model.Trip) *tripv1.Trip {
	status := tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch value.Status {
	case string(domaintrip.StatusActive):
		status = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case string(domaintrip.StatusCompleted):
		status = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}
	result := &tripv1.Trip{
		Id:       value.ID,
		UserId:   value.UserID,
		DriverId: value.DriverID,
		StartPoint: &tripv1.Coordinates{
			Latitude: value.StartLat, Longitude: value.StartLng,
		},
		EndPoint: &tripv1.Coordinates{
			Latitude: value.EndLat, Longitude: value.EndLng,
		},
		Price:     value.Price,
		Status:    status,
		StartedAt: timestampOrNil(value.StartedAt),
	}
	if value.FinishedAt != nil {
		result.FinishedAt = timestampOrNil(*value.FinishedAt)
	}
	if value.LastPositionAt != nil {
		result.LastPositionAt = timestampOrNil(*value.LastPositionAt)
	}
	return result
}

func toProtoPosition(value model.TripPosition) *tripv1.Position {
	return &tripv1.Position{
		Id:     value.ID,
		TripId: value.TripID,
		Coordinates: &tripv1.Coordinates{
			Latitude: value.Latitude, Longitude: value.Longitude,
		},
		RecordedAt: timestampOrNil(value.RecordedAt),
	}
}

func tripFromCreateRequest(request *tripv1.CreateTripRequest, now time.Time) (model.Trip, error) {
	if request == nil {
		return model.Trip{}, &domaintrip.ValidationError{Field: "request", Reason: requiredReason}
	}
	if request.StartPoint == nil {
		return model.Trip{}, &domaintrip.ValidationError{Field: "start_point", Reason: requiredReason}
	}
	if request.EndPoint == nil {
		return model.Trip{}, &domaintrip.ValidationError{Field: "end_point", Reason: requiredReason}
	}
	if _, err := uuid.Parse(request.UserId); err != nil {
		return model.Trip{}, &domaintrip.ValidationError{Field: "user_id", Reason: "must be a valid UUID"}
	}
	if _, err := uuid.Parse(request.DriverId); err != nil {
		return model.Trip{}, &domaintrip.ValidationError{Field: "driver_id", Reason: "must be a valid UUID"}
	}
	now = now.UTC()
	value := model.Trip{
		ID: uuid.NewString(), UserID: request.UserId, DriverID: request.DriverId,
		StartLat: request.StartPoint.Latitude, StartLng: request.StartPoint.Longitude,
		EndLat: request.EndPoint.Latitude, EndLng: request.EndPoint.Longitude,
		Price: request.Price, Status: string(domaintrip.StatusActive),
		StartedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	_, err := domaintrip.NewTrip(domaintrip.TripParams{
		ID: value.ID, UserID: value.UserID, DriverID: value.DriverID,
		StartPoint: domaintrip.Coordinates{Latitude: value.StartLat, Longitude: value.StartLng},
		EndPoint:   domaintrip.Coordinates{Latitude: value.EndLat, Longitude: value.EndLng},
		Price:      value.Price, Status: domaintrip.StatusActive, StartedAt: value.StartedAt,
	})
	if err != nil {
		return model.Trip{}, err
	}
	return value, nil
}

func positionFromAddRequest(request *tripv1.AddPositionRequest, now time.Time) (domainposition.Position, error) {
	if request == nil {
		return domainposition.Position{}, &domainposition.ValidationError{Field: "request", Reason: requiredReason}
	}
	if request.Coordinates == nil {
		return domainposition.Position{}, &domainposition.ValidationError{Field: "coordinates", Reason: requiredReason}
	}
	if request.RecordedAt == nil {
		return domainposition.Position{}, &domainposition.ValidationError{Field: "recorded_at", Reason: requiredReason}
	}
	if err := request.RecordedAt.CheckValid(); err != nil {
		return domainposition.Position{}, &domainposition.ValidationError{Field: "recorded_at", Reason: "must be a valid timestamp"}
	}
	return domainposition.New(
		request.TripId,
		domainposition.Coordinates{Latitude: request.Coordinates.Latitude, Longitude: request.Coordinates.Longitude},
		request.RecordedAt.AsTime(),
		now.UTC(),
	)
}

func timestampOrNil(value time.Time) *timestamppb.Timestamp {
	if value.IsZero() {
		return nil
	}
	return timestamppb.New(value)
}
