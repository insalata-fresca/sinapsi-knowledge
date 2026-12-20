// Package fts reads the shared example-indexer PostgreSQL index.
package fts

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Hit struct {
	DocID, Source, Path, Title, Snippet string
	Rank                                float64
}

type Store interface {
	Probe(context.Context) error
	Search(context.Context, string, string, int) ([]Hit, error)
}

type Postgres struct {
	pool *pgxpool.Pool
}

// Open configures a lazy pool. Errors deliberately omit connection details.
func Open(dsn string) (*Postgres, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid index database configuration")
	}
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	cfg.MaxConns = 4
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	cfg.ConnConfig.ConnectTimeout = 2 * time.Second
	cfg.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "2000"
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		return nil, errors.New("cannot configure index database pool")
	}
	return &Postgres{pool: pool}, nil
}

func (p *Postgres) Close() { p.pool.Close() }

func (p *Postgres) Probe(ctx context.Context) error {
	_, err := p.Search(ctx, "", "", 0)
	return err
}

// searchSQL binds every request value. The source allowlist confines searches
// to the shared platform corpus even when no source filter is supplied.
func searchSQL(query, source string, limit int) (string, []any) {
	const selectHits = `SELECT doc_id, source, path, title,
       ts_headline('english', body, terms.query,
                   'StartSel=[,StopSel=],MaxFragments=2,MinWords=5,MaxWords=18'),
       ts_rank(tsv, terms.query) AS rank
FROM public.documents
CROSS JOIN (SELECT websearch_to_tsquery('english', $1) AS query) AS terms
WHERE is_deleted = false
  AND source IN ('operations', 'agent-learnings')
  AND path NOT LIKE ALL (ARRAY['%secrets/%', '%secret/%', '%vault.yml%', '%vault.yaml%', '%.git/%', '%private/%'])
  AND tsv @@ terms.query`
	sql := selectHits
	args := []any{query, limit}
	if source != "" {
		sql += "\n  AND source = $3"
		args = append(args, source)
	}
	return sql + "\nORDER BY rank DESC, doc_id LIMIT $2", args
}

func (p *Postgres) Search(ctx context.Context, query, source string, limit int) ([]Hit, error) {
	sql, args := searchSQL(query, strings.TrimSpace(source), limit)
	rows, err := p.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, errors.New("index query unavailable")
	}
	defer rows.Close()
	hits := []Hit{}
	for rows.Next() {
		var hit Hit
		if err := rows.Scan(&hit.DocID, &hit.Source, &hit.Path, &hit.Title, &hit.Snippet, &hit.Rank); err != nil {
			return nil, errors.New("cannot read index row")
		}
		hits = append(hits, hit)
	}
	if rows.Err() != nil {
		return nil, errors.New("index query interrupted")
	}
	return hits, nil
}
