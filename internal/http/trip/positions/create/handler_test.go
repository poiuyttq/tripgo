package create_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"go.uber.org/mock/gomock"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	api "github.com/poiuyttq/tripgo/internal/generated"
	createhandler "github.com/poiuyttq/tripgo/internal/http/trip/positions/create"
	"github.com/poiuyttq/tripgo/internal/model"
)

const (
	positionTripID     = "11111111-1111-4111-8111-111111111111"
	invalidRequestCode = "invalid_request"
)

func TestCreatePositionHandler(t *testing.T) {
	recordedAt := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	validBody := fmt.Sprintf(`{"coordinates":{"latitude":59.9,"longitude":30.3},"recorded_at":%q}`, recordedAt.Format(time.RFC3339Nano))
	internalErr := errors.New("database credentials must not be exposed")
	saved := model.TripPosition{ID: 42, TripID: positionTripID, Latitude: 59.9, Longitude: 30.3, RecordedAt: recordedAt}
	tests := []struct {
		name       string
		pathID     string
		body       string
		useCaseErr error
		wantStatus int
		wantCode   string
		call       bool
	}{
		{name: "saves position", pathID: positionTripID, body: validBody, wantStatus: http.StatusCreated, call: true},
		{name: "invalid trip id", pathID: "bad-id", body: validBody, wantStatus: http.StatusBadRequest, wantCode: invalidRequestCode},
		{name: "invalid latitude", pathID: positionTripID, body: strings.Replace(validBody, `"latitude":59.9`, `"latitude":91`, 1), wantStatus: http.StatusBadRequest, wantCode: invalidRequestCode},
		{name: "missing coordinates", pathID: positionTripID, body: `{"recorded_at":"2026-01-01T00:00:00Z"}`, wantStatus: http.StatusBadRequest, wantCode: invalidRequestCode},
		{name: "invalid timestamp", pathID: positionTripID, body: `{"coordinates":{"latitude":0,"longitude":0},"recorded_at":"not-a-time"}`, wantStatus: http.StatusBadRequest, wantCode: invalidRequestCode},
		{name: "timestamp too far in future", pathID: positionTripID, body: fmt.Sprintf(`{"coordinates":{"latitude":0,"longitude":0},"recorded_at":%q}`, time.Now().UTC().Add(2*time.Minute).Format(time.RFC3339Nano)), wantStatus: http.StatusBadRequest, wantCode: invalidRequestCode},
		{name: "rejects unknown field", pathID: positionTripID, body: strings.TrimSuffix(validBody, "}") + `,"extra":true}`, wantStatus: http.StatusBadRequest, wantCode: invalidRequestCode},
		{name: "rejects trailing JSON value", pathID: positionTripID, body: validBody + `{}`, wantStatus: http.StatusBadRequest, wantCode: invalidRequestCode},
		{name: "completed trip", pathID: positionTripID, body: validBody, useCaseErr: domaintrip.ErrTripCompleted, wantStatus: http.StatusConflict, wantCode: "trip_completed", call: true},
		{name: "hides repository failure", pathID: positionTripID, body: validBody, useCaseErr: internalErr, wantStatus: http.StatusInternalServerError, wantCode: "internal_error", call: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			useCase := NewMockpositionCreator(controller)
			if tt.call {
				useCase.EXPECT().CreatePosition(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, got domainposition.Position) (model.TripPosition, error) {
						if got.TripID != tt.pathID || got.Coordinates.Latitude != 59.9 || got.Coordinates.Longitude != 30.3 {
							t.Errorf("position passed to use case = %+v", got)
						}
						if tt.useCaseErr != nil {
							return model.TripPosition{}, tt.useCaseErr
						}
						return saved, nil
					},
				)
			}

			router := chi.NewRouter()
			router.Post("/api/v1/trips/{tripId}/positions", createhandler.NewHandler(useCase))
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/v1/trips/"+tt.pathID+"/positions", strings.NewReader(tt.body))
			router.ServeHTTP(response, request)
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
			if tt.wantStatus == http.StatusCreated {
				var body api.TripPosition
				if err := json.NewDecoder(bytes.NewReader(response.Body.Bytes())).Decode(&body); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if body.Id != saved.ID || body.TripId.String() != saved.TripID || body.RecordedAt != saved.RecordedAt {
					t.Fatalf("response position = %+v, want %+v", body, saved)
				}
				return
			}

			var problem api.Problem
			responseBody := response.Body.Bytes()
			if err := json.NewDecoder(bytes.NewReader(responseBody)).Decode(&problem); err != nil {
				t.Fatalf("decode problem response: %v", err)
			}
			if problem.Code != tt.wantCode {
				t.Fatalf("problem code = %q, want %q", problem.Code, tt.wantCode)
			}
			if tt.useCaseErr != nil && strings.Contains(string(responseBody), tt.useCaseErr.Error()) {
				t.Fatalf("problem response exposes internal error: %s", responseBody)
			}
		})
	}
}
