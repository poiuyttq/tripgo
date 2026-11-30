-- +goose NO TRANSACTION

-- +goose Up

CREATE INDEX CONCURRENTLY trips_active_without_position_stale_idx
    ON trips (started_at, id)
    INCLUDE (driver_id)
    WHERE status = 'active' AND last_position_at IS NULL;

CREATE INDEX CONCURRENTLY trips_active_with_position_stale_idx
    ON trips (last_position_at, id)
    INCLUDE (driver_id)
    WHERE status = 'active' AND last_position_at IS NOT NULL;

DROP INDEX CONCURRENTLY trips_active_stale_position_cover_idx;

-- +goose Down

CREATE INDEX CONCURRENTLY trips_active_stale_position_cover_idx
    ON trips ((COALESCE(last_position_at, started_at)), id)
    INCLUDE (driver_id)
    WHERE status = 'active';

DROP INDEX CONCURRENTLY trips_active_with_position_stale_idx;
DROP INDEX CONCURRENTLY trips_active_without_position_stale_idx;
