// Package server exposes a knowledge.Index over REST and MCP.
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/knowledge"
)

// Server serves one KNOWLEDGE_ROOT. The index is swapped atomically on reload,
// so requests always see a complete, consistent snapshot.
type Server struct {
	root    string
	version string
	log     *slog.Logger
	mu      sync.Mutex // serialises reloads
	idx     atomic.Pointer[knowledge.Index]
	tools   []tool
	search  knowledge.SearchBackend
}

// New loads root and returns a ready Server.
func New(root, version string, log *slog.Logger, search knowledge.SearchBackend) (*Server, error) {
	s := &Server{root: root, version: version, log: log, search: search}
	s.configureTools(os.Getenv("ENABLE_LEGACY_COMPAT_TOOLS") != "false")
	if err := s.Reload(); err != nil {
		return nil, err
	}
	return s, nil
}

// Reload rebuilds the index. On failure the previous index keeps serving.
func (s *Server) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	load := knowledge.Load
	if current := s.idx.Load(); current != nil && current.LoadedFrom == "bundle" {
		load = knowledge.LoadBundle
	}
	ix, err := load(s.root)
	if err != nil {
		s.log.Error("reload failed, keeping previous index", "err", err)
		return err
	}
	s.idx.Store(ix)
	for _, w := range ix.Warnings {
		s.log.Warn("load warning", "detail", w)
	}
	s.log.Info("index loaded", "counts", ix.Counts(), "warnings", len(ix.Warnings))
	return nil
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("POST /api/v1/reload", s.reload)
	mux.HandleFunc("GET /api/v1/canon/rules", s.get(func(_ url.Values, _ string) (any, error) { return s.idx.Load().Rules(), nil }))
	mux.HandleFunc("GET /api/v1/canon/rules/{id}", s.get(func(_ url.Values, id string) (any, error) { return s.idx.Load().CanonRule(id) }))
	mux.HandleFunc("GET /api/v1/canon/applies", s.get(func(q url.Values, _ string) (any, error) {
		return s.idx.Load().Applies(q.Get("target"), q.Get("action"))
	}))
	mux.HandleFunc("GET /api/v1/canon/change", s.get(func(q url.Values, _ string) (any, error) {
		return s.idx.Load().Change(q.Get("target"), q.Get("action"))
	}))
	mux.HandleFunc("GET /api/v1/procedures", s.get(func(_ url.Values, _ string) (any, error) { return s.idx.Load().Procedures(), nil }))
	mux.HandleFunc("GET /api/v1/procedures/{id}", s.get(func(_ url.Values, name string) (any, error) { return s.idx.Load().Procedure(name) }))
	mux.HandleFunc("GET /api/v1/inventory", s.get(func(q url.Values, _ string) (any, error) {
		return s.idx.Load().Inventory(q.Get("kind"), q.Get("site"))
	}))
	mux.HandleFunc("GET /api/v1/inventory/{id}", s.get(func(_ url.Values, id string) (any, error) { return s.idx.Load().Get(id) }))
	mux.HandleFunc("GET /api/v1/inventory/{id}/neighbours", s.get(func(_ url.Values, id string) (any, error) {
		rid, ns, err := s.idx.Load().Neighbours(id)
		return map[string]any{"id": rid, "neighbours": ns}, err
	}))
	mux.HandleFunc("GET /api/v1/search", s.get(func(q url.Values, _ string) (any, error) {
		limit := 0
		if v := q.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return nil, fmt.Errorf("%w: limit must be an integer", knowledge.ErrBadRequest)
			}
			limit = n
		}
		hits, err := s.idx.Load().Search(q.Get("q"), q.Get("kind"), limit)
		return map[string]any{"query": q.Get("q"), "hits": hits}, err
	}))
	mux.HandleFunc("GET /api/v1/lxcs", s.get(func(_ url.Values, _ string) (any, error) {
		lxcs := s.idx.Load().LXCs()
		return map[string]any{"lxcs": lxcs, "count": len(lxcs)}, nil
	}))
	mux.HandleFunc("GET /api/v1/lxcs/{id}", s.get(func(_ url.Values, id string) (any, error) {
		return s.idx.Load().LXC(id)
	}))
	mux.HandleFunc("/mcp", s.mcp)
	return mux
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ix := s.idx.Load()
	body := map[string]any{
		"status":      "ok",
		"fts_backend": s.search.Health(r.Context()),
		"version":     s.version,
		"loaded_at":   ix.LoadedAt,
		"counts":      ix.Counts(),
		"warnings":    len(ix.Warnings),
		"loaded_from": ix.LoadedFrom,
	}
	if ix.LoadedFrom == "bundle" {
		body["bundle_commit"] = ix.BundleCommit
		body["bundle_digest"] = ix.BundleDigest
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) reload(w http.ResponseWriter, r *http.Request) {
	if err := s.Reload(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.healthz(w, r)
}

// get adapts a query function to a JSON GET handler, mapping errors to status codes.
func (s *Server) get(fn func(q url.Values, id string) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(r.URL.Query(), r.PathValue("id"))
		if err != nil {
			writeError(w, statusOf(err), err.Error())
			return
		}
		writeJSON(w, http.StatusOK, v)
	}
}

func statusOf(err error) int {
	switch {
	case errors.Is(err, knowledge.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, knowledge.ErrBadRequest):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v) // marshal first so an encoding failure can still be a 500
	if err != nil {
		status, b = http.StatusInternalServerError, []byte(`{"error":"response encoding failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(b, '\n'))
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
