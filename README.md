# manifest-maestro

One service to fetch, compose, and render Kubernetes manifests from Helm charts & Kustomizations — with caching, observability, and a clean JSON/OpenAPI interface.

## Status
- Build: [![build](https://github.com/Roshick/manifest-maestro/actions/workflows/build.yaml/badge.svg)](https://github.com/Roshick/manifest-maestro/actions/workflows/build.yaml)
- Go Report Card: [![Go Report Card](https://goreportcard.com/badge/github.com/Roshick/manifest-maestro)](https://goreportcard.com/report/github.com/Roshick/manifest-maestro)
- Go: 1.27+ (see [go.mod](go.mod))
- License: MIT
- Image: `ghcr.io/roshick/manifest-maestro`, published by CI on every release
- Releases: automatic semantic versioning via [go-semantic-release](https://github.com/go-semantic-release/semantic-release)
- API reference: served by the app at `GET /swagger-ui/api/openapi.yaml`

## Motivation
Platform & infra teams often need consistent, fast, reproducible Kubernetes manifest generation for CI pipelines, previews, and policy checks. Combining Helm and Kustomize sources (including remote Git and OCI/image-backed Helm repositories) reliably is non‑trivial. `manifest-maestro` centralizes retrieval, dependency handling, value merging, rendering, and uniform error responses, with optional Redis synchronization for horizontal scaling.

## Key Features
- Render Helm charts (from HTTP/HTTPS repositories, OCI registries, or Git paths)
- Render Kustomizations from Git repositories (with optional path scoping)
- Merge Helm values from multiple sources: complex values (structured), value files, flat and string values
- Inject arbitrary YAML manifests into the Kustomize render pipeline
- Dependency resolution for Helm chart sub‑charts, including remote fetch of missing dependencies
- Pluggable Helm getter providers via `HELM_HOST_PROVIDERS` (HTTP(S) + Basic Auth, OCI)
- Layered caching (Git repositories, Helm indexes, Helm chart tarballs) with time‑based TTLs and an in‑memory or Redis backend
- gzip response compression for clients that advertise `Accept-Encoding`
- Uniform JSON error model & OpenAPI documented API
- Health (readiness/liveness), metrics (Prometheus), profiling (`/debug/pprof`), and tracing (OpenTelemetry)
- GitHub App authentication for private Git repository access (repositories on github.com only)
- Structured logging (plain or JSON) with attribute renaming and UTC timestamp transformer
- Performance regression guard: golden-file performance tests run in CI

## Architecture Overview
Layered composition:
```
main.go → wiring.Application
  ├─ bootstrap: logging, config, telemetry
  ├─ repositories: GitHubClient, Git, HelmRemote
  ├─ services: GitRepositoryCache, HelmIndexCache, HelmChartCache,
  │            HelmChartProvider, HelmChartRenderer,
  │            KustomizationProvider, KustomizationRenderer
  └─ web: chi Router + middlewares (throttle, request id, tracing, metrics,
        │    gzip compression, panic recovery)
        controllers: Health, Metrics, Profiler, Swagger, V1 (Helm/Kustomize actions)
```
Caching + provider flow (Helm chart path example):
```
V1Controller → ChartProvider → (GitRepositoryCache OR HelmChartCache + HelmIndexCache) → HelmRemote → Render (ChartRenderer)
```
Kustomize flow:
```
V1Controller → KustomizationProvider → GitRepositoryCache → KustomizationRenderer
```

## Folder Structure
- `main.go` – entrypoint (loads `.env`, runs application wiring)
- `internal/wiring` – dependency graph construction
- `internal/config` – environment driven configuration & parsing (application & logging)
- `internal/repository` – remote connectors (git, helmremote)
- `internal/service` – business logic: caching, Helm & Kustomize providers/renderers
- `internal/web` – server, controllers, middleware wiring
- `internal/utils` – helper utilities (pointers, deep merge, etc.)
- `pkg/filesystem`, `pkg/targz` – lightweight in‑memory filesystem + tar.gz compress/extract helpers
- `test/perf` – performance harness with golden files (build tag `perf`), executed in CI
- `test/mock` – mocks for clock/git/helmremote/cache
- `Dockerfile` – multi‑stage minimal container build (scratch)
- `compose.yaml` – Redis service for cache synchronization
- `LICENSE.md` – MIT

## Configuration (Environment Variables)
Application (from `ApplicationConfig`):
- `APPLICATION_NAME` (default: `manifest-maestro`)
- `SERVER_ADDRESS` (default empty → binds on all interfaces when combined with port)
- `SERVER_PRIMARY_PORT` (default: `8080`)
- `SERVER_MAX_CONCURRENT_REQUESTS` (default: `128`) – ceiling of in‑flight requests; beyond it requests are rejected with `429` instead of being queued
- `HELM_DEFAULT_RELEASE_NAME` (default: `RELEASE-NAME`)
- `HELM_DEFAULT_KUBERNETES_API_VERSIONS` (JSON array, default: `[]`)
- `HELM_DEFAULT_KUBERNETES_NAMESPACE` (default: `default`)
- `GIT_REFERENCE_CACHE_TTL` (default: `30s`) – how long a resolved git ref → commit hash mapping is reused before hitting the remote again. Moving targets (branches) may serve a slightly stale hash for up to this long; pinned references (tags, SHAs) are unaffected. Must be a positive duration.
- `GITHUB_APP_ID`, `GITHUB_APP_INSTALLATION_ID`, `GITHUB_APP_PRIVATE_KEY` (PEM for GitHub App auth)
- `SYNCHRONIZATION_METHOD` (`MEMORY` | `REDIS`)
- `SYNCHRONIZATION_REDIS_URL` (e.g. `redis://localhost:6379`)
- `SYNCHRONIZATION_REDIS_PASSWORD`
- `ENABLE_PROFILER` (`true` mounts Go pprof endpoints at `/debug`; disabled by default — enable only where `/debug` is not publicly reachable)
- `HELM_HOST_PROVIDERS` – JSON object mapping hostnames to lists of Helm getter providers used when talking to that host.
  - Shape: `{ "<host>": [ { "type": "http" | "https" | "oci", "schemes": ["..."], "basicAuth": { ... } } ] }`.
  - `type` (required):
    - `"http"` or `"https"` → HTTP(S) chart repositories (defaults `schemes` to `["http","https"]` when omitted or empty).
    - `"oci"` → OCI registries (defaults `schemes` to `["oci"]` when omitted or empty).
  - `schemes` (optional): list of URL schemes this provider should handle for the given host (e.g. `["https"]`, `["oci"]`).
  - `basicAuth` (optional):
    - `username` / `password`: literal credentials.
    - `usernameEnvVar` / `passwordEnvVar`: names of environment variables whose values will be read at runtime.
    - If either username or password resolves to an empty string, no basic auth is configured for that provider.
  - Invalid JSON or unsupported `type` values cause startup to fail with an `invalid HELM_HOST_PROVIDERS` error.
  - When unset or `{}`, only Helm's default providers are used (no host‑specific overrides).

  Example: HTTP(S) chart repo with env‑based basic auth, and an OCI registry with inline credentials:
  ```json
  {
    "charts.example.com": [
      {
        "type": "http",
        "basicAuth": {
          "usernameEnvVar": "HELM_USER",
          "passwordEnvVar": "HELM_PASS"
        }
      }
    ],
    "oci-registry.example.com": [
      {
        "type": "oci",
        "schemes": ["oci"],
        "basicAuth": {
          "username": "robot",
          "password": "s3cr3t"
        }
      }
    ]
  }
  ```

Logging (from `LoggingConfig`):
- `LOG_STYLE` (`PLAIN` | `JSON`)
- `LOG_LEVEL` (`DEBUG`, `INFO`, `WARN`, `ERROR`)
- `LOG_ATTRIBUTE_KEY_MAPPINGS` (JSON map; remaps slog keys → structured output keys)
- `LOG_TIME_TRANSFORMER` (`UTC` | `ZERO`)

Telemetry (OTLP exporters) rely on standard OpenTelemetry env vars if set (e.g. `OTEL_EXPORTER_OTLP_ENDPOINT`).
- `OTEL_TRACES_EXPORTER` (`otlp` (default) | `none`); `none` disables tracing. Telemetry setup failures never take the API down: they are logged as warnings and the app continues without that signal.

## Quick Start
Prerequisites:
- Go >= 1.27
- Docker (optional)
- Redis (optional, for `REDIS` synchronization)

Local run:
```bash
git clone https://github.com/Roshick/manifest-maestro.git
cd manifest-maestro
# optional: create .env
cat > .env <<'EOF'
SERVER_ADDRESS=0.0.0.0
SERVER_PRIMARY_PORT=8080
SYNCHRONIZATION_METHOD=MEMORY
LOG_STYLE=PLAIN
LOG_LEVEL=INFO
EOF

go build ./...
./main
```

Docker build & run:
```bash
docker build -t manifest-maestro:dev .
docker run --rm -p 8080:8080 manifest-maestro:dev
```

Docker Compose (Redis cache):
```bash
docker compose up -d
# set SYNCHRONIZATION_METHOD=REDIS and
# SYNCHRONIZATION_REDIS_URL=redis://:eYVX7EwVmmxKPCDmwMtyKVge8oLd2t81@localhost:6379
```

## API Usage Examples
Responses are gzip‑compressed when the request advertises `Accept-Encoding: gzip` (e.g. with `curl --compressed`); rendered manifests typically compress 5–10x.

Health:
```bash
curl -s --compressed localhost:8080/health/liveness | jq
curl -s localhost:8080/health/readiness | jq
```
OpenAPI & Swagger UI:
```bash
curl -s localhost:8080/swagger-ui/api/openapi.yaml
# Browser: http://localhost:8080/swagger-ui/index.html
```
Metrics (Prometheus):
```bash
curl -s localhost:8080/metrics | head
```
Render a Helm chart from an HTTP repository:
```bash
curl -s --compressed -X POST localhost:8080/rest/api/v1/helm/actions/render-chart \
 -H 'Content-Type: application/json' \
 -d '{
  "reference": {"helmChartRepositoryChartReference": {"repositoryURL": "https://charts.bitnami.com/bitnami", "chartName": "nginx"}},
  "parameters": {"releaseName": "example", "namespace": "demo", "valuesFlat": ["service.type=ClusterIP"]}
 }' | jq '.manifests[0]'
```
Fetch chart metadata from a Git path:
```bash
curl -s --compressed -X POST localhost:8080/rest/api/v1/helm/actions/get-chart-metadata \
 -H 'Content-Type: application/json' \
 -d '{
  "reference": {"gitRepositoryPathReference": {"repositoryURL": "https://github.com/org/repo.git", "reference": "main", "path": "charts/app"}}
 }'
```
Render a Kustomization from a Git path with manifest injection:
```bash
curl -s --compressed -X POST localhost:8080/rest/api/v1/kustomize/actions/render-kustomization \
 -H 'Content-Type: application/json' \
 -d '{
  "reference": {"gitRepositoryPathReference": {"repositoryURL": "https://github.com/org/repo.git", "reference": "main", "path": "deploy/overlays/dev"}},
  "parameters": {"manifestInjections": [{"fileName": "extra.yaml", "manifests": [{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"injected"},"data":{"key":"value"}}]}]}
 }' | jq '.manifests | length'
```
Error sample (chart not found) returns the uniform JSON error model:
```json
{"title":"Helm repository chart not found"}
```

## Endpoints Summary
- `GET /health/liveness`, `GET /health/readiness`
- `GET /metrics`
- `GET /debug/*` (pprof profiler, requires `ENABLE_PROFILER=true`)
- `GET /swagger-ui/*` (Swagger UI assets & OpenAPI spec)
- `POST /rest/api/v1/helm/actions/get-chart-metadata`
- `POST /rest/api/v1/helm/actions/render-chart`
- `POST /rest/api/v1/kustomize/actions/render-kustomization`

## Caching Strategy
- Git ref → commit hash: 30s TTL (configurable via `GIT_REFERENCE_CACHE_TTL`) – keyed by `repositoryURL|gitReference`
- Git repository tarballs: 15m TTL – keyed by `repositoryURL|commitHash`
- Expanded git repository files: 15m TTL – keyed by `repositoryURL|commitHash` (native, per instance)
- Helm repository indexes: 15m TTL – keyed by repository URL (native, per instance)
- Helm charts (OCI): 5m TTL – keyed by fully qualified OCI reference (including version tag)
- Helm charts (HTTP): 15m TTL – keyed by `chartURL|digest`
- Expanded Helm chart files: same TTL as their chart entry – keyed like the chart (native, per instance)

Mechanism: the cache abstraction from [go-autumn-synchronization](https://github.com/Roshick/go-autumn-synchronization) with an in‑memory or Redis backend (select via `SYNCHRONIZATION_METHOD`). Invalidation is time‑based only. Git commit resolution ensures immutability → long TTLs are safe.

Caches only ever hold immutable bytes or immutable derived projections, and every render materializes its own filesystem, so concurrent requests cannot observe each other's mutations. The derived caches above (expanded git files, expanded chart files, parsed index lookups) are backed by the native (non‑JSON) cache and are kept per instance on purpose: sharing them through Redis would cost a JSON round trip per access – exactly the overhead these caches remove. The underlying shareable data (tarball bytes, chart bytes, resolved refs) stays in the Redis‑synchronizable cache, so a Redis deployment still shares the expensive remote fetches while each instance parses cheaply once per retention window.

When Redis is selected, it is connected lazily and every cache call is bounded by a 3s timeout. If Redis is unreachable, slow, or failing, calls transparently fall back to the in‑memory cache (same TTLs) while Redis is retried every 30s – a Redis outage degrades performance but does not fail requests.

## Performance
All measurements below come from the fully in‑memory performance harness in [`test/perf`](test/perf) (no network), which also runs as a golden‑file regression guard in CI:

```bash
# golden tests (big + public fixtures are committed; bigoci lives in test/resources/perf)
PERF_SCENARIOS=big,public,bigoci go test -tags perf -run 'TestPerf$|TestPerfStampede' ./test/perf/
# benchmark
PERF_SCENARIOS=bigoci go test -tags perf -run '^$' -bench BenchmarkPerf ./test/perf/
```

Measured effects of the cache & rendering optimizations (fixtures: ~1.8 MB repo with ~725 KB index / ~3000 chart entries, and a local 3.3 MB chart):

| Warm path | Before | After |
| --- | --- | --- |
| HTTP chart render | ~27 ms | ~0.16 ms (parsed index reused instead of re‑parsed per request) |
| Chart metadata | ~10 ms | ~1.8 ms |
| Kustomize render | ~16 ms | ~7.6 ms (expanded files reused, no per‑request tar extraction) |
| Chart files cache | – | ~19% fewer bytes allocated per warm small‑chart render; ~8.7 ms and ~3.7 MB saved per warm request on the 3.3 MB fixture |
| Single‑parse manifest sorting | – | ~10% faster warm OCI small‑chart render with ~14% fewer allocations; ~36% faster (~64 ms) with ~42% fewer allocations on the 3.3 MB fixture — responses byte‑identical to Helm's |

Profiling shows warm large‑chart renders are now bounded mainly by the YAML → JSON → `map[string]any` conversion required by the generated OpenAPI response contract (~half of render time); the remaining cost is close to the practical floor without changing the API model. Helm dependency resolution may still be CPU heavy for very large charts, and value merging performs deep map merges — watch for very large nested structures.

## Helm Value Merging Order
1. Structured `complexValues`
2. Value files (merged in provided order; later overrides earlier) – missing files error unless `ignoreMissingValueFiles=true`
3. Simple values & flattened pairs (`values`, `valuesFlat`) using Helm's precedence
4. String values (`stringValues`, `stringValuesFlat`) applied last

CRDs & hooks are included by default; disable with `{"includeCRDs": false}` or `{"includeHooks": false}`.

## Security Considerations
- GitHub App private key loaded via `GITHUB_APP_PRIVATE_KEY` (ensure proper secret management)
- No CORS headers are sent, browsers cannot read API responses cross‑origin
- Request bodies are limited to 32 MiB; responses are gzip‑compressed only on explicit client opt‑in via `Accept-Encoding`
- Input validation for request bodies (schema enforcement & malformed body handling)
- Git repository URLs must point to github.com (`https://github.com/<owner>/<repo>`, `git@github.com:<owner>/<repo>` or `ssh://git@github.com/<owner>/<repo>`), so that the GitHub App token is never sent to other hosts
- Kustomizations must not reference remote resources (http(s), ssh or git URLs); only files of the cloned repository are loaded
- Remote code artifacts (Helm charts, Git repos) are fetched & executed only as data (no template execution outside Helm rendering). Review dependencies for supply chain integrity.
- Use Redis AUTH (`SYNCHRONIZATION_REDIS_PASSWORD`) when using Redis
- Run container as non‑root (enhancement pending – scratch base currently inherits root UID)

## Observability
- Metrics: Prometheus format at `/metrics`, including per‑request metrics
- Tracing: OpenTelemetry spans via `otelchi` & `otelhttp` – configure the OTLP endpoint with env vars
- Profiling: `/debug/pprof` for CPU, heap, and goroutine analysis
- Structured logging: slog with customizable key mapping (e.g. `time` → `@timestamp`) and level control

## Development Guide
Install the pinned tool versions (Go, `golangci-lint`) with [mise](https://mise.jdx.dev) via `mise.toml`. Tasks mirror CI:
```bash
mise install
mise run fmt      # gofmt check
mise run lint     # golangci-lint
mise run test     # unit tests
mise run perf     # perf golden tests
```
Redis setup for integration testing:
```bash
docker compose up -d cache
export SYNCHRONIZATION_METHOD=REDIS
export SYNCHRONIZATION_REDIS_URL=redis://:eYVX7EwVmmxKPCDmwMtyKVge8oLd2t81@localhost:6379
./main
```
Update OpenAPI (external module `manifest-maestro-api`): bump the version in `go.mod` after regenerating the spec upstream.

## Testing
- Unit & integration tests run fully offline against the mocks in `test/mock/*` (git, helmremote, clock, cache)
- Service tests focus on provider/render behavior using injected caches; Helm behavior divergences are parity‑guarded against upstream Helm
- Performance behavior is guarded by golden‑file tests (`test/perf`, build tag `perf`) in CI
- Contributions welcome: integration tests for value file precedence and manifest injection edge cases

## Contributing
1. Fork & create a feature branch (`feat/short-description`)
2. Follow [Conventional Commits](https://www.conventionalcommits.org/) (`feat:`, `fix:`, …) – releases are cut automatically from them
3. Add/adjust tests for any behavior change
4. Ensure `go test ./...` passes and lint is clean (`golangci-lint run`)
5. Submit a PR with description & context (link related issues)

## License
MIT – see [LICENSE.md](LICENSE.md).

## Acknowledgements
- [Helm](https://helm.sh/) – chart rendering engine
- [Kustomize](https://kustomize.io/)
- [Chi](https://github.com/go-chi/chi) router & middleware ecosystem
- OpenTelemetry maintainers
- [go-git](https://github.com/go-git/go-git) & supporting billy filesystem
- Prometheus client library
- GitHub API libraries & rate limit helpers
- [go-autumn](https://github.com/Roshick?tab=repositories&q=go-autumn) libraries powering logging, web, and synchronization

---
Questions or ideas? Open an issue or start a discussion.