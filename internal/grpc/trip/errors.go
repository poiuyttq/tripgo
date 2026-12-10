package trip

import (
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
)

func mapError(err error) error {
	if err == nil {
		return nil
	}
	var tripValidation *domaintrip.ValidationError
	var positionValidation *domainposition.ValidationError
	switch {
	case errors.As(err, &tripValidation):
		return status.Error(codes.InvalidArgument, tripValidation.Error())
	case errors.As(err, &positionValidation):
		return status.Error(codes.InvalidArgument, positionValidation.Error())
	case errors.Is(err, domaintrip.ErrTripNotFound):
		return status.Error(codes.NotFound, "trip not found")
	case errors.Is(err, domaintrip.ErrTripCompleted):
		return status.Error(codes.FailedPrecondition, "trip is completed")
	case errors.Is(err, domaintrip.ErrDriverBusy):
		return status.Error(codes.AlreadyExists, "driver already has an active trip")
	default:
		return status.Error(codes.Internal, "internal server error")
	}
}
