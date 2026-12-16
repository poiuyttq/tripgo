//go:build integration

package repository_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/poiuyttq/tripgo/internal/config"
	domaintrip "github.com/poiuyttq/tripgo/internal/domain/trip"
	postgresinfra "github.com/poiuyttq/tripgo/internal/infra/postgres"
	"github.com/poiuyttq/tripgo/internal/infra/postgres/transaction"
	"github.com/poiuyttq/tripgo/internal/model"
	"github.com/poiuyttq/tripgo/internal/repository"
)

func TestTripPositionPersistenceAndStaleSelection(t *testing.T) {
	ctx, pool := openIntegrationPool(t)
	tripRepository := repository.NewTripRepository(pool)
	txManager := transaction.New(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	ids := positionTripIDs{stale: uuid.NewString(), withoutPosition: uuid.NewString(), fresh: uuid.NewString(), completed: uuid.NewString()}
	t.Cleanup(func() {
		cleanupTrips(t, pool, ids.stale, ids.withoutPosition, ids.fresh, ids.completed)
	})
	createPositionTestTrips(t, ctx, tripRepository, ids, now)
	saved := saveTestPositions(t, ctx, tripRepository, txManager, ids.stale, now)

	wantLastPositionAt := now.Add(-90 * time.Second)
	assertPositionTimestamp(t, ctx, tripRepository, ids.stale, wantLastPositionAt)
	assertPositionRollback(t, ctx, tripRepository, txManager, ids.stale, now, wantLastPositionAt)
	assertListedPositions(t, ctx, tripRepository, ids.stale, saved)
	assertStaleTrips(t, ctx, tripRepository, ids, now, wantLastPositionAt)
}

type positionTripIDs struct {
	stale           string
	withoutPosition string
	fresh           string
	completed       string
}

type savedPosition struct {
	recordedAt time.Time
	id         int64
}

func createPositionTestTrips(t *testing.T, ctx context.Context, tripRepository *repository.TripRepository, ids positionTripIDs, now time.Time) {
	t.Helper()
	for _, trip := range []model.Trip{
		integrationTrip(ids.stale, string(domaintrip.StatusActive), now.Add(-3*time.Minute), nil),
		integrationTrip(ids.withoutPosition, string(domaintrip.StatusActive), now.Add(-3*time.Minute), nil),
		integrationTrip(ids.fresh, string(domaintrip.StatusActive), now.Add(-10*time.Second), nil),
		integrationTrip(ids.completed, string(domaintrip.StatusCompleted), now.Add(-3*time.Minute), ptrTime(now)),
	} {
		if err := tripRepository.Create(ctx, trip); err != nil {
			t.Fatalf("create trip %s: %v", trip.ID, err)
		}
	}
}

func saveTestPositions(t *testing.T, ctx context.Context, tripRepository *repository.TripRepository, txManager transaction.TxManager, tripID string, now time.Time) []savedPosition {
	t.Helper()
	recorded := []time.Time{
		now.Add(-2 * time.Minute),
		now.Add(-90 * time.Second),
		now.Add(-150 * time.Second),
		now.Add(-2 * time.Minute),
	}
	saved := make([]savedPosition, 0, len(recorded))
	for _, recordedAt := range recorded {
		var position model.TripPosition
		err := txManager.Do(ctx, func(ctx context.Context) error {
			var err error
			position, err = tripRepository.CreatePosition(ctx, model.TripPosition{
				TripID:     tripID,
				Latitude:   59.9,
				Longitude:  30.3,
				RecordedAt: recordedAt,
			})
			if err != nil {
				return err
			}
			return tripRepository.UpdateLastPositionAt(ctx, tripID, recordedAt)
		})
		if err != nil {
			t.Fatalf("save position recorded at %s: %v", recordedAt, err)
		}
		saved = append(saved, savedPosition{recordedAt: recordedAt, id: position.ID})
	}
	return saved
}

func assertPositionTimestamp(t *testing.T, ctx context.Context, tripRepository *repository.TripRepository, tripID string, want time.Time) {
	t.Helper()
	trip, err := tripRepository.GetByID(ctx, tripID)
	if err != nil {
		t.Fatalf("GetByID() after saving positions: %v", err)
	}
	if trip.LastPositionAt == nil || !trip.LastPositionAt.Equal(want) {
		t.Fatalf("LastPositionAt = %v, want %s", trip.LastPositionAt, want)
	}
}

func assertPositionRollback(t *testing.T, ctx context.Context, tripRepository *repository.TripRepository, txManager transaction.TxManager, tripID string, now, wantLastPositionAt time.Time) {
	t.Helper()
	rollbackErr := errors.New("force position transaction rollback")
	err := txManager.Do(ctx, func(ctx context.Context) error {
		position, err := tripRepository.CreatePosition(ctx, model.TripPosition{
			TripID:     tripID,
			Latitude:   59.9,
			Longitude:  30.3,
			RecordedAt: now,
		})
		if err != nil {
			return err
		}
		if err := tripRepository.UpdateLastPositionAt(ctx, tripID, now); err != nil {
			return err
		}
		if position.ID == 0 {
			return errors.New("insert did not return a position ID")
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("rollback transaction error = %v, want %v", err, rollbackErr)
	}
	positionsAfterRollback, err := tripRepository.ListPositions(ctx, tripID)
	if err != nil {
		t.Fatalf("ListPositions() after rollback: %v", err)
	}
	if len(positionsAfterRollback) != 4 {
		t.Fatalf("position count after rollback = %d, want 4", len(positionsAfterRollback))
	}

	err = txManager.Do(ctx, func(ctx context.Context) error {
		_, err := tripRepository.CreatePosition(ctx, model.TripPosition{
			TripID:     tripID,
			Latitude:   91,
			Longitude:  30.3,
			RecordedAt: now,
		})
		if err != nil {
			return err
		}
		return tripRepository.UpdateLastPositionAt(ctx, tripID, now)
	})
	if err == nil {
		t.Fatal("invalid first position insert unexpectedly succeeded")
	}
	assertPositionTimestamp(t, ctx, tripRepository, tripID, wantLastPositionAt)
}

func assertListedPositions(t *testing.T, ctx context.Context, tripRepository *repository.TripRepository, tripID string, saved []savedPosition) {
	t.Helper()
	positions, err := tripRepository.ListPositions(ctx, tripID)
	if err != nil {
		t.Fatalf("ListPositions() error = %v", err)
	}
	if len(positions) != len(saved) {
		t.Fatalf("position count = %d, want %d", len(positions), len(saved))
	}
	wantOrder := []savedPosition{saved[2], saved[0], saved[3], saved[1]}
	for i, position := range positions {
		if position.ID != wantOrder[i].id || !position.RecordedAt.Equal(wantOrder[i].recordedAt) {
			t.Errorf("position[%d] = (id=%d, recorded_at=%s), want (id=%d, recorded_at=%s)",
				i, position.ID, position.RecordedAt, wantOrder[i].id, wantOrder[i].recordedAt)
		}
	}
}

func assertStaleTrips(t *testing.T, ctx context.Context, tripRepository *repository.TripRepository, ids positionTripIDs, now, wantLastPositionAt time.Time) {
	t.Helper()
	staleTrips, err := tripRepository.ListStaleTrips(ctx, time.Minute)
	if err != nil {
		t.Fatalf("ListStaleTrips() error = %v", err)
	}
	foundStale := false
	foundWithoutPosition := false
	positions := make(map[string]int, len(staleTrips))
	for i, staleTrip := range staleTrips {
		positions[staleTrip.ID] = i
		switch staleTrip.ID {
		case ids.stale:
			foundStale = true
			if staleTrip.DriverID == "" || !staleTrip.LastPositionAt.Equal(wantLastPositionAt) {
				t.Errorf("stale trip = %+v, want driver ID and last position time %s", staleTrip, wantLastPositionAt)
			}
		case ids.withoutPosition:
			foundWithoutPosition = true
			if !staleTrip.LastPositionAt.Equal(now.Add(-3 * time.Minute)) {
				t.Errorf("stale trip without position has last position time %s, want started_at %s", staleTrip.LastPositionAt, now.Add(-3*time.Minute))
			}
		case ids.fresh, ids.completed:
			t.Errorf("fresh or completed trip %s was selected as stale", staleTrip.ID)
		}
	}
	if !foundStale {
		t.Errorf("active trip %s with stale position was not selected", ids.stale)
	}
	if !foundWithoutPosition {
		t.Errorf("active trip %s without a position was not selected based on started_at", ids.withoutPosition)
	}
	if positions[ids.withoutPosition] >= positions[ids.stale] {
		t.Errorf("stale trips are not ordered by last position time: without-position index=%d, stale index=%d",
			positions[ids.withoutPosition], positions[ids.stale])
	}
}

func TestStalePositionIndexCanServeLargeCandidateSet(t *testing.T) {
	ctx, pool := openIntegrationPool(t)
	seedKey := uuid.NewString()
	userID := uuid.NewString()
	t.Cleanup(func() {
		cleanupTrips(t, pool, "user:"+userID)
	})

	const rowsToSeed = 10000
	_, err := pool.Exec(ctx, `
		INSERT INTO trips (
			id, user_id, driver_id,
			start_latitude, start_longitude, end_latitude, end_longitude,
			price, status, started_at, finished_at, last_position_at, created_at, updated_at
		)
		SELECT
			md5($1 || '-' || i::text)::uuid,
			$2::uuid,
			md5($1 || '-driver-' || i::text)::uuid,
			0, 0, 1, 1, 1, 'active',
			CASE WHEN i % 100 = 0 THEN now() - interval '2 hours' ELSE now() - interval '10 seconds' END,
			NULL,
			CASE WHEN i % 100 = 0 THEN NULL ELSE now() - interval '10 seconds' END,
			now(), now()
		FROM generate_series(1, $3) AS i`,
		seedKey, userID, rowsToSeed,
	)
	if err != nil {
		t.Fatalf("seed large stale-index fixture: %v", err)
	}
	if _, err := pool.Exec(ctx, "VACUUM (ANALYZE) trips"); err != nil {
		t.Fatalf("vacuum trip table for query-plan check: %v", err)
	}
	rows, err := pool.Query(ctx, `
		EXPLAIN (ANALYZE, BUFFERS)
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
		ORDER BY last_position_at ASC, id ASC`, time.Minute.Seconds())
	if err != nil {
		t.Fatalf("explain stale trip query: %v", err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan query plan: %v", err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read query plan: %v", err)
	}
	for _, indexName := range []string{
		"trips_active_without_position_stale_idx",
		"trips_active_with_position_stale_idx",
	} {
		if !strings.Contains(plan.String(), indexName) {
			t.Fatalf("stale-position index %s was not used for 10,000 seeded rows:\n%s", indexName, plan.String())
		}
	}
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) on %d seeded trips:\n%s", rowsToSeed, plan.String())
}

func TestDatabaseQueryTimeoutIsAppliedToConnections(t *testing.T) {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("DATABASE_URL must be set; start the tripgo environment")
	}
	cfg := config.Config{
		DatabaseURL:             databaseURL,
		DatabaseMaxConns:        1,
		DatabaseMinConns:        0,
		DatabaseMaxConnLifetime: time.Minute,
		DatabaseConnectTimeout:  time.Second,
		DatabaseQueryTimeout:    50 * time.Millisecond,
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	pool, err := postgresinfra.NewPool(ctx, cfg, nil)
	if err != nil {
		t.Fatalf("create pool with query timeout: %v", err)
	}
	defer pool.Close()

	_, err = pool.Exec(ctx, "SELECT pg_sleep(0.2)")
	var pgError *pgconn.PgError
	if !errors.As(err, &pgError) || pgError.Code != "57014" {
		t.Fatalf("query error = %v, want PostgreSQL statement timeout (57014)", err)
	}
}

func openIntegrationPool(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		t.Fatal("DATABASE_URL must be set; start the tripgo environment and apply migrations")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("create postgres pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}
	return ctx, pool
}

func integrationTrip(id, status string, startedAt time.Time, finishedAt *time.Time) model.Trip {
	return model.Trip{
		ID:         id,
		UserID:     uuid.NewString(),
		DriverID:   uuid.NewString(),
		StartLat:   59.9,
		StartLng:   30.3,
		EndLat:     59.8,
		EndLng:     30.4,
		Price:      1450,
		Status:     status,
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
		CreatedAt:  startedAt,
		UpdatedAt:  startedAt,
	}
}

func ptrTime(value time.Time) *time.Time {
	return &value
}

func cleanupTrips(t *testing.T, pool *pgxpool.Pool, ids ...string) {
	t.Helper()
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, id := range ids {
		if strings.HasPrefix(id, "user:") {
			userID := strings.TrimPrefix(id, "user:")
			if _, err := pool.Exec(cleanupCtx, "DELETE FROM trips WHERE user_id = $1", userID); err != nil {
				t.Errorf("cleanup trips for user %s: %v", userID, err)
			}
			continue
		}
		if _, err := pool.Exec(cleanupCtx, "DELETE FROM trips WHERE id = $1", id); err != nil {
			t.Errorf("cleanup trip %s: %v", id, err)
		}
	}
}
