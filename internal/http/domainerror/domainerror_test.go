package domainerror

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
)

func TestProblem(t *testing.T) {
	internalErr := errors.New("database password must not be exposed")
	tests := []struct {
		name     string
		err      error
		status   int32
		code     string
		typeURI  string
		mustHide string
	}{
		{
			name:    "validation error",
			err:     &domaintrip.ValidationError{Field: "price", Reason: "must be non-negative"},
			status:  http.StatusBadRequest,
			code:    "invalid_request",
			typeURI: "https://tripgo.example/problems/invalid-request",
		},
		{
			name:    "position validation error",
			err:     &domainposition.ValidationError{Field: "coordinates.latitude", Reason: "must be between -90 and 90"},
			status:  http.StatusBadRequest,
			code:    "invalid_request",
			typeURI: "https://tripgo.example/problems/invalid-request",
		},
		{
			name:    "driver busy",
			err:     fmt.Errorf("create trip: %w", domaintrip.ErrDriverBusy),
			status:  http.StatusConflict,
			code:    "driver_busy",
			typeURI: "https://tripgo.example/problems/driver-busy",
		},
		{
			name:    "trip completed",
			err:     domaintrip.ErrTripCompleted,
			status:  http.StatusConflict,
			code:    "trip_completed",
			typeURI: "https://tripgo.example/problems/trip-completed",
		},
		{
			name:    "trip not found",
			err:     domaintrip.ErrTripNotFound,
			status:  http.StatusNotFound,
			code:    "trip_not_found",
			typeURI: "https://tripgo.example/problems/trip-not-found",
		},
		{
			name:     "internal error hides details",
			err:      internalErr,
			status:   http.StatusInternalServerError,
			code:     "internal_error",
			typeURI:  "https://tripgo.example/problems/internal-error",
			mustHide: internalErr.Error(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, problem := Problem(tt.err)
			if status != tt.status {
				t.Fatalf("status = %d, want %d", status, tt.status)
			}
			if problem.Status != tt.status {
				t.Fatalf("problem status = %d, want %d", problem.Status, tt.status)
			}
			if problem.Code != tt.code {
				t.Fatalf("problem code = %q, want %q", problem.Code, tt.code)
			}
			if problem.Type != tt.typeURI {
				t.Fatalf("problem type = %q, want %q", problem.Type, tt.typeURI)
			}
			if tt.mustHide != "" && problem.Detail != nil && strings.Contains(*problem.Detail, tt.mustHide) {
				t.Fatalf("problem detail exposes internal error: %q", *problem.Detail)
			}
		})
	}
}
