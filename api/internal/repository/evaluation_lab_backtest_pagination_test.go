package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestListBacktestsReportsTruncation(t *testing.T) {
	dsn := os.Getenv("EVAL_LAB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("EVAL_LAB_TEST_DATABASE_URL is not configured")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	user, other := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,email) VALUES($1,$2),($3,$4)`, user, user+"@backtest.test", other, other+"@backtest.test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1 OR id=$2`, user, other) })
	if _, err := pool.Exec(ctx, `INSERT INTO eval_backtest_reports(user_id,period_start,period_end,as_of,report_key,summary)
		SELECT $1::uuid,'2026-11-21','2026-11-30',now(),'fixture-'||n,'{}'::jsonb FROM generate_series(1,31) n`, user); err != nil {
		t.Fatal(err)
	}
	repo := NewEvaluationLabProductionRepo(pool)
	from := time.Date(2026, 11, 21, 0, 0, 0, 0, evaluationReportingZone)
	to := from.AddDate(0, 0, 9)
	rows, truncated, err := repo.ListBacktestsWithTruncation(ctx, user, from, to)
	if err != nil || len(rows) != 30 || !truncated {
		t.Fatalf("backtest cap: got rows=%d truncated=%v err=%v", len(rows), truncated, err)
	}
	rows, truncated, err = repo.ListBacktestsWithTruncation(ctx, other, from, to)
	if err != nil || len(rows) != 0 || truncated {
		t.Fatalf("cross-tenant backtest data: rows=%d truncated=%v err=%v", len(rows), truncated, err)
	}
}
