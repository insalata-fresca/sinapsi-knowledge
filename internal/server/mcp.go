package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/knowledge"
)

// MCP over Streamable HTTP, stateless: every POST carries one JSON-RPC message
// and gets one application/json reply (or 202 for a notification).

var supportedProtocols = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
	run         func(ctx context.Context, ix *knowledge.Index, args url.Values) (any, error)
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

func schema(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var readOnly = map[string]any{"readOnlyHint": true, "idempotentHint": true, "openWorldHint": false}

var v1Tools = []tool{
	{Name: "canon_rule", Description: "Get one canon rule by id (e.g. CANON-0012), with full text of why, approval and enforcement.",
		InputSchema: schema([]string{"id"}, map[string]any{"id": str("Rule id, e.g. CANON-0012 or rule:CANON-0012")}),
		run: func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) {
			return ix.CanonRule(a.Get("id"))
		}},
	{Name: "canon_applies", Description: "List the canon rules that govern an action on a target, with required approval and enforcing controls.",
		InputSchema: schema([]string{"target"}, map[string]any{"target": str("Target id, e.g. ct:9601, CT9601-example-service, host:example-hypervisor, site:secondary-site"), "action": str("Action, e.g. container.change, container.delete, address.allocate, publish.public, rule.change")}),
		run: func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) {
			return ix.Applies(a.Get("target"), a.Get("action"))
		}},
	{Name: "canon_change", Description: "Everything to honour before changing a target: applicable rules, strictest approval, covering procedures (with requirements) and enforcing controls.",
		InputSchema: schema([]string{"target", "action"}, map[string]any{"target": str("Target id, e.g. ct:9668 or CT9601-example-service"), "action": str("Action, e.g. container.create")}),
		run: func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) {
			return ix.Change(a.Get("target"), a.Get("action"))
		}},
	{Name: "procedure_list", Description: "List the canonical procedures (name, title, what they cover and require), without bodies.",
		InputSchema: schema(nil, map[string]any{}),
		run: func(_ context.Context, ix *knowledge.Index, _ url.Values) (any, error) {
			ps := ix.Procedures()
			return map[string]any{"procedures": ps, "count": len(ps)}, nil
		}},
	{Name: "procedure_get", Description: "Get one procedure by name: canon metadata merged with the full Markdown pattern body.",
		InputSchema: schema([]string{"name"}, map[string]any{"name": str("Procedure name, e.g. create-lxc")}),
		run: func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) {
			return ix.Procedure(a.Get("name"))
		}},
	{Name: "inventory_list", Description: "List sites, hosts, containers and controls, optionally filtered by kind and site.",
		InputSchema: schema(nil, map[string]any{"kind": map[string]any{"type": "string", "enum": []string{"site", "host", "container", "control"}}, "site": str("Site id, e.g. site:primary")}),
		run: func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) {
			es, err := ix.Inventory(a.Get("kind"), a.Get("site"))
			return map[string]any{"entries": es, "count": len(es)}, err
		}},
	{Name: "inventory_get", Description: "Get one canon record (site, host, container, control, rule or procedure) by id.",
		InputSchema: schema([]string{"id"}, map[string]any{"id": str("Record id, e.g. ct:9601, CT9601-example-service, ctl:tier4-block")}),
		run:         func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) { return ix.Get(a.Get("id")) }},
	{Name: "inventory_neighbours", Description: "Graph neighbours of a record: what it references and what references it.",
		InputSchema: schema([]string{"id"}, map[string]any{"id": str("Record id")}),
		run: func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) {
			id, ns, err := ix.Neighbours(a.Get("id"))
			return map[string]any{"id": id, "neighbours": ns}, err
		}},
	{Name: "knowledge_search", Description: "Free-text search across rules, procedures, inventory and doc sections (decisions, caveats, conventions, delivery contract).",
		InputSchema: schema([]string{"query"}, map[string]any{"query": str("Search words"), "kind": map[string]any{"type": "string", "enum": []string{"rule", "procedure", "doc", "inventory", "site", "host", "container", "control"}}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 50}}),
		run: func(_ context.Context, ix *knowledge.Index, a url.Values) (any, error) {
			limit := 0
			if v := a.Get("limit"); v != "" {
				n, err := strconv.Atoi(v)
				if err != nil {
					return nil, fmt.Errorf("%w: limit must be an integer", knowledge.ErrBadRequest)
				}
				limit = n
			}
			hits, err := ix.Search(a.Get("query"), a.Get("kind"), limit)
			return map[string]any{"query": a.Get("query"), "hits": hits}, err
		}},
}

func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	// DNS-rebinding guard from the MCP transport spec: a browser Origin must match Host.
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || u.Host != r.Host {
			writeError(w, http.StatusForbidden, "origin not allowed")
			return
		}
	}
	if pv := r.Header.Get("MCP-Protocol-Version"); pv != "" && !slices.Contains(supportedProtocols, pv) {
		writeError(w, http.StatusBadRequest, "unsupported MCP-Protocol-Version: "+pv)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, "MCP endpoint accepts POST only")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		reply(w, nil, nil, &rpcError{-32700, "cannot read request body"})
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		reply(w, nil, nil, &rpcError{-32600, "invalid JSON-RPC 2.0 request (batches are not supported)"})
		return
	}
	if len(req.ID) == 0 { // notification: no reply body
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		pv := supportedProtocols[0]
		if slices.Contains(supportedProtocols, p.ProtocolVersion) {
			pv = p.ProtocolVersion
		}
		reply(w, req.ID, map[string]any{
			"protocolVersion": pv,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "sinapsi-knowledge", "version": s.version},
			"instructions":    "Read-only platform knowledge: canon rules, procedures, inventory graph and search.",
		}, nil)
	case "ping":
		reply(w, req.ID, map[string]any{}, nil)
	case "tools/list":
		reply(w, req.ID, map[string]any{"tools": s.tools}, nil)
	case "tools/call":
		s.callTool(r.Context(), w, req)
	default:
		reply(w, req.ID, nil, &rpcError{-32601, "method not found: " + req.Method})
	}
}

func (s *Server) callTool(ctx context.Context, w http.ResponseWriter, req rpcRequest) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		reply(w, req.ID, nil, &rpcError{-32602, "params must be {name, arguments}"})
		return
	}
	i := slices.IndexFunc(s.tools, func(t tool) bool { return t.Name == p.Name })
	if i < 0 {
		reply(w, req.ID, nil, &rpcError{-32602, "unknown tool: " + p.Name})
		return
	}
	args := url.Values{}
	for k, v := range p.Arguments {
		switch x := v.(type) {
		case string:
			args.Set(k, x)
		case float64:
			args.Set(k, strconv.FormatFloat(x, 'f', -1, 64))
		}
	}
	v, err := s.tools[i].run(ctx, s.idx.Load(), args)
	if err != nil {
		replyToolError(w, req.ID, err.Error())
		return
	}
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil || len(out) == 0 || out[0] != '{' {
		replyToolError(w, req.ID, "cannot encode tool result as an object")
		return
	}
	reply(w, req.ID, map[string]any{"content": []any{textContent(string(out))}, "structuredContent": json.RawMessage(out)}, nil)
}

func replyToolError(w http.ResponseWriter, id json.RawMessage, message string) {
	reply(w, id, map[string]any{
		"isError": true, "content": []any{textContent(message)}, "structuredContent": map[string]string{"error": message},
	}, nil)
}

func textContent(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func reply(w http.ResponseWriter, id json.RawMessage, result any, e *rpcError) {
	if id == nil {
		id = json.RawMessage("null")
	}
	writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: id, Result: result, Error: e})
}
