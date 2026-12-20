package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/fts"
	"github.com/insalata-fresca/sinapsi-knowledge/internal/knowledge"
)

func structured(t *testing.T, result map[string]any) map[string]any {
	t.Helper()
	value, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("missing object structuredContent: %v", result)
	}
	return value
}

func TestLegacyToolContracts(t *testing.T) {
	t.Setenv("ENABLE_LEGACY_COMPAT_TOOLS", "true")
	_, ts := newTS(t)
	for _, c := range []struct{ name, args, field, contains string }{
		{"list_patterns", "{}", "patterns", "orphan-only"},
		{"get_pattern", `{"name":" Create LXC "}`, "body", "Step 1"},
		{"get_decision", `{"topic":"technology stack"}`, "body", "## 2026-12-06 Technology stack"},
		{"get_convention", `{"topic":"IP assignment"}`, "body", "### Validation"},
		{"get_caveat", `{"query":"ARPING"}`, "results", "Duplicate heading"},
		{"list_lxcs", "{}", "lxcs", "lxc-9601-example-service.md"},
		{"get_lxc", `{"id":"example-service"}`, "body", "Example snapshot"},
		{"canon_exists", `{"kind":"container","site":"site:primary"}`, "answer", `"observed_existence"`},
		{"canon_entry", `{"id":"rule:CANON-0001"}`, "answer", `"links_out"`},
		{"canon_entry", `{"id":"ct:602"}`, "answer", `"address":"192.0.2.62"`},
		{"canon_applies", `{"target":"ct:9601","action":"container.change"}`, "answer", `"id":"rule:CANON-0002"`},
		{"canon_change", `{"target":"ct:9601","action":"container.create"}`, "answer", `"checked_by"`},
		{"canon_differences", `{"kind":"incomplete-record"}`, "answer", `"kind":"incomplete-record"`},
		{"search", `{"query":"Example snapshot"}`, "results", `"relpath":"lxc-9601-example-service.md"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			sc := structured(t, call(t, ts.URL, c.name, c.args))
			field, err := json.Marshal(sc[c.field])
			if err != nil || !strings.Contains(string(field), c.contains) {
				t.Fatalf("%s: %s (%v)", c.field, field, err)
			}
			if source, ok := sc["_source"].(map[string]any); ok {
				if len(source["content_sha"].(string)) != 64 || source["path"] == "" {
					t.Fatalf("bad provenance: %v", source)
				}
			}
		})
	}
	for _, c := range []struct{ name, args, field string }{
		{"get_pattern", `{"name":"missing"}`, "available"},
		{"get_lxc", `{"id":"missing"}`, "error"},
		{"get_decision", `{"topic":"missing"}`, "error"},
		{"canon_entry", `{"id":"missing"}`, "no_answer"},
		{"canon_change", `{"target":"ct:9601","action":"missing"}`, "no_answer"},
		{"canon_exists", `{"id":"missing"}`, "no_answer"},
	} {
		if sc := structured(t, call(t, ts.URL, c.name, c.args)); sc[c.field] == nil {
			t.Errorf("%s missing %s: %v", c.name, c.field, sc)
		}
	}
}

func TestLegacyToolsDisabled(t *testing.T) {
	t.Setenv("ENABLE_LEGACY_COMPAT_TOOLS", "false")
	_, ts := newTS(t)
	list := rpc(t, ts.URL, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 200)
	if got := list["result"].(map[string]any)["tools"].([]any); len(got) != 9 {
		t.Fatalf("expected nine v1 tools, got %d", len(got))
	}
	rejected := rpc(t, ts.URL, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search"}}`, 200)
	if rejected["error"] == nil {
		t.Fatal("disabled tool remained callable")
	}
	sc := structured(t, call(t, ts.URL, "canon_applies", `{"target":"ct:9601"}`))
	if sc["target"] == nil || sc["answer"] != nil {
		t.Fatalf("expected v1 answer: %v", sc)
	}
}

type testStore struct {
	mu            sync.Mutex
	err           error
	query, source string
	limit         int
}

func (m *testStore) Probe(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.err
}

func (m *testStore) Search(_ context.Context, query, source string, limit int) ([]fts.Hit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.query, m.source, m.limit = query, source, limit
	if source == "operations" && m.err == nil {
		return []fts.Hit{}, nil
	}
	return []fts.Hit{{DocID: "agent-learnings:entry.md", Source: "agent-learnings", Path: "entry.md", Rank: .5}}, m.err
}

func TestFTSBackendFallbackAndRecovery(t *testing.T) {
	t.Setenv("ENABLE_LEGACY_COMPAT_TOOLS", "")
	store := &testStore{}
	s, err := New("../../testdata/root", "test", slog.New(slog.NewTextHandler(io.Discard, nil)),
		knowledge.SearchBackend{Configured: true, Store: store})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	health := func(want string) {
		t.Helper()
		resp, err := http.Get(ts.URL + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var payload map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || resp.StatusCode != 200 || payload["fts_backend"] != want {
			t.Fatalf("health: %d %v %v", resp.StatusCode, payload, err)
		}
	}

	health("postgres")
	sc := structured(t, call(t, ts.URL, "search", `{"query":"arping AND \"ARP probe\" NOT duplicate","source":"agent-learnings","limit":99}`))
	if sc["backend"] != "postgres" || sc["result_count"] != float64(1) {
		t.Fatalf("postgres result: %v", sc)
	}
	hit := sc["results"].([]any)[0].(map[string]any)
	if hit["score"] != -.5 || hit["doc_id"] != "agent-learnings:entry.md" {
		t.Fatalf("unexpected search adapter: %v", hit)
	}
	store.mu.Lock()
	query, source, limit := store.query, store.source, store.limit
	store.mu.Unlock()
	if query != `arping "ARP probe" -duplicate` || source != "agent-learnings" || limit != 30 {
		t.Fatalf("backend arguments: %q %q %d", query, source, limit)
	}
	sc = structured(t, call(t, ts.URL, "search", `{"query":"arping","source":"operations"}`))
	if sc["backend"] != "postgres" || sc["result_count"] != float64(0) {
		t.Fatalf("healthy empty results should be authoritative: %v", sc)
	}
	store.mu.Lock()
	store.err = errors.New("secret-marker")
	store.mu.Unlock()
	health("postgres_degraded")
	sc = structured(t, call(t, ts.URL, "search", `{"query":"arping"}`))
	if sc["backend"] != "memory" || sc["result_count"] != float64(1) {
		t.Fatalf("fallback result: %v", sc)
	}
	sc = structured(t, call(t, ts.URL, "search", `{"query":"arping","source":"agent-learnings"}`))
	if sc["backend"] != "memory" || sc["result_count"] != float64(0) {
		t.Fatalf("fallback should respect source: %v", sc)
	}
	store.mu.Lock()
	store.err = nil
	store.mu.Unlock()
	health("postgres")
}
