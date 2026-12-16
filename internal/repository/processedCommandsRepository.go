package repository

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/poiuyttq/tripgo/internal/infra/postgres/transaction"
)

type ProcessedCommandsRepository struct {
	pool *pgxpool.Pool
}

func NewProcessedCommandsRepository(pool *pgxpool.Pool) *ProcessedCommandsRepository {
	return &ProcessedCommandsRepository{pool: pool}
}

func (r *ProcessedCommandsRepository) Exists(ctx context.Context, commandID string) (bool, error) {
	const query = `SELECT EXISTS (SELECT 1 FROM processed_commands WHERE command_id = $1)`
	var row pgx.Row
	if tx := transaction.TxFromContext(ctx); tx != nil {
		row = tx.QueryRow(ctx, query, commandID)
	} else {
		row = r.pool.QueryRow(ctx, query, commandID)
	}
	var exists bool
	if err := row.Scan(&exists); err != nil {
		return false, fmt.Errorf("query processed command: %w", err)
	}
	return exists, nil
}

func (r *ProcessedCommandsRepository) MarkProcessed(ctx context.Context, commandID, tripID string) (bool, error) {
	const query = `
		INSERT INTO processed_commands (command_id, trip_id)
		VALUES ($1, $2)
		ON CONFLICT (command_id) DO NOTHING`
	var result pgconn.CommandTag
	var err error
	if tx := transaction.TxFromContext(ctx); tx != nil {
		result, err = tx.Exec(ctx, query, commandID, tripID)
	} else {
		result, err = r.pool.Exec(ctx, query, commandID, tripID)
	}
	if err != nil {
		return false, fmt.Errorf("insert processed command: %w", err)
	}
	return result.RowsAffected() == 1, nil
}
