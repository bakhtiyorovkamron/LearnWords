package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AIAlertRepository remembers when an admin alert of each kind was last sent (ai_alerts).
type AIAlertRepository struct{ pool *pgxpool.Pool }

func NewAIAlertRepository(pool *pgxpool.Pool) *AIAlertRepository {
	return &AIAlertRepository{pool: pool}
}

// ClaimAlert records that an alert of kind is sent now, unless one was sent within every: ok = the
// caller may send it. One statement, so two servers (or a restart) never both send it.
func (r *AIAlertRepository) ClaimAlert(ctx context.Context, kind string, every time.Duration) (bool, error) {
	var sent time.Time
	err := r.pool.QueryRow(ctx, `
		INSERT INTO ai_alerts (kind, sent_at) VALUES ($1, now())
		ON CONFLICT (kind) DO UPDATE SET sent_at = now()
		WHERE ai_alerts.sent_at <= now() - make_interval(secs => $2)
		RETURNING sent_at`, kind, every.Seconds()).Scan(&sent)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // sent within the hour: the row stays as it was
	}
	return err == nil, err
}
