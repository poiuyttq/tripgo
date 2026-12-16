package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/poiuyttq/tripgo/internal/model"
)

func (r *TripRepository) CreatePosition(ctx context.Context, position model.TripPosition) (model.TripPosition, error) {
	const query = `
		INSERT INTO trip_positions (trip_id, latitude, longitude, recorded_at)
		VALUES ($1, $2, $3, $4)
		RETURNING id, created_at`

	err := r.queryRow(ctx, query, position.TripID, position.Latitude, position.Longitude, position.RecordedAt).
		Scan(&position.ID, &position.CreatedAt)
	if err != nil {
		return model.TripPosition{}, fmt.Errorf("insert trip position: %w", err)
	}
	return position, nil
}

func (r *TripRepository) UpdateLastPositionAt(ctx context.Context, tripID string, recordedAt time.Time) error {
	const query = `
		UPDATE trips
		SET last_position_at = CASE
			WHEN last_position_at IS NULL OR last_position_at < $2 THEN $2
			ELSE last_position_at
		END,
		updated_at = now()
		WHERE id = $1`

	result, err := r.exec(ctx, query, tripID, recordedAt)
	if err != nil {
		return fmt.Errorf("update trip last position time: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("update trip last position time: %w", pgx.ErrNoRows)
	}
	return nil
}

func (r *TripRepository) ListPositions(ctx context.Context, tripID string) ([]model.TripPosition, error) {
	const query = `
		SELECT id, trip_id, latitude, longitude, recorded_at, created_at
		FROM trip_positions
		WHERE trip_id = $1
		ORDER BY recorded_at ASC, id ASC`

	rows, err := r.query(ctx, query, tripID)
	if err != nil {
		return nil, fmt.Errorf("query trip positions: %w", err)
	}
	defer rows.Close()

	positions := make([]model.TripPosition, 0)
	for rows.Next() {
		var position model.TripPosition
		if err := rows.Scan(
			&position.ID,
			&position.TripID,
			&position.Latitude,
			&position.Longitude,
			&position.RecordedAt,
			&position.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan trip position: %w", err)
		}
		positions = append(positions, position)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate trip positions: %w", err)
	}
	return positions, nil
}

func (r *TripRepository) ListStaleTrips(ctx context.Context, staleAfter time.Duration) ([]model.StaleTrip, error) {
	const query = `
		SELECT id, driver_id, started_at AS last_position_at
		FROM trips
		WHERE status = 'active'
			AND last_position_at IS NULL
			AND started_at < now() - ($1 * interval '1 second')
		UNION ALL
		SELECT id, driver_id, last_position_at
		FROM trips
		WHERE status = 'active'
			AND last_position_at IS NOT NULL
			AND last_position_at < now() - ($1 * interval '1 second')
		ORDER BY last_position_at ASC, id ASC`

	rows, err := r.query(ctx, query, staleAfter.Seconds())
	if err != nil {
		return nil, fmt.Errorf("query stale trips: %w", err)
	}
	defer rows.Close()

	trips := make([]model.StaleTrip, 0)
	for rows.Next() {
		var trip model.StaleTrip
		if err := rows.Scan(&trip.ID, &trip.DriverID, &trip.LastPositionAt); err != nil {
			return nil, fmt.Errorf("scan stale trip: %w", err)
		}
		trips = append(trips, trip)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stale trips: %w", err)
	}
	return trips, nil
}
