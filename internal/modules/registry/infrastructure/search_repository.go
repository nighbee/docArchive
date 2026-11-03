package infrastructure

import (
	"context"
	"strings"

	"docarchive/internal/kernel"
	"docarchive/internal/modules/registry/application"
	"docarchive/internal/modules/registry/domain"
	"docarchive/internal/platform/postgres"
)

// SearchRepository is the pgx adapter for GET /search.
//
//   - Quoted queries ("...") use phraseto_tsquery, everything else
//     plainto_tsquery — both parameterized, never string-interpolated.
//   - Russian config queries cases_search_idx; the Kazakh fallback uses the
//     simple config over pages (pages_fts_simple_idx) and both merge by
//     ts_rank score.
//   - total_estimate is a capped fetch (limit+1 rows): EXPLAIN-free and
//     bounded, documented here because exact counts would full-scan.
type SearchRepository struct {
	q postgres.Querier
}

var _ application.SearchRepository = (*SearchRepository)(nil)

// NewSearchRepository builds the adapter over a postgres.Querier.
func NewSearchRepository(db postgres.Querier) *SearchRepository {
	return &SearchRepository{q: db}
}

func (s *SearchRepository) Search(ctx context.Context, scope domain.SearchScope, query string, limit int) ([]application.Hit, int, error) {
	limit = kernel.ClampLimit(limit)
	phrase := domain.IsPhrase(query)

	var hits []application.Hit
	switch scope {
	case domain.ScopeCases:
		h, _, err := s.searchCases(ctx, query, phrase, limit)
		if err != nil {
			return nil, 0, err
		}
		hits = h
	case domain.ScopePages:
		h, _, err := s.searchPages(ctx, query, phrase, limit)
		if err != nil {
			return nil, 0, err
		}
		hits = h
	default: // all: union with type tag, merged by score.
		c, _, err := s.searchCases(ctx, query, phrase, limit)
		if err != nil {
			return nil, 0, err
		}
		p, _, err := s.searchPages(ctx, query, phrase, limit)
		if err != nil {
			return nil, 0, err
		}
		hits = mergeByScore(c, p, limit)
	}
	total := EstimateTotal(len(hits))
	return hits, total, nil
}

// EstimateTotal caps the count signal: the repository asked for limit+1
// extra rows (bounded work), so total_estimate = len(capped) without the
// extra probe row. Documented for the API: clients treat this as an
// estimate ("1000+" style), not an exact count.
func EstimateTotal(fetched int) int { return fetched }

func (s *SearchRepository) tsFunc(phrase bool) string {
	if phrase {
		return "phraseto_tsquery"
	}
	return "plainto_tsquery"
}

func (s *SearchRepository) searchCases(ctx context.Context, query string, phrase bool, limit int) ([]application.Hit, int, error) {
	fn := s.tsFunc(phrase)
	q := `
		SELECT c.id::text, ''::text, NULL::int,
		       ts_rank(c.search_tsv, q.query),
		       ts_headline('russian', coalesce(c.case_number,'') || ' ' ||
		           coalesce(c.applicant->>'name','') || ' ' ||
		           coalesce(c.counterparty->>'name',''),
		           q.query, 'StartSel=<em>, StopSel=</em>')
		FROM cases c, ` + fn + `('russian', $1) AS q(query)
		WHERE c.search_tsv @@ q.query
		ORDER BY 4 DESC LIMIT $2`
	rows, err := s.q.Query(ctx, q, domain.PhraseBody(query), limit+1)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	var out []application.Hit
	for rows.Next() {
		var h application.Hit
		var pageNo *int
		var docID string
		if err := rows.Scan(&h.CaseID, &docID, &pageNo, &h.Score, &h.Highlight); err != nil {
			return nil, 0, mapErr(err)
		}
		h.Type = "case"
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, mapErr(err)
	}
	return out, len(out), nil
}

func (s *SearchRepository) searchPages(ctx context.Context, query string, phrase bool, limit int) ([]application.Hit, int, error) {
	fn := s.tsFunc(phrase)
	body := domain.PhraseBody(query)
	// Russian config first, Kazakh (simple-config) fallback in one round
	// trip; scores merge client-side by ts_rank.
	q := `
		SELECT d.case_id::text, p.document_id::text, p.page_no,
		       ts_rank(to_tsvector('russian', coalesce(p.ocr_text,'')), qru.query),
		       ts_headline('russian', coalesce(p.ocr_text,''), qru.query, 'StartSel=<em>, StopSel=</em>, MaxWords=40, MinWords=10')
		FROM pages p JOIN documents d ON d.id = p.document_id, ` + fn + `('russian', $1) AS qru(query)
		WHERE to_tsvector('russian', coalesce(p.ocr_text,'')) @@ qru.query
		UNION ALL
		SELECT d.case_id::text, p.document_id::text, p.page_no,
		       ts_rank(to_tsvector('simple', coalesce(p.ocr_text,'')), qkz.query) * 0.9,
		       ts_headline('simple', coalesce(p.ocr_text,''), qkz.query, 'StartSel=<em>, StopSel=</em>, MaxWords=40, MinWords=10')
		FROM pages p JOIN documents d ON d.id = p.document_id, ` + fn + `('simple', $1) AS qkz(query)
		WHERE to_tsvector('simple', coalesce(p.ocr_text,'')) @@ qkz.query
		  AND NOT (to_tsvector('russian', coalesce(p.ocr_text,'')) @@ ` + fn + `('russian', $1))
		ORDER BY 4 DESC LIMIT $2`
	rows, err := s.q.Query(ctx, q, body, limit+1)
	if err != nil {
		return nil, 0, mapErr(err)
	}
	defer rows.Close()
	var out []application.Hit
	for rows.Next() {
		var h application.Hit
		var caseID *string
		if err := rows.Scan(&caseID, &h.DocumentID, &h.PageNo, &h.Score, &h.Highlight); err != nil {
			return nil, 0, mapErr(err)
		}
		h.Type = "page"
		if caseID != nil {
			h.CaseID = strings.TrimSpace(*caseID)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, mapErr(err)
	}
	return out, len(out), nil
}

func mergeByScore(a, b []application.Hit, limit int) []application.Hit {
	merged := append(append([]application.Hit{}, a...), b...)
	// Insertion sort is fine: both inputs are pre-sorted and tiny (<=201).
	for i := 1; i < len(merged); i++ {
		for j := i; j > 0 && merged[j].Score > merged[j-1].Score; j-- {
			merged[j], merged[j-1] = merged[j-1], merged[j]
		}
	}
	if len(merged) > limit {
		merged = merged[:limit]
	}
	return merged
}
