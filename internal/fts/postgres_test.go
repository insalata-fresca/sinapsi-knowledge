package fts

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSearchSQL(t *testing.T) {
	query := "word \"quoted phrase\""
	for _, source := range []string{"", "agent-learnings", "' arbitrary source"} {
		sql, args := searchSQL(query, source, 12)
		want := []any{query, 12}
		if source != "" {
			want = append(want, source)
		}
		if !reflect.DeepEqual(args, want) || strings.Contains(sql, query) ||
			strings.Contains(sql, "source = $3") != (source != "") {
			t.Fatalf("unexpected SQL arguments: %q %v", sql, args)
		}
		if !strings.HasPrefix(sql, "SELECT ") || strings.Contains(sql, ";") {
			t.Fatalf("expected a single SELECT: %q", sql)
		}
		for _, fragment := range []string{"FROM public.documents", "is_deleted = false", "tsv @@",
			"websearch_to_tsquery('english', $1)", "ts_rank(tsv", "ts_headline('english', body", "LIMIT $2",
			"doc_id, source, path, title", "'operations', 'agent-learnings'", "path NOT LIKE ALL"} {
			if !strings.Contains(sql, fragment) {
				t.Errorf("missing %q", fragment)
			}
		}
	}
}

func TestOpenIsLazyAndErrorsAreRedacted(t *testing.T) {
	if _, err := Open("postgres://test:credential-marker@host:bad/db"); err == nil || strings.Contains(err.Error(), "credential-marker") {
		t.Fatalf("expected redacted configuration error, got %v", err)
	}
	pg, err := Open("postgres://test:credential-marker@127.0.0.1:1/db?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	if params := pg.pool.Config().ConnConfig.RuntimeParams; params["default_transaction_read_only"] != "on" {
		t.Fatalf("missing read-only default: %v", params)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pg.Probe(ctx); err == nil || strings.Contains(err.Error(), "credential-marker") {
		t.Fatalf("expected redacted connection error, got %v", err)
	}
}
