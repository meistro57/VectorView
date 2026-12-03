# AGENTS.md

## Repository Reality Check
- This repo is a small single-binary Go app with one Python helper and one embedded frontend file.
- No existing agent/rule files were found (`.cursor/rules`, `.cursorrules`, `.github/copilot-instructions.md`, `claude.md`, `agents.md`).
- Go unit test file `main_test.go` is present; CI runs `go test ./...`.
- FrontPocket and MindDrill collections (`frontpocket_memory`, `minddrill_research_thoughts`, `minddrill_chat_memory`, `fp_reflections`) are fully supported alongside meta_bridge.

## Essential Commands

## Operator Preferences
- If the user says "update docs and push", treat it as: update docs + commit + push.

### Run / Build / Dependency Maintenance
- `make start` → `./run.sh` (creates `venv/` if missing, installs `requirements.txt`, rebuilds, runs the binary)
- `make run` → runs `go run .`
- `make build` → builds `./vectorview`
- `make tidy` → runs `go mod tidy`
- `make install-dep` → `go get github.com/joho/godotenv`
- `make test` → `go test ./...`
- `make python-test` → `venv/bin/python3 -m unittest discover -s tests`
- `make fmt` / `make vet` → formatting and vet checks
- `make docker-build` / `make docker-up` / `make docker-down` → container workflow

### Direct Commands Seen in README
- `go mod tidy`
- `python3 -m pip install -r requirements.txt`
- `go run .`
- `go build -o vectorview .`
- `./run.sh` (flags: `--no-build`, env: `NO_BUILD=1`, `VECTORVIEW_VENV_DIR`; extra args are forwarded to the binary)

### Verification Command (use after changes)
- `go test ./...`
  - Runs handler tests (`server_test.go`), helper tests (`main_test.go`), and compile checks.
- `python3 -m unittest discover -s tests`
  - Runs the projection-worker suite; set `VECTORVIEW_PCA_BACKEND=numpy` for determinism.
- CI (`.github/workflows/test.yml`) additionally enforces `gofmt`, `go vet`, `staticcheck`, and `go test -race ./...`.

## Configuration
- Copy `.env.example` to `.env`.
- Observed env vars:
  - `QDRANT_URL` (default `http://localhost:6333`)
  - `QDRANT_API_KEY`
  - `VECTORVIEW_PORT` (default `7433`)
  - `VECTORVIEW_MAX_POINTS` (default `2000`)
  - `VECTORVIEW_REDIS_URL` (optional Redis projection cache, layered over the disk cache)
  - `VECTORVIEW_CACHE_TTL_SECONDS` (default `600`)
  - `VECTORVIEW_CACHE_DIR` (default `.cache/projections`, always-on disk projection cache)
  - `VECTORVIEW_CACHE_MAX_MB` (default `512`)
  - `VECTORVIEW_MAX_PROJECTIONS` (default `NumCPU/2`, caps concurrent projection workers)
  - `VECTORVIEW_PROJECTION_QUEUE_SECONDS` (default `30`, wait before returning HTTP 429)
  - `VECTORVIEW_PYTHON` (projection-worker interpreter, default auto-detected venv/python3)
  - `VECTORVIEW_INLINE_PCA_MAX` (default `2000`, point ceiling for the inline Go PCA fallback)
  - `VECTORVIEW_PCA_BACKEND` (worker PCA backend: `auto`, `torch`, `cupy`, `numpy`; also read by `tests/test_pca_gpu.py`)
  - `VECTORVIEW_STRICT_CONFIG` (default `false`, exit non-zero when the boot config report warns)
  - `VECTORVIEW_PCA_GPU_THRESHOLD` (default `20000000`; `auto` stays on numpy below this rows×dims work)
  - `VECTORVIEW_PAYLOAD_MAX_CHARS` (default `400`, trims long payload strings in list responses)
  - `VECTORVIEW_COLLECTIONS_TTL_SECONDS` (default `30`, catalog cache; `0` disables)
  - `VECTORVIEW_TOKEN` (optional; when set, `/api/*` requires `Authorization: Bearer <token>`, `X-VectorView-Token`, or `?token=`)
  - `VECTORVIEW_SEMANTIC_PROVIDER` (default `auto`, supports `auto`, `ollama`, `openrouter`, `openai`)
  - `VECTORVIEW_OLLAMA_URL` (default `http://localhost:11434`)
  - `VECTORVIEW_EMBED_MODEL` (default `nomic-embed-text`)
  - `OPENROUTER_API_KEY` / `VECTORVIEW_OPENROUTER_API_KEY` (required for Gemini Embedding 2 and any 3072-dim collection)
  - `VECTORVIEW_OPENROUTER_BASE_URL` (default `https://openrouter.ai/api/v1`)
  - `VECTORVIEW_OPENROUTER_MODEL` (default `google/gemini-embedding-2`)
  - `VECTORVIEW_FRONTPOCKET_LIVE` (default `true`)
  - `VECTORVIEW_FRONTPOCKET_COLLECTIONS` (default `frontpocket_memory,minddrill_research_thoughts,minddrill_chat_memory,fp_reflections`)

## Architecture and Data Flow

### High-level shape
- `main.go`: startup, Qdrant HTTP client, projection worker process management, caches, embedding providers, static embed.
- `embedding.go`: semantic-search provider/model/dimension resolution and validation.
- `config.go`: environment parsing, startup config report, projection-worker probe.
- `server.go`: `server` struct, route table, and one method per API route.
- `tests/test_pca_gpu.py`: projection-worker test suite.
- `pca_gpu.py`: subprocess worker for projection (`pca` / `random` / `tsne` / `umap`).
- `static/index.html`: entire frontend (HTML + CSS + JS + shaders + controls) in one file.

### Backend request flow
1. Browser loads `/` from Go `http.FileServer` over embedded `static/*`.
2. Frontend calls API routes on same origin:
   - `GET /api/collections`
   - `GET /api/points?collection=&limit=&projection=&vector_name=&append_from=`
   - `GET /api/search?collection=&q=&limit=&projection=&vector_name=`
   - `GET /api/semantic-search?collection=&target_collection=&q=&limit=&projection=&vector_name=`
   - `GET /api/highlight?collection=&since=` (one-shot catch-up for external highlight triggers; live updates arrive over `/api/stream`)
   - `GET /healthz` (Qdrant reachability, cache backends, projection slot usage)
   - `GET /api/collections/{collection}/points/{point_id}` (full payload for one point)
3. Backend talks to Qdrant using raw HTTP (`/collections`, `/collections/{name}`, `/collections/{name}/points/scroll`, `/collections/{name}/points/search`).

### Projection paths (important)
- `/api/points`: Go serves from Redis cache when available; otherwise spawns `pca_gpu.py` (`exec.CommandContext`) and stores response in Redis.
- `/api/points` also supports incremental append (`append_from`) for random projection when a cached base subset exists.
- `/api/search` and `/api/semantic-search` both call `pca_gpu.py` via stdin for projection consistency.
- Projection worker chooses the most common dense vector dimension (or requested named vector) and skips incompatible vectors.

## Code Organization Notes
- Backend is a single `package main` file; shared logic is not split into packages yet.
- Frontend has no Node/build tooling. Three.js is vendored under `static/vendor/three` and wired through the import map, so the embedded binary works offline.
- Static assets are embedded with `//go:embed static/*`, so frontend changes require rebuilding/rerunning Go app.

## Conventions and Patterns Observed
- Go style is `gofmt`-compatible with tabs and minimal abstraction.
- Qdrant access is via handwritten structs and `encoding/json`, not an SDK.
- Handlers call `setCORS(w)` and write JSON via `writeJSONValue` / `writeJSONError`.
- `compressionMiddleware` gzips API and static responses (skips SSE/ws, HEAD, Range, and 204/304); `staticFileHandler` adds immutable cache headers for `/vendor` and `/fonts`.
- The collection catalog is probed in parallel (8 workers) and cached for `VECTORVIEW_COLLECTIONS_TTL_SECONDS`; the 64-point vector scroll only runs when the collection config does not report a dense vector size.
- Keyword search uses Qdrant `scroll` + `filter.should` over multiple payload keys and case variants across meta_bridge and FrontPocket fields.
- Semantic search resolves provider/model per collection (`embedding.go`): per-request `provider`/`model`/`dimensions` wins, then a concrete `VECTORVIEW_SEMANTIC_PROVIDER`, then payload `embedding_provider`/`embedding_model`/`embedding_dimensions`, then dimensions (3072 → OpenRouter Gemini Embedding 2, 1536 → OpenAI, else Ollama). OpenRouter requests pin `dimensions` to the collection vector size; a returned vector whose length differs from the collection fails with an actionable error. Responses include an `embedding` metadata object.
- `/api/highlight` (`POST`) stores in-memory highlight events (`ids`, optional `focus_id`) per collection for UI polling.
- `/api/collections` includes projection status fields (`projection_ready`, `projection_note`) by probing sample vectors.
- Frontend clustering color key is resolved per load: `Color By` defaults to `auto`, which samples the loaded points and keeps the first field with ≥60% coverage and 3-12 distinct values (`source` chain, then `channel`, `speaker`, `author`, `memory_kind`, `source_type`, `type`, `ai_model`, `project`, `strategy`). `time` is a special mode that bypasses clusters and paints `ts`/`timestamp` as a gradient.
- Palette slots are ranked by cluster size (`buildClusterMap`), and `getAdjustedPaletteColor` shifts hue/dims per palette lap so clusters past `activePalette.length` never silently reuse an identical colour.
- `getSignalTitle` falls back to `Author · Channel` (then either alone) so chat collections render readable rows in the Outliers panel and Similar Signals instead of `Signal <uuid>`.
- `extractClusterKey` still resolves the `source` chain (`file_source`, `source_title`, `attachment_filename`, `sources`, ...) and supports composites like `channel_author`; the Signal Inspector surfaces `author` as **Posted By** and `channel` directly under the ID for chat collections.

## Gotchas / Non-obvious Behaviors
- `pca_gpu.py` is discovered by `pcaScript()` in executable dir (using `filepath.Dir(exe)`) or fallback path `pca_gpu.py` from cwd.
- `QDRANT_API_KEY` is passed via `cmd.Env` and forwarded as an `api-key` header in `pca_gpu.py`.
- UMAP and t-SNE projections require optional Python deps (`umap-learn`, `scikit-learn`) in runtime environment.
- Redis cache is only active when `VECTORVIEW_REDIS_URL` is configured and ping succeeds.
- Collection picker options are disabled when `projection_ready` is false; labels include point count, vector dim, and projection note.
- `setCORS` sets `Access-Control-Allow-Origin: *` and `Content-Type: application/json` globally for API responses.

## Practical Agent Workflow for This Repo
1. Read `main.go`, `pca_gpu.py`, and `static/index.html` before changing behavior (cross-language flow is tightly coupled).
2. If changing projection behavior, verify both `/api/points` and `/api/search` paths (they are intentionally different).
3. After edits, run `go test ./...`.
4. If you changed Python worker behavior, also run at least one end-to-end manual check via `make run` against a live Qdrant collection.

## File Map
- `main.go` — server + API + inline PCA + embedding providers
- `embedding.go` — embedding provider/model/dimension resolution
- `main_test.go` — unit tests for collection detection, embeddings, and projection
- `embedding_test.go` — embedding provider resolution and dimension validation tests
- `server_test.go` — handler tests against a fake Qdrant
- `config.go` / `server.go` — configuration, route table, and handler methods
- `Dockerfile` / `compose.yaml` — container image (app + Qdrant) and healthcheck
- `pca_gpu.py` — full-collection PCA worker
- `static/index.html` — HUD markup + import map
- `static/css/app.css` — all HUD/scene styles
- `static/js/app.js` — UI, scene, and rendering logic
- `static/js/shaders.js` — GLSL sources for point layers and trail passes
- `static/js/api.js` — auth token + API error-envelope helpers
- `static/vendor/three/` — vendored three.js build and ConvexGeometry/ConvexHull addons
- `static/fonts/` — vendored Orbitron/Share Tech Mono files referenced by `app.css`
- `.github/workflows/test.yml` — CI test workflow (`go test ./...`)
- `Makefile` — canonical developer shortcuts
- `.env.example` — runtime configuration template
- `requirements.txt` — Python dependencies (core `numpy`, optional projection backends commented out)
- `run.sh` — bootstrap/run entrypoint: ensure `venv/`, install requirements, rebuild, launch `./vectorview`
