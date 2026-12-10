package trip

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	tripv1 "github.com/poiuyttq/tripgo/internal/generated/trip/v1"
	"github.com/poiuyttq/tripgo/internal/model"
)

func TestServiceMethodsSucceedThroughSharedUseCases(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	finishedAt := now.Add(time.Minute)
	lastPositionAt := now.Add(30 * time.Second)
	createUseCase := &createStub{result: sampleTrip(now)}
	getUseCase := &getStub{result: sampleTrip(now)}
	finishUseCase := &finishStub{}
	positionUseCase := &positionCreateStub{result: model.TripPosition{
		ID: 42, TripID: sampleTripID, Latitude: 59.9, Longitude: 30.3, RecordedAt: now,
	}}
	listUseCase := &positionListStub{result: []model.TripPosition{
		{ID: 1, TripID: sampleTripID, RecordedAt: now.Add(-time.Minute)},
		{ID: 2, TripID: sampleTripID, RecordedAt: now},
		{ID: 3, TripID: sampleTripID, RecordedAt: now.Add(time.Minute)},
	}}
	service := NewService(createUseCase, getUseCase, finishUseCase, positionUseCase, listUseCase)

	created, err := service.CreateTrip(context.Background(), validCreateRequest())
	if err != nil {
		t.Fatalf("CreateTrip() error = %v", err)
	}
	if created.Id != createUseCase.result.ID || created.UserId != sampleUserID || created.Status != tripv1.TripStatus_TRIP_STATUS_ACTIVE {
		t.Fatalf("unexpected CreateTrip response: %+v", created)
	}
	if createUseCase.input.StartedAt.IsZero() || createUseCase.input.Price != 1450 {
		t.Errorf("unexpected model passed to CreateTrip usecase: %+v", createUseCase.input)
	}

	gotTrip, err := service.GetTrip(context.Background(), &tripv1.GetTripRequest{TripId: sampleTripID})
	if err != nil {
		t.Fatalf("GetTrip() error = %v", err)
	}
	if gotTrip.Id != sampleTripID || gotTrip.StartedAt == nil || gotTrip.FinishedAt != nil || gotTrip.LastPositionAt != nil {
		t.Fatalf("unexpected GetTrip response: %+v", gotTrip)
	}

	completed := sampleTrip(now)
	completed.Status = string(domaintrip.StatusCompleted)
	completed.FinishedAt = &finishedAt
	completed.LastPositionAt = &lastPositionAt
	getUseCase.result = completed
	finishedTrip, err := service.FinishTrip(context.Background(), &tripv1.FinishTripRequest{TripId: sampleTripID})
	if err != nil {
		t.Fatalf("FinishTrip() error = %v", err)
	}
	if !finishUseCase.called || finishedTrip.FinishedAt == nil || finishedTrip.LastPositionAt == nil {
		t.Fatalf("unexpected FinishTrip response: %+v", finishedTrip)
	}

	position, err := service.AddPosition(context.Background(), &tripv1.AddPositionRequest{
		TripId: sampleTripID,
		Coordinates: &tripv1.Coordinates{
			Latitude: 59.9, Longitude: 30.3,
		},
		RecordedAt: timestamppb.New(now),
	})
	if err != nil {
		t.Fatalf("AddPosition() error = %v", err)
	}
	if position.Id != 42 || position.TripId != sampleTripID || position.RecordedAt == nil {
		t.Fatalf("unexpected AddPosition response: %+v", position)
	}
	if positionUseCase.input.TripID != sampleTripID || positionUseCase.input.Coordinates.Latitude != 59.9 {
		t.Errorf("unexpected position passed to usecase: %+v", positionUseCase.input)
	}

	positions, err := service.ListPositions(context.Background(), &tripv1.ListPositionsRequest{
		TripId: sampleTripID, From: timestamppb.New(now.Add(-time.Second)), Limit: 1,
	})
	if err != nil {
		t.Fatalf("ListPositions() error = %v", err)
	}
	if len(positions.Positions) != 1 || positions.Positions[0].Id != 2 {
		t.Fatalf("unexpected ListPositions response: %+v", positions)
	}
	if listUseCase.tripID != sampleTripID {
		t.Errorf("ListPositions trip ID = %q, want %q", listUseCase.tripID, sampleTripID)
	}
}

func TestServiceMethodsMapDomainErrorsToGRPCCodes(t *testing.T) {
	validation := &domaintrip.ValidationError{Field: "price", Reason: "must be non-negative"}
	positionValidation := &domainposition.ValidationError{Field: "coordinates.latitude", Reason: "out of range"}
	tests := []struct {
		name string
		err  error
		code codes.Code
	}{
		{name: "validation", err: validation, code: codes.InvalidArgument},
		{name: "position validation", err: positionValidation, code: codes.InvalidArgument},
		{name: "trip not found", err: domaintrip.ErrTripNotFound, code: codes.NotFound},
		{name: "trip completed", err: domaintrip.ErrTripCompleted, code: codes.FailedPrecondition},
		{name: "driver busy", err: domaintrip.ErrDriverBusy, code: codes.AlreadyExists},
		{name: "internal", err: errors.New("database details"), code: codes.Internal},
	}
	for _, method := range []string{"CreateTrip", "GetTrip", "FinishTrip", "AddPosition", "ListPositions"} {
		for _, test := range tests {
			t.Run(method+"/"+test.name, func(t *testing.T) {
				service := serviceWithError(test.err)
				err := callMethod(service, method)
				if got := status.Code(err); got != test.code {
					t.Fatalf("%s error code = %s, want %s (error: %v)", method, got, test.code, err)
				}
				if test.code == codes.Internal && status.Convert(err).Message() != "internal server error" {
					t.Errorf("internal error message exposed details: %q", status.Convert(err).Message())
				}
			})
		}
	}
}

func TestProtoDomainConversionsHandleNilAndZeroTimes(t *testing.T) {
	trip := toProtoTrip(model.Trip{})
	if trip.StartedAt != nil || trip.FinishedAt != nil || trip.LastPositionAt != nil {
		t.Fatalf("zero trip timestamps should be absent, got %+v", trip)
	}
	position := toProtoPosition(model.TripPosition{})
	if position.RecordedAt != nil {
		t.Fatalf("zero position timestamp should be absent, got %+v", position.RecordedAt)
	}
	if _, err := tripFromCreateRequest(nil, time.Now()); err == nil {
		t.Fatal("nil create request should be rejected")
	}
	if _, err := tripFromCreateRequest(&tripv1.CreateTripRequest{}, time.Now()); err == nil {
		t.Fatal("missing coordinates should be rejected")
	}
	if _, err := positionFromAddRequest(nil, time.Now()); err == nil {
		t.Fatal("nil position request should be rejected")
	}
	if _, err := positionFromAddRequest(&tripv1.AddPositionRequest{}, time.Now()); err == nil {
		t.Fatal("missing position coordinates should be rejected")
	}
}

const (
	sampleTripID   = "11111111-1111-4111-8111-111111111111"
	sampleUserID   = "22222222-2222-4222-8222-222222222222"
	sampleDriverID = "33333333-3333-4333-8333-333333333333"
)

type createStub struct {
	input  model.Trip
	result model.Trip
	err    error
}

func (s *createStub) CreateTrip(_ context.Context, value model.Trip) (model.Trip, error) {
	s.input = value
	if s.result.ID == "" {
		s.result = value
	}
	return s.result, s.err
}

type getStub struct {
	result     model.Trip
	err        error
	ctx        context.Context
	panicValue any
}

func (s *getStub) GetTrip(ctx context.Context, _ string) (model.Trip, error) {
	s.ctx = ctx
	if s.panicValue != nil {
		panic(s.panicValue)
	}
	return s.result, s.err
}

type finishStub struct {
	called bool
	err    error
}

func (s *finishStub) FinishTrip(context.Context, string) error {
	s.called = true
	return s.err
}

type positionCreateStub struct {
	input  domainposition.Position
	result model.TripPosition
	err    error
}

func (s *positionCreateStub) CreatePosition(_ context.Context, value domainposition.Position) (model.TripPosition, error) {
	s.input = value
	return s.result, s.err
}

type positionListStub struct {
	tripID string
	result []model.TripPosition
	err    error
}

func (s *positionListStub) ListPositions(_ context.Context, tripID string) ([]model.TripPosition, error) {
	s.tripID = tripID
	return s.result, s.err
}

func serviceWithError(err error) *Service {
	create := &createStub{err: err}
	get := &getStub{err: err}
	finish := &finishStub{err: err}
	positionCreate := &positionCreateStub{err: err}
	positionList := &positionListStub{err: err}
	return NewService(create, get, finish, positionCreate, positionList)
}

func callMethod(service *Service, method string) error {
	ctx := context.Background()
	switch method {
	case "CreateTrip":
		_, err := service.CreateTrip(ctx, validCreateRequest())
		return err
	case "GetTrip":
		_, err := service.GetTrip(ctx, &tripv1.GetTripRequest{TripId: sampleTripID})
		return err
	case "FinishTrip":
		_, err := service.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: sampleTripID})
		return err
	case "AddPosition":
		_, err := service.AddPosition(ctx, &tripv1.AddPositionRequest{
			TripId:      sampleTripID,
			Coordinates: &tripv1.Coordinates{Latitude: 59.9, Longitude: 30.3},
			RecordedAt:  timestamppb.New(time.Now().UTC()),
		})
		return err
	case "ListPositions":
		_, err := service.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: sampleTripID})
		return err
	default:
		return errors.New("unknown test method")
	}
}

func validCreateRequest() *tripv1.CreateTripRequest {
	return &tripv1.CreateTripRequest{
		UserId:     sampleUserID,
		DriverId:   sampleDriverID,
		StartPoint: &tripv1.Coordinates{Latitude: 59.9, Longitude: 30.3},
		EndPoint:   &tripv1.Coordinates{Latitude: 59.8, Longitude: 30.4},
		Price:      1450,
	}
}

func sampleTrip(now time.Time) model.Trip {
	return model.Trip{
		ID: sampleTripID, UserID: sampleUserID, DriverID: sampleDriverID,
		StartLat: 59.9, StartLng: 30.3, EndLat: 59.8, EndLng: 30.4,
		Price: 1450, Status: string(domaintrip.StatusActive), StartedAt: now,
	}
}
