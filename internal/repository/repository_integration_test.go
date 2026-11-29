//go:build integration

package repository_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	"github.com/poiuyttq/tripgo/internal/infra/postgres/transaction"
	"github.com/poiuyttq/tripgo/internal/model"
	"github.com/poiuyttq/tripgo/internal/repository"
)

func TestCreateAndHistoryInsertRollbackTogether(t *testing.T) {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("DATABASE_URL must be set; start the tripgo environment and apply migrations")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("create postgres pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}

	tripID := uuid.NewString()
	successTripID := uuid.NewString()
	now := time.Now().UTC()
	trip := model.Trip{
		ID:        tripID,
		UserID:    uuid.NewString(),
		DriverID:  uuid.NewString(),
		StartLat:  59.9,
		StartLng:  30.3,
		EndLat:    59.8,
		EndLng:    30.4,
		Price:     1450,
		Status:    string(domaintrip.StatusActive),
		StartedAt: now,
		CreatedAt: now,
		UpdatedAt: now,
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		for _, id := range []string{tripID, successTripID} {
			if _, err := pool.Exec(cleanupCtx, "DELETE FROM trips WHERE id = $1", id); err != nil {
				t.Errorf("cleanup trip %s: %v", id, err)
			}
		}
	})

	tripRepository := repository.NewTripRepository(pool)
	historyRepository := repository.NewTripStatusHistoryRepository()
	txManager := transaction.New(pool)

	var historyInsertErr error
	err = txManager.Do(ctx, func(ctx context.Context) error {
		if err := tripRepository.Create(ctx, trip); err != nil {
			return fmt.Errorf("create trip before history insert: %w", err)
		}
		if _, err := tripRepository.GetByID(ctx, tripID); err != nil {
			return fmt.Errorf("confirm trip exists before history insert: %w", err)
		}
		historyInsertErr = historyRepository.Add(ctx, model.TripStatusHistory{
			TripID:    tripID,
			ToStatus:  "invalid-status",
			ChangedAt: now,
		})
		return historyInsertErr
	})
	if err == nil {
		t.Fatal("expected history insert to fail its status constraint")
	}
	if historyInsertErr == nil || !errors.Is(err, historyInsertErr) {
		t.Fatalf("transaction error = %v, want the trip status history insert error %v", err, historyInsertErr)
	}
	var postgresErr *pgconn.PgError
	if !errors.As(err, &postgresErr) || postgresErr.Code != "23514" || postgresErr.ConstraintName != "trip_status_history_to_status_check" {
		t.Fatalf("transaction error = %v, want trip_status_history_to_status_check violation", err)
	}

	if _, err := tripRepository.GetByID(ctx, tripID); !errors.Is(err, domaintrip.ErrTripNotFound) {
		t.Fatalf("trip should be rolled back, GetByID() error = %v", err)
	}

	var tripCount, historyCount int64
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM trips WHERE id = $1", tripID).Scan(&tripCount); err != nil {
		t.Fatalf("count trip rows: %v", err)
	}
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM trip_status_history WHERE trip_id = $1", tripID).Scan(&historyCount); err != nil {
		t.Fatalf("count history rows: %v", err)
	}
	if tripCount != 0 || historyCount != 0 {
		t.Fatalf("expected transaction rollback to leave no rows; trips=%d history=%d", tripCount, historyCount)
	}

	successTrip := trip
	successTrip.ID = successTripID
	successTrip.UserID = uuid.NewString()
	successTrip.DriverID = uuid.NewString()
	if err := txManager.Do(ctx, func(ctx context.Context) error {
		if err := tripRepository.Create(ctx, successTrip); err != nil {
			return fmt.Errorf("create trip: %w", err)
		}
		return historyRepository.Add(ctx, model.TripStatusHistory{
			TripID:    successTripID,
			ToStatus:  string(domaintrip.StatusActive),
			ChangedAt: now,
		})
	}); err != nil {
		t.Fatalf("create trip and status history: %v", err)
	}

	if _, err := tripRepository.GetByID(ctx, successTripID); err != nil {
		t.Fatalf("committed trip was not found: %v", err)
	}
	var committedHistoryCount int64
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM trip_status_history WHERE trip_id = $1", successTripID).Scan(&committedHistoryCount); err != nil {
		t.Fatalf("count committed history rows: %v", err)
	}
	if committedHistoryCount != 1 {
		t.Fatalf("committed history rows = %d, want 1", committedHistoryCount)
	}
}
