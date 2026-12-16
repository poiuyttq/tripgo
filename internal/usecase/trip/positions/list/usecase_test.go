package list_test

import (
	"context"
	"errors"
	"testing"

	"go.uber.org/mock/gomock"

	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	"github.com/poiuyttq/tripgo/internal/model"
	listpositions "github.com/poiuyttq/tripgo/internal/usecase/trip/positions/list"
)

func TestListPositions(t *testing.T) {
	listFailure := errors.New("list failed")
	tests := []struct {
		name    string
		getErr  error
		listErr error
		wantErr error
	}{
		{name: "lists existing trip positions"},
		{name: "returns missing trip error", getErr: domaintrip.ErrTripNotFound, wantErr: domaintrip.ErrTripNotFound},
		{name: "propagates repository error", listErr: listFailure, wantErr: listFailure},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			repository := NewMockpositionRepository(controller)
			repository.EXPECT().GetByID(gomock.Any(), "11111111-1111-4111-8111-111111111111").
				Return(model.Trip{ID: "11111111-1111-4111-8111-111111111111"}, tt.getErr)
			positions := []model.TripPosition{{ID: 10, TripID: "11111111-1111-4111-8111-111111111111"}}
			if tt.getErr == nil {
				repository.EXPECT().ListPositions(gomock.Any(), "11111111-1111-4111-8111-111111111111").
					Return(positions, tt.listErr)
			}

			useCase := listpositions.New(repository)
			got, err := useCase.ListPositions(context.Background(), "11111111-1111-4111-8111-111111111111")
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("ListPositions() error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ListPositions() error = %v", err)
			}
			if len(got) != 1 || got[0] != positions[0] {
				t.Fatalf("ListPositions() = %+v, want %+v", got, positions)
			}
		})
	}
}
