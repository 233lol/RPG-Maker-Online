# AGENTS.md

RPG Maker Online (RMO): a Go single binary that serves a browser game manager and runs RPG Maker MV/MZ games on per-game subdomains with database-backed cloud saves. `README.md` is the user-facing reference for flags, deployment, and behavior; this file covers how to work on the code safely.

## Build and verify

- Use **pnpm** (not npm). Each of `web/runtime`, `web/admin`, and `tests/e2e` has its own `package.json`/lockfile; run installs per directory.
- `pnpm run check` = typecheck both frontends + build cheat UI, runtime, admin. **Run it before `go build`**: all three outputs are embedded via `go:embed` (`embed.go`), so source changes are not in the binary until rebuilt.
- Standard order: `pnpm run check` → `go test ./... -count=1` → `go build -o rmo.exe .`. `.\build.ps1` automates submodule init, installs, build, tests, and exe build.
- Always build/test from the repo root (Go package `main` is root-level, no `cmd/`).
- Runtime rebuild only: `pnpm run build:runtime` (esbuild → `web/runtime/dist/runtime.js`). Admin only: `pnpm run build:admin` (Vite → `web/admin/dist`, served from embedded FS with SPA fallback).
- Never hand-edit `web/*/dist` or generated cheat UI files; regenerate them.

## Cheat UI submodule (easy to break)

- Cheat UI source is git submodule `third_party/cheat-ui` (upstream `233lol/RPG-Maker-MV-MZ-Cheat-UI-Plugin-Plus`). Its generated JS under `cheat-engine/www/cheat/**` is **gitignored inside the submodule** but embedded from the working tree into `rmo.exe`.
- Fresh clone: `git submodule update --init --recursive`, then `pnpm run build` (or `build:cheat`) builds it if generated assets are missing. `scripts/build-cheat.mjs` skips when assets already exist; use `pnpm run build:cheat:force` only after updating the submodule.
- If generated JS is missing, Go still compiles (tracked HTML/CSS/fonts exist) and embedded cheat is disabled silently; `TestCheatPluginInjectionAndStaticServing` logs and skips only the embedded assertions.
- `/cheat/*` precedence: explicit `-cheat-dir`/`RMO_CHEAT_DIR` → game-local `<webroot>/cheat/init/import.js` → embedded copy. `-no-cheat`/`RMO_NO_CHEAT` disables only the bundled copy. Loader is injected into the index response; never write to game directories.
- Two RMO runtime fixes depend on cheat UI DOM (`web/runtime/src/index.ts`): retargeting modifier shortcuts from hidden/off-screen inputs to `window`, and marking closed full-screen `#app` as `data-rmo-cheat-idle="1"` (`pointer-events:none`) so clicks reach the canvas. Keep `#rmo-sync-host` above `#app` (`z-index: 2147483647 !important` in `ui.ts`). Re-run `tests/e2e/cheat.mjs` and `tablet.mjs` after touching overlay/cheat logic.

## Architecture facts that matter

- Host routing in `server.go`: manager on the base host; any `<key>.<GameBaseDomain>` host is a game origin (`GameBaseDomain` defaults `localhost`). Game auth is a one-time launch ticket → host-only `_rmo_rt` cookie (`auth.go`, `handleGameEnter` in `runtime.go`). Manager session cookie is `rmo_session`.
- `runtime.go` injects `window.__RMO_BOOT__` (inline save snapshot + tombstones) and `/_rmo/runtime.js` into the original `index.html` **in the HTTP response only**. Game files and their `save/` folder are read-only; static serving uses `os.Root` and blocks `/save` and `/_rmo`. All HTML child pages get `runtime.js` too.
- Runtime bridge (`web/runtime/src/`): fake NW.js (`nw`, `process`, `require` allowlist, `Buffer`, `fs`/`path` shims) so MV/MZ use their native file-mode saving against a virtual FS (`vfs.ts`). Writes under `<webroot>/save/` go to the server DB, `<webroot>/cheat-settings/` mirrors to origin `localStorage`, game assets are read-only, other writes are session scratch. Never persist scratch writes to disk.
- Save sync (`sync.ts`): diff local vs synced state, per-file `X-RMO-Base-Version`; `409` = conflict (pause + UI modal, manual overwrite/keep local); tombstones are included in the boot snapshot so recreated files don't false-conflict; pending writes are journaled in `localStorage` (large payloads IndexedDB) and recovered at boot. Preserve these server/client invariants when changing save APIs.
- Manager API is under `/api/v1/*` (`api.go`, `auth.go`, `runtime.go`); non-GET mutations check `sameOrigin`. Game detail responses (`GET /api/v1/games/{id}`) must not expose `root_path`/`web_root` to regular users (`handleGameRoot` sanitizes; covered by Go tests).
- SQLite via `modernc.org/sqlite`, `store.go`: `MaxOpenConns(1)`, schema created idempotently in `migrate()`, no migration framework. Save rows are soft-deleted tombstones with monotonic `version`; keep the "version mismatch → conflict" rules intact. `save_revisions.reason` values: `game`, `import`, `import-local`, `restore` (frontend `reasonLabel` maps them).
- Save summaries (`saves_meta.go`): MV saves are LZString-base64 decoded (Go port), MZ saves are zlib streams stored as UTF-8-encoded binary JS strings; only top-level JsonEx JSON fields are read. Parsing is best-effort/cached by file SHA + game updated time; unknown/custom files must degrade to plain entries.
- `local_import.go`: admin-only import reads original `save/` dirs (`<webroot>/save`, then `<root>/save`) into the current admin's cloud saves, skipping unchanged/invalid files and never modifying originals.
- Manager frontend (`web/admin/src/`): Vue 3 + Element Plus + Vue Router, no Pinia. `api.ts` serializes plain-object bodies to JSON and handles `/api/v1`; Vite dev server proxies `/api` and `/launch` to `127.0.0.1:8080`. PWA files live in `web/admin/public` (Vite copies to dist); service worker is registered in production builds only and deliberately skips `/api/`, `/launch/`, and game paths. Bump `VERSION` in `sw.js` for cache-breaking shell changes. Touch layout overrides live in `style.css` under `@media (pointer: coarse)`; scoped SFC styles may require `!important`.
- Tablet game controls are in `web/runtime/src/touch.ts`; they synthesize DOM key events for engine `Input` (state is keyed by logical button name via `Input.keyMapper`, not raw keyCode). Toggle state persists in origin `localStorage` under `__rmo_touch_controls__`.

## Testing

- Go tests need no real games: `go test ./... -count=1` (`go test -run TestName ./... -v` for one). HTTP tests call `app.ServeHTTP` directly with `Host` headers/cookies via helpers in `app_test.go`. Embedded-cheat assertions require built cheat assets.
- Playwright E2E scripts in `tests/e2e` drive local Edge/Chrome via `playwright-core` (no browser download; override with `RMO_BROWSER`). Install once with `pnpm --dir tests/e2e install`. They require a **running server on the target port** with admin `admin/admin12345` and one MV + one MZ game registered; common env: `RMO_BASE`, `RMO_USER`, `RMO_PASS`, `RMO_HEADLESS=0`, `RMO_SHOTS`.
- Defaults: `smoke.mjs`, `extended.mjs`, `journal.mjs` use `:8080` and `smoke.mjs` defaults to game IDs `1,2` (`RMO_GAMES` overrides; extended/tablet/features find games by engine). `fresh-ui.mjs`, `tablet.mjs`, `features.mjs`, `cheat.mjs` use `:8090`. `fresh-ui.mjs` requires a pristine DB (no users) and scans `RMO_GAME_PATH`.
- **`features.mjs` deletes the admin's active MV/MZ saves on the target server before re-importing desktop saves.** Only run it against a dedicated test DB (e.g. `.\rmo.exe -addr 127.0.0.1:8090 -data .\feature-data`), never a real `data/` directory.
- Local real-game E2E defaults reference samples on this machine (`CallGate` MV and `Chronicles of Pleasure...` MZ under `C:\Users\fjf\Desktop\game`); override with `RMO_MV_ROOT`/`RMO_MZ_ROOT`/`RMO_MV_DIR`/`RMO_MZ_DIR`. There is no single root `test` script; verify Go tests plus the relevant E2E scripts (`cheat`, `tablet`, `features`, `extended`, `journal`, `smoke`).
- `cheat.mjs` and `tablet.mjs` can catch overlay regressions that unit tests cannot (e.g. cheat layer blocking pointer events, touch hit-testing). `node tests/e2e/ui-shots.mjs` saves visual screenshots to temp (`RMO_SHOTS` to change).
