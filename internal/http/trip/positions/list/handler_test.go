package list_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"go.uber.org/mock/gomock"

	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	api "github.com/poiuyttq/tripgo/internal/generated"
	listhandler "github.com/poiuyttq/tripgo/internal/http/trip/positions/list"
	"github.com/poiuyttq/tripgo/internal/model"
)

const listTripID = "11111111-1111-4111-8111-111111111111"

func TestListPositionsHandler(t *testing.T) {
	tests := []struct {
		name       string
		pathID     string
		positions  []model.TripPosition
		useCaseErr error
		wantStatus int
		wantCode   string
		call       bool
	}{
		{name: "lists positions in repository order", pathID: listTripID, positions: []model.TripPosition{
			{ID: 1, TripID: listTripID, RecordedAt: testRecordedAt(1)},
			{ID: 2, TripID: listTripID, RecordedAt: testRecordedAt(2)},
		}, wantStatus: http.StatusOK, call: true},
		{name: "empty route is an empty array", pathID: listTripID, positions: []model.TripPosition{}, wantStatus: http.StatusOK, call: true},
		{name: "invalid trip id", pathID: "bad-id", wantStatus: http.StatusBadRequest, wantCode: "invalid_request"},
		{name: "maps missing trip", pathID: listTripID, useCaseErr: domaintrip.ErrTripNotFound, wantStatus: http.StatusNotFound, wantCode: "trip_not_found", call: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			useCase := NewMockpositionLister(controller)
			if tt.call {
				useCase.EXPECT().ListPositions(gomock.Any(), tt.pathID).DoAndReturn(
					func(_ context.Context, _ string) ([]model.TripPosition, error) {
						return tt.positions, tt.useCaseErr
					},
				)
			}

			router := chi.NewRouter()
			router.Get("/api/v1/trips/{tripId}/positions", listhandler.NewHandler(useCase))
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/trips/"+tt.pathID+"/positions", nil))
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
			if tt.wantStatus != http.StatusOK {
				var problem api.Problem
				if err := json.NewDecoder(bytes.NewReader(response.Body.Bytes())).Decode(&problem); err != nil {
					t.Fatalf("decode problem response: %v", err)
				}
				if problem.Code != tt.wantCode {
					t.Fatalf("problem code = %q, want %q", problem.Code, tt.wantCode)
				}
				return
			}

			var body api.TripPositionsResponse
			if err := json.NewDecoder(bytes.NewReader(response.Body.Bytes())).Decode(&body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(body.Positions) != len(tt.positions) {
				t.Fatalf("positions length = %d, want %d", len(body.Positions), len(tt.positions))
			}
			for index, position := range tt.positions {
				if body.Positions[index].Id != position.ID {
					t.Errorf("positions[%d].id = %d, want %d", index, body.Positions[index].Id, position.ID)
				}
			}
			if tt.positions != nil && body.Positions == nil {
				t.Fatal("empty positions response must be a non-nil JSON array")
			}
		})
	}
}

func testRecordedAt(second int) time.Time {
	return time.Date(2026, time.November, 29, 12, 0, second, 0, time.UTC)
}
