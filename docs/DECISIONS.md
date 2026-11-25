# Entscheidungen (autonomer Lauf)

Offene Punkte, die ohne Rückfrage entschieden wurden. Format: Datum · Meilenstein · Entscheidung · Begründung.

- 2026-11-25 · M0 · Dry-Run in Dev: `Config.ForceDryRun` (an in `local-host`/`local-docker`, aus in `production`) erzwingt Dry-Run unabhängig von der DB-Einstellung `dry_run`; kein Env-Override. · Dev-Instanzen dürfen nie nach außen wirken; Env bleibt reine Infrastruktur.
- 2026-11-25 · M0 · CSRF als Double-Submit-Cookie: `yotto_csrf` (HttpOnly, SameSite=Lax), Token im Formularfeld `_csrf` oder Header `X-CSRF-Token` (Seiten liefern es per `<meta name="csrf-token">`), zusätzlich Ablehnung fremder `Origin`-Header. · Braucht keine Session, schützt damit auch das Login-Formular; zustandslos.
- 2026-11-25 · M0 · Sessions speichern nur SHA-256 des Cookie-Tokens (`sessions.token_hash`), 90 Tage gleitend (Verlängerung höchstens alle 10 min). · Ein DB-Leak liefert keine gültigen Cookies; Schreiblast pro Request bleibt gering. Passwörter bleiben gewollt Klartext.
- 2026-11-25 · M0 · Login-Rate-Limit im Speicher: 10 Fehlversuche je IP und 100 global pro 15 min, danach 429 auch bei richtigem Passwort. · Hinter dem Reverse-Proxy ist die Client-IP fälschbar, das globale Limit deckelt das; Reset bei Neustart ist akzeptabel.
- 2026-11-25 · M0 · goext im Docker-Build über BuildKit-Secret `deps_key` (Makefile `DEPS_KEY`, Default `.secrets/deps-key`, gitignored; CI-Secret `GOEXT_DEPS_KEY`). Nur der öffentliche Host-Key liegt als `_data/known_hosts` im Repo. · Kein Schlüssel in Repo oder Image-Layer.
- 2026-11-25 · M0 · deno kommt per `COPY --from=denoland/deno:bin-2.9.8` ins Image. · Debian trixie paketiert deno nicht.
- 2026-11-25 · M0 · Tabelle `events` ohne Foreign Keys. · Das Änderungslog muss gelöschte Playlists, Videos, Jobs und Accounts überdauern.
- 2026-11-25 · M0 · `webassets/dist/.gitkeep` ist eingecheckt (embed `all:dist`), `tools.go` (Build-Tag `tools`) hält esbuild und bfcodegen in go.mod/go.sum. · Build und Tests scheitern nicht vor dem ersten `make generate`; `go mod tidy` ignoriert `_gen/` und würde die Generator-Abhängigkeiten sonst entfernen.
- 2026-11-25 · M0 · golangci-lint v2.15.0 statt v2.10.1 aus der Vorlage, Konfiguration in `.golangci.yml` (v2-Format). · Passt zur Go-1.27-Toolchain; `--skip-dirs` der Vorlage gibt es in v2 nicht mehr.
- 2026-11-25 · M0 · `_data/yotto.sh` veröffentlicht auf `127.0.0.1:9322` (alter Viewer: 9321), `/cache` → `/media/youtube-dl-viewer-cache` wie in PLAN §1. · Beide können bis M9 parallel laufen; yotto schreibt nur in eigene Unterordner (`thumb/`, `preview/`, `transcode/`).
- 2026-11-25 · M0 · Version = `git describe --tags --always --dirty` aus `DOCKER_GIT_INFO`; im Docker-Build kommt die Datei aus dem Build-Kontext (`.git` ist per `.dockerignore` ausgeschlossen). · Keine zweite Versionsquelle pflegen.
