package infrastructure

import (
	"context"
	"fmt"
	"strings"
	"time"

	"docarchive/internal/modules/registry/application"
	"docarchive/internal/platform/postgres"
)

// StatsRepository is the pgx adapter for GET /stats/summary: one date_trunc
// aggregation plus top-10 counterparties/circumstances and pipeline counts.
type StatsRepository struct {
	db postgres.Querier
}

// NewStatsRepository builds the adapter.
func NewStatsRepository(db postgres.Querier) *StatsRepository {
	return &StatsRepository{db: db}
}

// Summary aggregates cases in [from, to] bucketed by groupBy.
// groupBy is allowlisted by the service (month|quarter|year); the trunc
// argument is interpolated from that allowlist, never from user input.
func (r *StatsRepository) Summary(ctx context.Context, from, to *time.Time, groupBy string) (application.StatsSummary, error) {
	trunc := map[string]string{"month": "month", "quarter": "quarter", "year": "year"}[groupBy]
	if trunc == "" {
		trunc = "year"
	}
	args := []any{}
	where := []string{"1=1"}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if from != nil {
		add("filed_at >= $%d", *from)
	}
	if to != nil {
		add("filed_at <= $%d", *to)
	}

	sum := application.StatsSummary{
		Period: map[string]string{},
		Totals: map[string]int{},
	}
	if from != nil {
		sum.Period["from"] = from.Format("2006-01-02")
	}
	if to != nil {
		sum.Period["to"] = to.Format("2006-01-02")
	}

	rows, err := r.db.Query(ctx, fmt.Sprintf(`
		SELECT date_trunc('%s', filed_at)::date AS bucket,
		       outcome, count(*)
		FROM cases WHERE %s AND filed_at IS NOT NULL
		GROUP BY 1, 2 ORDER BY 1`, trunc, strings.Join(where, " AND ")), args...)
	if err != nil {
		return application.StatsSummary{}, mapErr(err)
	}
	byPeriod := map[string]map[string]any{}
	total := 0
	for rows.Next() {
		var bucket time.Time
		var outcome *string
		var n int
		if err := rows.Scan(&bucket, &outcome, &n); err != nil {
			rows.Close()
			return application.StatsSummary{}, mapErr(err)
		}
		key := bucket.Format("2006-01-02")
		b := byPeriod[key]
		if b == nil {
			b = map[string]any{"period": key, "cases": 0}
			byPeriod[key] = b
		}
		b["cases"] = b["cases"].(int) + n
		oc := "unknown"
		if outcome != nil && *outcome != "" {
			oc = *outcome
		}
		b[oc] = n
		total += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return application.StatsSummary{}, mapErr(err)
	}
	sum.Totals["cases"] = total
	for _, b := range byPeriod {
		sum.ByPeriod = append(sum.ByPeriod, b)
	}

	// Top-10 counterparties (non-empty names only).
	crows, err := r.db.Query(ctx, fmt.Sprintf(`
		SELECT counterparty->>'name' AS name, count(*) AS n
		FROM cases WHERE %s AND NULLIF(counterparty->>'name','') IS NOT NULL
		GROUP BY 1 ORDER BY n DESC LIMIT 10`, strings.Join(where, " AND ")), args...)
	if err != nil {
		return application.StatsSummary{}, mapErr(err)
	}
	for crows.Next() {
		var name string
		var n int
		if err := crows.Scan(&name, &n); err != nil {
			crows.Close()
			return application.StatsSummary{}, mapErr(err)
		}
		sum.TopCounterparties = append(sum.TopCounterparties, map[string]any{"name": name, "cases": n})
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return application.StatsSummary{}, mapErr(err)
	}

	// Top-10 circumstances.
	srows, err := r.db.Query(ctx, fmt.Sprintf(`
		SELECT circumstance AS c, count(*) AS n
		FROM cases WHERE %s AND NULLIF(circumstance,'') IS NOT NULL
		GROUP BY 1 ORDER BY n DESC LIMIT 10`, strings.Join(where, " AND ")), args...)
	if err != nil {
		return application.StatsSummary{}, mapErr(err)
	}
	for srows.Next() {
		var c string
		var n int
		if err := srows.Scan(&c, &n); err != nil {
			srows.Close()
			return application.StatsSummary{}, mapErr(err)
		}
		sum.TopCircumstances = append(sum.TopCircumstances, map[string]any{"circumstance": c, "cases": n})
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return application.StatsSummary{}, mapErr(err)
	}
	if sum.ByPeriod == nil {
		sum.ByPeriod = []map[string]any{}
	}
	if sum.TopCounterparties == nil {
		sum.TopCounterparties = []map[string]any{}
	}
	if sum.TopCircumstances == nil {
		sum.TopCircumstances = []map[string]any{}
	}
	return sum, nil
}

// Pipeline counts review-relevant states: documents in_review (in_review +
// extracted awaiting approval) plus failed, and open/claimed review tasks.
func (r *StatsRepository) Pipeline(ctx context.Context) (map[string]int, error) {
	out := map[string]int{}
	var inReview, failed, open, claimed int
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*) FILTER (WHERE status IN ('in_review','extracted')),
		       COUNT(*) FILTER (WHERE status = 'failed')
		FROM documents`).Scan(&inReview, &failed); err != nil {
		return nil, mapErr(err)
	}
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*) FILTER (WHERE status = 'open'),
		       COUNT(*) FILTER (WHERE status = 'claimed')
		FROM review_tasks`).Scan(&open, &claimed); err != nil {
		return nil, mapErr(err)
	}
	out["in_review"] = inReview
	out["failed"] = failed
	out["review_open"] = open
	out["review_claimed"] = claimed
	return out, nil
}
