# Referenz: goext, go-scn, ebook-db-webview

## ebook-db-webview (Vorlage für Tooling & Struktur)

- Struktur: `cmd/server`, `api/{router.go,handler,middleware}`, `application/{appimpl}`, `jobs/`, `db/`, `models/`,
  `views/*.templ`, `webassets/` (go:embed), `_gen/` (bfcodegen-Mains), `_data/dgi.sh`, `config.go`,
  `configNamespaces.go` (`CONF_NS`: local-host, local-docker, develop, staging, production), `init.go`, `dgi.go`.
- Makefile: Tools versioniert in `_build/tools/<tool>_<vers>` (templ v0.3.1001, swag v1.16.4, golangci-lint v2.10.1);
  `build: generate fmt swagger` + `go build -o _build/server ./cmd/server`; `docker`/`push` taggt
  `{HASH, <branch>-latest, latest}` unter `registry.blackforestbytes.com/`; `make test-output ROUTE=…` bootet den
  Server, curlt die Route, killt ihn wieder.
- Dockerfile: Builder `golang:1-bookworm` mit SSH-Key für private goext-Abhängigkeit, Runtime `alpine:3` + ffmpeg.
  **Achtung:** dort liegt der Deploy-Key (`.secrets/deps-key`) im Git → in yotto als CI-Secret / BuildKit-Secret lösen.
- CI (`.gitea/workflows/build_and_deploy.yml`): Push auf master → Jobs `test`, `static_analyze_lint`, `build`
  (`make docker && make push`, Secret `DOCKER_REG_PASS`) parallel; `deploy` nach `build` per
  `appleboy/ssh-action` (`deploybot@mikescher.com:7919`, Secret `SSH_KEY_MSCOMDEPLOYBOT`) → Host-Skript unter `/var/docker/__run/`.
- templ: `Layout(title, …, body templ.Component)`, Seitendaten als typisierte Structs, Render in Buffer → `ginext.Data`.
  JS: eine IIFE ohne Build, CSS: eine Datei. Assets mit `?cachebust=<commit>`.
- Handler-Signatur: `func(pctx ginext.PreContext) ginext.HTTPResponse`; `*ginext.AppContext` ist `context.Context`.

## goext v0.0.647 (go 1.26.10)

- **ginext**: Gin-Wrapper. `pctx.URI(&u).Query(&q).Body(&b).Start()`, Responses `JSON`, `Data`, `Redirect`,
  `File`, `Download`, **`Seekable(name, mime, io.ReadSeeker)`** (http.ServeContent → Range/206 korrekt),
  `SessionObject`-Interface für Auth. API-Änderung: `ListenAndServeHTTP` liefert jetzt `(chan error, *http.Server, error)`.
  Default-Request-Timeout 120 s gilt für Handler-ctx, nicht für ServeContent-Writes – für Streams trotzdem prüfen.
- **sq**: sqlx-basiert, mit glebarez/modernc SQLite getestet. `sq.NewDB(xdb, DBOptions{RegisterDefaultConverter…})`,
  Named Params `sq.PP`, `QuerySingle[T]`, `QueryAll[T]`, `InsertSingle`, `UpdateSingle`, `Paginate[T]`, Transaktionen,
  Typ-Konverter (bool, time ↔ unix-millis, rfctime, `JsonObj`/`AutoJson[T]` ↔ TEXT, Enums), Pre/Post-Listener.
  **Keine Migrationen** → eigener Runner (`PRAGMA user_version` + eingebettete `.sql`).
- **cmdext**: `cmdext.Runner("yt-dlp").Args(…).Timeout(…).ListenStdout(fn).ListenStderr(fn).Run()`.
  Für yotto erweitert (ab der nächsten goext-Version nach v0.0.647):
  - `.Context(ctx)` – Abbruch killt den Prozess, Fehler matcht `ErrCanceled` und `ctx.Err()`, `CommandResult.CommandCanceled`
  - `.Dir(path)` – Working-Dir
  - `.InheritEnv()` – `os.Environ()` + Overrides (ohne: `.Env()` ersetzt weiterhin das ganze Environment)
  - `.KillProcessGroup()` – unix: eigene Prozessgruppe, Timeout/Abbruch killt auch Enkel (yt-dlp → ffmpeg). Immer setzen.
  - `.DisableOutputBuffering()` – `StdOut`/`StdErr` bleiben leer, Listener laufen weiter
  - `.StdoutWriter(w)` – rohe Bytes nach `w` (z. B. HTTP-Response bei Live-Transcode); Schreibfehler killt den Prozess
  - `.SplitOnCarriageReturn()` – Zeilen-Listener trennen auch an `\r` (Fortschrittsausgaben)
  - `.Stdin(r)`
- **bfcodegen**: Enums (`//@enum:type`), **CharsetIDs** (`//@csid:type [PRE]`, 24 Zeichen, für SQLite geeignet);
  `//@id:type` erzeugt Mongo-ObjectIDs (ungeeignet).
- **exerr**: `exerr.New/Wrap(...).Str().Int().Build()`, eigene Typen via `exerr.NewType`, Listener.
- **confext**: `ApplyEnvOverrides(prefix, &cfg, "_")` (kein float/slice; custom int-Typen überlaufen > 127).
- **scn**: Nachfolger von go-scn. `scn.New(key).Message(title).Channel(c).Content(body).SenderName(n).Priority(p).MessageID(id).Send(ctx)`.
  Deterministische `MessageID` macht Retries idempotent. Fehlertypen ErrAuthFailed/ErrQuota/…
- **googleapi**: nur Gmail; kein YouTube. → YouTube Data API selbst (einfacher HTTP-Client mit API-Key).
- Sonstiges: langext (Ptr, Arr*, StrLimit, FormatBytes, RandBase62), dataext (LRUMap, SyncMap, PubSub, Broadcaster,
  MultiMutex, DelayedCombiningInvoker), syncext, timeext, rfctime, cryptext (`PronouncablePassword`), wsw (WebSocket), fsext.

## go-scn

Modulcache enthält nur `v0.0.0-20250115080244-b01a8ca13aba`; dessen `go.mod` deklariert `module go-scn`
→ per Pfad `git.blackforestbytes.com/BlackForestBytes/go-scn` nicht installierbar, sendet noch `user_id`,
`SenderName()` überschreibt `content`. **Entscheidung: `goext/scn` verwenden.**
