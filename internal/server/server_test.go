package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/knowledge"
)

func newTS(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	s, err := New("../../testdata/root", "test", slog.New(slog.NewTextHandler(io.Discard, nil)), knowledge.SearchBackend{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func getJSON(t *testing.T, url string, wantStatus int) map[string]any {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != wantStatus {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET %s = %d, want %d: %s", url, resp.StatusCode, wantStatus, b)
	}
	var out any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if m, ok := out.(map[string]any); ok {
		return m
	}
	return map[string]any{"_list": out}
}

func TestRESTEndpoints(t *testing.T) {
	_, ts := newTS(t)
	h := getJSON(t, ts.URL+"/healthz", 200)
	if h["loaded_from"] != "tree" {
		t.Errorf("healthz load source: %v", h)
	}
	c := h["counts"].(map[string]any)
	if h["status"] != "ok" || c["rules"].(float64) != 3 || c["procedures"].(float64) != 3 || h["loaded_at"] == nil {
		t.Errorf("healthz: %v", h)
	}
	for _, tc := range []struct {
		path   string
		status int
		key    string
	}{
		{"/api/v1/canon/rules", 200, "_list"},
		{"/api/v1/canon/rules/CANON-0001", 200, "id"},
		{"/api/v1/canon/rules/rule:CANON-0001", 200, "id"},
		{"/api/v1/canon/rules/CANON-9999", 404, "error"},
		{"/api/v1/canon/applies?target=ct:9601&action=container.change", 200, "rules"},
		{"/api/v1/canon/applies", 400, "error"},
		{"/api/v1/canon/applies?target=bogus", 404, "error"},
		{"/api/v1/canon/change?target=ct:9668&action=container.create", 200, "procedures"},
		{"/api/v1/canon/change?target=ct:9668", 400, "error"},
		{"/api/v1/procedures", 200, "_list"},
		{"/api/v1/procedures/create-lxc", 200, "body"},
		{"/api/v1/procedures/nope", 404, "error"},
		{"/api/v1/inventory", 200, "_list"},
		{"/api/v1/inventory?kind=container&site=site:primary", 200, "_list"},
		{"/api/v1/inventory?kind=weird", 400, "error"},
		{"/api/v1/inventory/ct:9601", 200, "id"},
		{"/api/v1/inventory/CT9601-example-service/neighbours", 200, "neighbours"},
		{"/api/v1/inventory/ct:404", 404, "error"},
		{"/api/v1/search?q=arping", 200, "hits"},
		{"/api/v1/search?q=arping&kind=doc&limit=1", 200, "hits"},
		{"/api/v1/search", 400, "error"},
		{"/api/v1/search?q=x&limit=abc", 400, "error"},
	} {
		if got := getJSON(t, ts.URL+tc.path, tc.status); got[tc.key] == nil {
			t.Errorf("%s: missing %q in %v", tc.path, tc.key, got)
		}
	}
	if l := getJSON(t, ts.URL+"/api/v1/search?q=arping&limit=1", 200)["hits"].([]any); len(l) != 1 {
		t.Errorf("limit not applied: %d", len(l))
	}
}

func TestReloadSwapsIndexAndKeepsOldOnFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../../testdata/root")); err != nil {
		t.Fatal(err)
	}
	s, err := New(root, "test", slog.New(slog.NewTextHandler(io.Discard, nil)), knowledge.SearchBackend{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	extra := "schema: canon/v1\nid: ct:9200\nkind: container\npurpose: new\n"
	if err := os.WriteFile(filepath.Join(root, "canon/containers/ct-9200.yaml"), []byte(extra), 0o644); err != nil {
		t.Fatal(err)
	}
	getJSON(t, ts.URL+"/api/v1/inventory/ct:9200", 404) // not visible until reload
	resp, err := http.Post(ts.URL+"/api/v1/reload", "", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("reload: %v %v", resp, err)
	}
	getJSON(t, ts.URL+"/api/v1/inventory/ct:9200", 200)

	if err := os.RemoveAll(filepath.Join(root, "canon")); err != nil {
		t.Fatal(err)
	}
	resp, _ = http.Post(ts.URL+"/api/v1/reload", "", nil)
	if resp.StatusCode != 500 {
		t.Errorf("failed reload status = %d", resp.StatusCode)
	}
	getJSON(t, ts.URL+"/api/v1/inventory/ct:9200", 200) // old index still serving
}

func rpc(t *testing.T, url, body string, wantStatus int) map[string]any {
	t.Helper()
	resp, err := http.Post(url+"/mcp", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != wantStatus {
		t.Fatalf("POST /mcp %s = %d, want %d", body, resp.StatusCode, wantStatus)
	}
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out
}

func call(t *testing.T, url, name, args string) map[string]any {
	t.Helper()
	r := rpc(t, url, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`, 200)
	res, ok := r["result"].(map[string]any)
	if !ok {
		t.Fatalf("%s: no result: %v", name, r)
	}
	return res
}

func TestMCPHandshakeAndList(t *testing.T) {
	_, ts := newTS(t)
	init := rpc(t, ts.URL, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, 200)
	res := init["result"].(map[string]any)
	if res["protocolVersion"] != "2025-03-26" || res["serverInfo"].(map[string]any)["name"] != "sinapsi-knowledge" {
		t.Errorf("initialize: %v", res)
	}
	rpc(t, ts.URL, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202)

	list := rpc(t, ts.URL, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, 200)
	tl := list["result"].(map[string]any)["tools"].([]any)
	want := map[string]bool{"canon_rule": true, "canon_applies": true, "canon_change": true, "procedure_list": true, "procedure_get": true,
		"inventory_list": true, "inventory_get": true, "inventory_neighbours": true, "get_lxc": true, "list_lxcs": true, "knowledge_search": true,
		"list_patterns": true, "get_pattern": true, "get_decision": true, "get_convention": true, "get_caveat": true,
		"canon_exists": true, "canon_entry": true, "canon_differences": true, "search": true}
	if len(tl) != len(want) {
		t.Fatalf("tools = %d", len(tl))
	}
	for _, x := range tl {
		m := x.(map[string]any)
		if strings.HasPrefix(m["name"].(string), "canon_") && !strings.Contains(m["description"].(string), "canon_rule id CANON") {
			t.Errorf("missing Canon page lookup in %s description", m["name"])
		}
		if !want[m["name"].(string)] || m["inputSchema"] == nil || m["annotations"].(map[string]any)["readOnlyHint"] != true {
			t.Errorf("bad tool def: %v", m)
		}
	}
}

func TestMCPTools(t *testing.T) {
	_, ts := newTS(t)
	text := func(r map[string]any) string { return r["content"].([]any)[0].(map[string]any)["text"].(string) }

	if r := call(t, ts.URL, "get_lxc", `{"id":9601}`); !strings.Contains(text(r), "Example snapshot") {
		t.Errorf("get_lxc: %v", r)
	}
	if r := call(t, ts.URL, "list_lxcs", `{}`); !strings.Contains(text(r), "lxc-9601-example-service.md") {
		t.Errorf("list_lxcs: %v", r)
	}
	if r := call(t, ts.URL, "procedure_get", `{"name":"create-lxc"}`); !strings.Contains(text(r), "Step 1") || r["structuredContent"] == nil {
		t.Errorf("procedure_get: %v", r)
	}
	if r := call(t, ts.URL, "canon_rule", `{"id":"CANON-0012"}`); !strings.Contains(text(r), "Always escalate") {
		t.Errorf("canon_rule: %v", r)
	}
	if r := call(t, ts.URL, "knowledge_search", `{"query":"arping","limit":2}`); !strings.Contains(text(r), "arping") {
		t.Errorf("knowledge_search: %v", r)
	}
	if r := call(t, ts.URL, "canon_applies", `{"target":"ct:9601","action":"container.change"}`); !strings.Contains(text(r), "CANON-0002") {
		t.Errorf("canon_applies: %v", r)
	}
	if r := call(t, ts.URL, "canon_change", `{"target":"ct:9668","action":"container.create"}`); !strings.Contains(text(r), "ip-allocation") {
		t.Errorf("canon_change: %v", r)
	}
	for _, n := range []string{"procedure_list", "inventory_list"} {
		if r := call(t, ts.URL, n, `{}`); r["isError"] == true {
			t.Errorf("%s: %v", n, r)
		}
	}
	if r := call(t, ts.URL, "inventory_get", `{"id":"ct:9601"}`); r["isError"] == true {
		t.Errorf("inventory_get: %v", r)
	}
	if r := call(t, ts.URL, "inventory_neighbours", `{"id":"ctl:tier4-block"}`); !strings.Contains(text(r), "CANON-0001") {
		t.Errorf("inventory_neighbours: %v", r)
	}
	// tool-level failure is a result with isError, not a protocol error
	if r := call(t, ts.URL, "canon_rule", `{"id":"CANON-9999"}`); r["isError"] != true {
		t.Errorf("want isError: %v", r)
	}
}

func TestMCPProtocolErrors(t *testing.T) {
	_, ts := newTS(t)
	code := func(body string) float64 {
		return rpc(t, ts.URL, body, 200)["error"].(map[string]any)["code"].(float64)
	}
	if c := code(`not json`); c != -32600 {
		t.Errorf("bad json: %v", c)
	}
	if c := code(`{"jsonrpc":"2.0","id":1,"method":"nope"}`); c != -32601 {
		t.Errorf("unknown method: %v", c)
	}
	if c := code(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"zzz"}}`); c != -32602 {
		t.Errorf("unknown tool: %v", c)
	}
	resp, _ := http.Get(ts.URL + "/mcp")
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /mcp = %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Origin", "http://evil.example")
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign Origin = %d", resp.StatusCode)
	}
}

func TestMCPListToolsReturnObjectStructuredContent(t *testing.T) {
	_, ts := newTS(t)
	for name, key := range map[string]string{"procedure_list": "procedures", "inventory_list": "entries"} {
		r := call(t, ts.URL, name, `{}`)
		sc, ok := r["structuredContent"].(map[string]any)
		if !ok {
			t.Fatalf("%s: structuredContent must be an object, got %T", name, r["structuredContent"])
		}
		if l, ok := sc[key].([]any); !ok || int(sc["count"].(float64)) != len(l) || len(l) == 0 {
			t.Errorf("%s: bad %q/count: %v", name, key, sc)
		}
	}
}

func TestMCPProtocolVersionHeader(t *testing.T) {
	_, ts := newTS(t)
	post := func(v string) int {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if v != "" {
			req.Header.Set("MCP-Protocol-Version", v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, ok := range []string{"", "2025-06-18", "2025-03-26", "2024-11-05"} {
		if c := post(ok); c != 200 {
			t.Errorf("version %q = %d, want 200", ok, c)
		}
	}
	if c := post("1999-01-01"); c != 400 {
		t.Errorf("unsupported version = %d, want 400", c)
	}
}

func TestWriteJSONMarshalFailureIs500(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, 200, map[string]any{"bad": map[any]any{1: "x"}})
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "error") {
		t.Errorf("code=%d body=%s", rec.Code, rec.Body)
	}
}

func TestReloadWithoutRulesKeepsPreviousIndex(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../../testdata/root")); err != nil {
		t.Fatal(err)
	}
	s, err := New(root, "test", slog.New(slog.NewTextHandler(io.Discard, nil)), knowledge.SearchBackend{})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(root, "canon/rules"))
	if err := s.Reload(); err == nil {
		t.Fatal("reload must fail without canon/rules")
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	c := getJSON(t, ts.URL+"/healthz", 200)["counts"].(map[string]any)
	if c["rules"].(float64) != 3 {
		t.Errorf("previous index lost: %v", c)
	}
}

func TestCanonPageReload(t *testing.T) {
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("../../testdata/root")); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(root, "canon/canon.md")
	if err := os.Remove(page); err != nil {
		t.Fatal(err)
	}
	s, err := New(root, "test", slog.Default(), knowledge.SearchBackend{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	lookup := func(name, args string) map[string]any {
		t.Helper()
		result := call(t, ts.URL, name, args)
		if result["isError"] == true {
			t.Fatalf("%s failed: %v", name, result)
		}
		return structured(t, result)
	}
	for _, name := range []string{"canon_rule", "canon_entry", "canon_exists"} {
		got := lookup(name, `{"id":"CANON"}`)
		if got["no_answer"].(map[string]any)["reason"] != "not in this bundle" {
			t.Errorf("%s: %v", name, got)
		}
	}
	records := map[string]string{"canon_rule": `{"id":"CANON-0001"}`, "canon_applies": `{"target":"ct:9601","action":"container.change"}`, "canon_change": `{"target":"ct:9601","action":"container.create"}`}
	for name, args := range records {
		if _, ok := lookup(name, args)["canon_precedence"]; ok {
			t.Errorf("unexpected precedence for %s", name)
		}
	}
	if err := os.WriteFile(page, []byte("Replacement page"), 0644); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/api/v1/reload", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	for _, tc := range []struct{ id, kind string }{{"PaGe", "page"}, {"facts", "facts"}} {
		args := `{"id":"` + tc.id + `"}`
		doc := lookup("canon_rule", args)
		entry := lookup("canon_entry", args)["answer"].(map[string]any)
		exists := lookup("canon_exists", args)["answer"].(map[string]any)
		if doc["kind"] != tc.kind || doc["text"] == "" || doc["text"] != entry["text"] || exists["count"] != float64(1) || exists["entries"].([]any)[0].(map[string]any)["id"] != doc["id"] {
			t.Errorf("inconsistent document lookup for %s", tc.id)
		}
	}
	if got := getJSON(t, ts.URL+"/api/v1/canon/rules/CANON", 200)["text"]; got != "Replacement page" {
		t.Fatalf("page after reload: %v", got)
	}
	for name, args := range records {
		note, _ := lookup(name, args)["canon_precedence"].(string)
		if !strings.Contains(note, "canon_rule id CANON") {
			t.Errorf("%s missing precedence: %q", name, note)
		}
	}
}
