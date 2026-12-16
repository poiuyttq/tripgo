package create

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	domainposition "github.com/poiuyttq/tripgo/internal/domain/position"
	domainhttp "github.com/poiuyttq/tripgo/internal/http/response"
	triphttp "github.com/poiuyttq/tripgo/internal/http/trip"
)

type positionRequest struct {
	Coordinates *coordinatesInput `json:"coordinates"`
	RecordedAt  *time.Time        `json:"recorded_at"`
}

type coordinatesInput struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

func NewHandler(useCase positionCreator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tripID := chi.URLParam(r, "tripId")
		var request positionRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			domainhttp.WriteInvalidRequest(w, "Request body is invalid", r.URL.Path)
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			domainhttp.WriteInvalidRequest(w, "Request body must contain exactly one JSON value", r.URL.Path)
			return
		}
		if request.Coordinates == nil || request.Coordinates.Latitude == nil || request.Coordinates.Longitude == nil || request.RecordedAt == nil {
			domainhttp.WriteInvalidRequest(w, "coordinates.latitude, coordinates.longitude and recorded_at are required", r.URL.Path)
			return
		}

		position, err := domainposition.New(
			tripID,
			domainposition.Coordinates{
				Latitude:  *request.Coordinates.Latitude,
				Longitude: *request.Coordinates.Longitude,
			},
			*request.RecordedAt,
			time.Now().UTC(),
		)
		if err != nil {
			domainhttp.WriteDomainError(r.Context(), w, err, r.URL.Path)
			return
		}
		created, err := useCase.CreatePosition(r.Context(), position)
		if err != nil {
			domainhttp.WriteDomainError(r.Context(), w, err, r.URL.Path)
			return
		}
		domainhttp.WriteJSON(w, http.StatusCreated, triphttp.PositionToAPI(created))
	}
}
