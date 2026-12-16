package list

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	api "github.com/poiuyttq/tripgo/internal/generated"
	domainhttp "github.com/poiuyttq/tripgo/internal/http/response"
	triphttp "github.com/poiuyttq/tripgo/internal/http/trip"
)

func NewHandler(useCase positionLister) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tripID := chi.URLParam(r, "tripId")
		if _, err := uuid.Parse(tripID); err != nil {
			domainhttp.WriteInvalidRequest(w, "tripId must be a valid UUID", r.URL.Path)
			return
		}

		positions, err := useCase.ListPositions(r.Context(), tripID)
		if err != nil {
			domainhttp.WriteDomainError(r.Context(), w, err, r.URL.Path)
			return
		}

		response := api.TripPositionsResponse{Positions: make([]api.TripPosition, 0, len(positions))}
		for _, position := range positions {
			response.Positions = append(response.Positions, triphttp.PositionToAPI(position))
		}
		domainhttp.WriteJSON(w, http.StatusOK, response)
	}
}
