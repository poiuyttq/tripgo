-- +goose NO TRANSACTION

-- +goose Up

CREATE INDEX CONCURRENTLY trips_active_stale_position_cover_idx
    ON trips ((COALESCE(last_position_at, started_at)), id)
    INCLUDE (driver_id)
    WHERE status = 'active';

DROP INDEX CONCURRENTLY trips_active_stale_position_idx;

-- +goose Down

CREATE INDEX CONCURRENTLY trips_active_stale_position_idx
    ON trips ((COALESCE(last_position_at, started_at)), id)
    WHERE status = 'active';

DROP INDEX CONCURRENTLY trips_active_stale_position_cover_idx;
