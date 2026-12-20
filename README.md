# Sinapsi Knowledge

Sinapsi Knowledge indexes operational rules, procedures, inventories and documentation. It serves search and lookup over REST and the Model Context Protocol (MCP).

## Run locally

```sh
KNOWLEDGE_ROOT=./testdata/root LISTEN_ADDR=localhost:8080 go run ./cmd/sinapsi-knowledge
```

The included fixture provides a small synthetic dataset. Its intentionally invalid entries exercise validation tests. For a deployment, point `KNOWLEDGE_ROOT` at your own directory containing `canon/rules/` with valid rule records. It can also point at an immutable revision bundle. Bundle loads verify the manifest and file digests. Reload with SIGHUP or `POST /api/v1/reload`. A failed reload keeps the previous index.

The HTTP service exposes `/healthz` and `/mcp`. Search uses an in-memory index by default. Set `INDEX_DATABASE_URL` to use a compatible PostgreSQL search index. Optional patterns live in `services/policy/patterns/`. Inventory comparison uses the `primary` site group and its `primary_proxmox`, `primary_lxcs` and `primary_lxcs_unmanaged` child groups. See `testdata/root/playbooks/inventory.yml` for the format.

The service relies on the surrounding deployment for authentication. Keep it on a trusted interface or behind an authenticating gateway.

## Canon documents

Place the primary policy in `canon/canon.md` and optional supporting facts in `canon/facts.md`. The primary page enables document lookup and takes precedence over rule records. Without it, the service retains the earlier rule lookup behavior.

Fetch `GET /api/v1/canon/rules/CANON` or `GET /api/v1/canon/rules/FACTS`. Over MCP, call `canon_rule` with `{"id":"CANON"}` or `{"id":"FACTS"}`. The case-insensitive alias `PAGE` also selects the primary page. Reload the index after editing either document.

For revision bundles, use the `build-sinapsi-canon-bundle` producer on `refs/heads/main`. The document paths include `docs/decisions.md`, `docs/conventions.md`, `docs/coordination.md` and `caveats.md`.

## Container

```sh
docker build -f Containerfile -t sinapsi-knowledge .
docker run --rm -p 127.0.0.1:8080:8080 \
  -v "$PWD/testdata/root:/knowledge:ro" sinapsi-knowledge
```

## Develop

Use Go 1.25 or later.

```sh
go vet ./...
go test ./...
go build ./...
```

Released under the MIT License.
