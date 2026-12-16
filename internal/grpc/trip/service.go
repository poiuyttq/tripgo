package trip

import (
	"context"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	tripv1 "github.com/poiuyttq/tripgo/internal/generated/trip/v1"
	"github.com/poiuyttq/tripgo/internal/model"
)

type tripCreator interface {
	CreateTrip(ctx context.Context, value model.Trip) (model.Trip, error)
}

type tripGetter interface {
	GetTrip(ctx context.Context, id string) (model.Trip, error)
}

type tripFinisher interface {
	FinishTrip(ctx context.Context, id string) error
}

type positionCreator interface {
	CreatePosition(ctx context.Context, value domainposition.Position) (model.TripPosition, error)
}

type positionLister interface {
	ListPositions(ctx context.Context, tripID string) ([]model.TripPosition, error)
}

type Service struct {
	tripv1.UnimplementedTripServiceServer
	createTrip     tripCreator
	getTrip        tripGetter
	finishTrip     tripFinisher
	createPosition positionCreator
	listPositions  positionLister
}

func NewService(createTrip tripCreator, getTrip tripGetter, finishTrip tripFinisher, createPosition positionCreator, listPositions positionLister) *Service {
	return &Service{
		createTrip: createTrip, getTrip: getTrip, finishTrip: finishTrip,
		createPosition: createPosition, listPositions: listPositions,
	}
}

func (s *Service) CreateTrip(ctx context.Context, request *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	value, err := tripFromCreateRequest(request, time.Now())
	if err != nil {
		return nil, mapError(err)
	}
	created, err := s.createTrip.CreateTrip(ctx, value)
	if err != nil {
		return nil, mapError(err)
	}
	return toProtoTrip(created), nil
}

func (s *Service) GetTrip(ctx context.Context, request *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	if request == nil {
		return nil, statusInvalidArgument("trip_id is required")
	}
	if err := validateTripID(request.TripId); err != nil {
		return nil, mapError(err)
	}
	value, err := s.getTrip.GetTrip(ctx, request.TripId)
	if err != nil {
		return nil, mapError(err)
	}
	return toProtoTrip(value), nil
}

func (s *Service) FinishTrip(ctx context.Context, request *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	if request == nil {
		return nil, statusInvalidArgument("trip_id is required")
	}
	if err := validateTripID(request.TripId); err != nil {
		return nil, mapError(err)
	}
	if err := s.finishTrip.FinishTrip(ctx, request.TripId); err != nil {
		return nil, mapError(err)
	}
	value, err := s.getTrip.GetTrip(ctx, request.TripId)
	if err != nil {
		return nil, mapError(err)
	}
	return toProtoTrip(value), nil
}

func (s *Service) AddPosition(ctx context.Context, request *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	value, err := positionFromAddRequest(request, time.Now())
	if err != nil {
		return nil, mapError(err)
	}
	created, err := s.createPosition.CreatePosition(ctx, value)
	if err != nil {
		return nil, mapError(err)
	}
	return toProtoPosition(created), nil
}

func (s *Service) ListPositions(ctx context.Context, request *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	if request == nil {
		return nil, statusInvalidArgument("trip_id is required")
	}
	if err := validateTripID(request.TripId); err != nil {
		return nil, mapError(err)
	}
	if request.Limit < 0 {
		return nil, statusInvalidArgument("limit must not be negative")
	}
	var from, to time.Time
	if request.From != nil {
		if err := request.From.CheckValid(); err != nil {
			return nil, statusInvalidArgument("from must be a valid timestamp")
		}
		from = request.From.AsTime()
	}
	if request.To != nil {
		if err := request.To.CheckValid(); err != nil {
			return nil, statusInvalidArgument("to must be a valid timestamp")
		}
		to = request.To.AsTime()
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return nil, statusInvalidArgument("from must not be after to")
	}

	positions, err := s.listPositions.ListPositions(ctx, request.TripId)
	if err != nil {
		return nil, mapError(err)
	}
	result := &tripv1.ListPositionsResponse{Positions: make([]*tripv1.Position, 0, len(positions))}
	for _, position := range positions {
		if !from.IsZero() && position.RecordedAt.Before(from) {
			continue
		}
		if !to.IsZero() && position.RecordedAt.After(to) {
			continue
		}
		result.Positions = append(result.Positions, toProtoPosition(position))
		if request.Limit > 0 && int64(len(result.Positions)) >= int64(request.Limit) {
			break
		}
	}
	return result, nil
}

func validateTripID(id string) error {
	parsed, err := uuid.Parse(id)
	if id == "" || err != nil || parsed == uuid.Nil {
		return &domaintrip.ValidationError{Field: "trip_id", Reason: "must be a valid non-zero UUID"}
	}
	return nil
}

func statusInvalidArgument(message string) error {
	return status.Error(codes.InvalidArgument, message)
}
