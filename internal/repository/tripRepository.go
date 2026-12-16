package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	"github.com/poiuyttq/tripgo/internal/infra/postgres/transaction"
	"github.com/poiuyttq/tripgo/internal/model"
)

type TripRepository struct {
	pool *pgxpool.Pool
}

func NewTripRepository(pool *pgxpool.Pool) *TripRepository {
	return &TripRepository{pool: pool}
}

func (r *TripRepository) exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if tx := transaction.TxFromContext(ctx); tx != nil {
		return tx.Exec(ctx, query, args...)
	}
	return r.pool.Exec(ctx, query, args...)
}

func (r *TripRepository) queryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if tx := transaction.TxFromContext(ctx); tx != nil {
		return tx.QueryRow(ctx, query, args...)
	}
	return r.pool.QueryRow(ctx, query, args...)
}

func (r *TripRepository) query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	if tx := transaction.TxFromContext(ctx); tx != nil {
		return tx.Query(ctx, query, args...)
	}
	return r.pool.Query(ctx, query, args...)
}

func (r *TripRepository) Create(ctx context.Context, trip model.Trip) error {
	queryBuilder := squirrel.StatementBuilder.PlaceholderFormat(squirrel.Dollar)
	query, args, err := queryBuilder.
		Insert("trips").
		Columns(
			"id",
			"user_id",
			"driver_id",
			"start_latitude",
			"start_longitude",
			"end_latitude",
			"end_longitude",
			"price",
			"status",
			"started_at",
			"finished_at",
			"last_position_at",
			"created_at",
			"updated_at",
		).
		Values(
			trip.ID,
			trip.UserID,
			trip.DriverID,
			trip.StartLat,
			trip.StartLng,
			trip.EndLat,
			trip.EndLng,
			trip.Price,
			trip.Status,
			trip.StartedAt,
			trip.FinishedAt,
			trip.LastPositionAt,
			trip.CreatedAt,
			trip.UpdatedAt,
		).
		ToSql()
	if err != nil {
		return fmt.Errorf("build create trip query: %w", err)
	}

	if _, err := r.exec(ctx, query, args...); err != nil {
		if isUniqueViolation(err) {
			return domaintrip.ErrDriverBusy
		}
		return fmt.Errorf("insert trip: %w", err)
	}
	return nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}

	return false
}

func (r *TripRepository) GetByID(ctx context.Context, id string) (model.Trip, error) {
	return r.getByID(ctx, id, false)
}

func (r *TripRepository) GetByIDForUpdate(ctx context.Context, id string) (model.Trip, error) {
	return r.getByID(ctx, id, true)
}

func (r *TripRepository) getByID(ctx context.Context, id string, forUpdate bool) (model.Trip, error) {
	var trip model.Trip
	queryBuilder := squirrel.StatementBuilder.PlaceholderFormat(squirrel.Dollar)
	selectBuilder := queryBuilder.
		Select(
			"id",
			"user_id",
			"driver_id",
			"start_latitude",
			"start_longitude",
			"end_latitude",
			"end_longitude",
			"price",
			"status",
			"started_at",
			"finished_at",
			"last_position_at",
			"created_at",
			"updated_at",
		).
		From("trips").
		Where(squirrel.Eq{"id": id})
	if forUpdate {
		selectBuilder = selectBuilder.Suffix("FOR UPDATE")
	}
	query, args, err := selectBuilder.ToSql()
	if err != nil {
		return model.Trip{}, fmt.Errorf("build get trip query: %w", err)
	}

	err = r.queryRow(ctx, query, args...).Scan(
		&trip.ID,
		&trip.UserID,
		&trip.DriverID,
		&trip.StartLat,
		&trip.StartLng,
		&trip.EndLat,
		&trip.EndLng,
		&trip.Price,
		&trip.Status,
		&trip.StartedAt,
		&trip.FinishedAt,
		&trip.LastPositionAt,
		&trip.CreatedAt,
		&trip.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Trip{}, fmt.Errorf("%w: %w", domaintrip.ErrTripNotFound, err)
	}
	if err != nil {
		return model.Trip{}, fmt.Errorf("get trip: %w", err)
	}

	return trip, nil
}

func (r *TripRepository) GetActiveByDriverID(ctx context.Context, driverID string) (model.Trip, bool, error) {
	var trip model.Trip
	queryBuilder := squirrel.StatementBuilder.PlaceholderFormat(squirrel.Dollar)
	query, args, err := queryBuilder.
		Select(
			"id",
			"user_id",
			"driver_id",
			"start_latitude",
			"start_longitude",
			"end_latitude",
			"end_longitude",
			"price",
			"status",
			"started_at",
			"finished_at",
			"last_position_at",
			"created_at",
			"updated_at",
		).
		From("trips").
		Where(squirrel.Eq{"driver_id": driverID}).
		Where(squirrel.Eq{"status": "active"}).
		Limit(1).
		ToSql()
	if err != nil {
		return model.Trip{}, false, fmt.Errorf("build active trip query: %w", err)
	}

	err = r.queryRow(ctx, query, args...).Scan(
		&trip.ID,
		&trip.UserID,
		&trip.DriverID,
		&trip.StartLat,
		&trip.StartLng,
		&trip.EndLat,
		&trip.EndLng,
		&trip.Price,
		&trip.Status,
		&trip.StartedAt,
		&trip.FinishedAt,
		&trip.LastPositionAt,
		&trip.CreatedAt,
		&trip.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return model.Trip{}, false, nil
	}
	if err != nil {
		return model.Trip{}, false, fmt.Errorf("get active trip by driver: %w", err)
	}

	return trip, true, nil
}

func (r *TripRepository) CountActiveTrips(ctx context.Context) (int64, error) {
	var count int64
	if err := r.queryRow(ctx, "SELECT count(*) FROM trips WHERE status = 'active'").Scan(&count); err != nil {
		return 0, fmt.Errorf("count active trips: %w", err)
	}
	return count, nil
}

func (r *TripRepository) Finish(ctx context.Context, tripID string, finishedAt time.Time) error {
	queryBuilder := squirrel.StatementBuilder.PlaceholderFormat(squirrel.Dollar)
	query, args, err := queryBuilder.
		Update("trips").
		Set("status", "completed").
		Set("finished_at", finishedAt).
		Set("updated_at", time.Now()).
		Where(squirrel.Eq{"id": tripID}).
		ToSql()
	if err != nil {
		return fmt.Errorf("build finish trip query: %w", err)
	}

	result, err := r.exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("finish trip: %w", err)
	}
	if result.RowsAffected() == 0 {
		return domaintrip.ErrTripNotFound
	}
	return nil
}

func (r *TripRepository) FinishTx(ctx context.Context, tx pgx.Tx, tripID string, finishedAt time.Time) error {
	queryBuilder := squirrel.StatementBuilder.PlaceholderFormat(squirrel.Dollar)
	query, args, err := queryBuilder.
		Update("trips").
		Set("status", "completed").
		Set("finished_at", finishedAt).
		Set("updated_at", time.Now()).
		Where(squirrel.Eq{"id": tripID}).
		ToSql()
	if err != nil {
		return fmt.Errorf("build finish trip query: %w", err)
	}
	result, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("finish trip in tx: %w", err)
	}
	if result.RowsAffected() == 0 {
		return domaintrip.ErrTripNotFound
	}
	return nil
}

func (r *TripRepository) CreateTx(ctx context.Context, tx pgx.Tx, trip model.Trip) error {
	queryBuilder := squirrel.StatementBuilder.PlaceholderFormat(squirrel.Dollar)
	query, args, err := queryBuilder.
		Insert("trips").
		Columns(
			"id",
			"user_id",
			"driver_id",
			"start_latitude",
			"start_longitude",
			"end_latitude",
			"end_longitude",
			"price",
			"status",
			"started_at",
			"finished_at",
			"created_at",
			"updated_at",
		).
		Values(
			trip.ID,
			trip.UserID,
			trip.DriverID,
			trip.StartLat,
			trip.StartLng,
			trip.EndLat,
			trip.EndLng,
			trip.Price,
			trip.Status,
			trip.StartedAt,
			trip.FinishedAt,
			trip.CreatedAt,
			trip.UpdatedAt,
		).
		ToSql()
	if err != nil {
		return fmt.Errorf("build create trip query in tx: %w", err)
	}
	if _, err := tx.Exec(ctx, query, args...); err != nil {
		return fmt.Errorf("insert trip in tx: %w", err)
	}
	return nil
}
