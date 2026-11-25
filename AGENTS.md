# yotto

Self-hosted manager for downloaded YouTube videos: library UI + playback, yt-dlp downloads, YouTube playlist sync
(deletion detection), playlist-order export. One Go binary serving HTML (templ), JSON API, media streams and
background jobs, backed by SQLite.

## Where things are

- `docs/PLAN.md` – architecture, data model, decisions, open questions. Read before larger changes.
- `docs/milestones/<M>/MILESTONE.md` – scope and checklist per milestone. Keep the checkboxes current.
- `docs/reference/` – facts about the legacy system (youtube-dl-viewer, shell scripts, goext). The legacy cache
  format and the TVC JSON format are specified there and must stay compatible.
- `docs/prototype/yotto-ui.html` – UI prototype; visual reference for layout, density and tokens.
- `_references/` – legacy scripts and order repo (gitignored, contain credentials; never copy secrets out of it).
- Legacy source (read-only): `../youtube-dl-viewer`. Template project for tooling: `../ebook-db-webview`.
- goext (common library) is checked out at `../../bfb/goext`. Changes there must be tagged and pushed by the user:
  say so explicitly when you change it.

## Stack and conventions

- Go, module `yotto`. HTTP via `goext/ginext`: handlers are `func(pctx ginext.PreContext) ginext.HTTPResponse`;
  the `*ginext.AppContext` from `pctx.…Start()` is a `context.Context`, pass it directly.
- DB: SQLite via `goext/sq` + sqlx + `glebarez/go-sqlite` (no CGO). Schema changes only as new files in
  `db/migrations/NNNN_name.sql`; never edit an applied migration. Named params (`:name`, `sq.PP`).
- IDs: bfcodegen CharsetIDs (`//@csid:type [PRE]`), not the ObjectID generator.
- Errors: wrap with `exerr`; do not return bare errors from service code.
- Notifications: `goext/scn` (not go-scn).
- External processes (ffmpeg, ffprobe, yt-dlp, git) via `goext/cmdext`, always with `.Context(ctx)`,
  `.KillProcessGroup()`, `.InheritEnv()` and an explicit `.Dir()`. Plain `.Env()` without `.InheritEnv()` drops PATH/HOME.
  Streams (live transcode) use `.StdoutWriter(w)` + `.DisableOutputBuffering()`.
- Library folders are read-only. yotto never writes into them; generated files go to `/cache`. The only exception is
  the thumbnail-export module, which writes to its explicitly configured target.
- Functional configuration lives in the DB and is edited in the web UI. Env vars only for infrastructure
  (`CONF_NS`, port, `/app` data dir, `/cache` dir, log level).
- One-off tools (legacy imports, cache migration) are separate binaries in `cmd/scripts/<name>`, never subcommands of
  the server binary.
- Every user-visible change (download, deletion detected, title change, preview generated, config change, …) writes
  an event via `services/events`; it shows up in the admin change log.

## Frontend

- Pages are fully server-rendered with templ; JS only adds behaviour.
- TypeScript in `web/ts`, bundled by `_gen/assets` (esbuild Go API). Behaviour attaches via
  `data-ctrl="<name>"` → controller class with `connect()`/`disconnect()`. Small data in `data-props` (templ
  `templ.JSONString`), larger data in `templ.JSONScript`. Live areas are re-rendered server-side as fragments and swapped.
- Hand-written CSS in `web/css`, no Tailwind, no CSS framework. All colours are tokens with light + dark values.
  Compact and information-dense: small paddings, no decorative whitespace.
- The library and watch pages must work well on phones; admin pages only need to be usable.
- templ: an `if` body goes on its own line; use `templ.URL(...)` for hrefs; `*_templ.go` is generated and gitignored.

## Commands

(Available once M0 is done.)

```sh
make build         # generate (enums, ids, templ, assets) → fmt → go build
make run           # build + run locally (CONF_NS=local-host)
make test          # go tests
make lint          # golangci-lint
make docker        # build image
make test-output ROUTE=/api/health   # boot server, curl a route, stop server
```

## Working on milestones

Use the `milestone` skill (`.claude/skills/milestone/SKILL.md`). Commit in small steps directly on the current branch.
