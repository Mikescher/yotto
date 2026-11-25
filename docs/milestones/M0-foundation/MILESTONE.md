# M0 – Fundament

**Status:** fertig · **Abhängigkeiten:** keine

## Ziel

Ein leeres, aber vollständig baubares und deploybares Gerüst: Server startet, Login funktioniert, Layout mit Logo
und Light/Dark steht, CI baut und deployt das Image. Alle späteren Meilensteine hängen nur noch Fachlogik an.

## Aufgaben

### Projekt & Build
- [x] `go.mod` (Modul `yotto`, goext v0.0.648, templ, gin, sqlx, glebarez/go-sqlite, zerolog, esbuild)
- [x] Struktur wie in PLAN §3, `cmd/yotto/main.go` mit Subcommands (`serve`, später weitere)
- [x] `config.go` / `configNamespaces.go` (`CONF_NS`: local-host, local-docker, production) mit confext-Overrides;
      Env nur für Infrastruktur: Port, `DATA_DIR` (/app), `CACHE_DIR` (/cache), `LOG_LEVEL`
- [x] `cmd/scripts/` als Ort für Einmal-Werkzeuge anlegen (eigene `main`-Pakete, teilen `db/` und `services/legacy`)
- [x] goext auf die Version mit erweitertem `cmdext` heben (v0.0.648: Context, Dir, InheritEnv, Prozessgruppen-Kill, ungepuffert)
- [x] `init.go` (exerr, zerolog), `dgi.go` + `_data/dgi.sh`, `errorTypes.go`
- [x] Makefile nach Vorlage ebook-db-webview: `build`, `run`, `generate` (enums, ids, templ, assets), `fmt`, `lint`,
      `test`, `docker`, `push`, `test-output`
- [x] `_gen/assets`: esbuild-Go-API bündelt `web/ts/main.ts` → `webassets/dist/app.<hash>.js`, CSS → `app.<hash>.css`,
      Manifest für templ (Asset-URLs mit Hash, `Cache-Control: immutable`)
- [x] `tsconfig.json` (strict), optional `make tscheck` via `npx tsc --noEmit`
- [x] `.gitignore` ergänzen (`*_templ.go`, `*_gen.go`, `webassets/dist`, `DOCKER_GIT_INFO`)

### Docker & CI
- [x] Dockerfile: Builder `golang:1-trixie`, Runtime `debian:trixie-slim` + ffmpeg, python3, deno, git, openssh-client,
      ca-certificates, tzdata; `EXPOSE 80`, Volumes `/app` und `/cache`
- [x] Zugriff auf private goext-Abhängigkeit ohne Key im Repo (BuildKit-Secret bzw. CI-Secret)
- [x] `.gitea/workflows/build_and_deploy.yml` nach Vorlage (test, lint, build+push, deploy per SSH → `/var/docker/__run/yotto.sh`)
- [x] Beispiel-Startskript `_data/yotto.sh` (analog `youtube-dl-viewer.sh`, ro-Mounts für `/data/…`)

### Datenbank
- [x] `db/`: Öffnen mit WAL, `foreign_keys`, `busy_timeout`; `sq.NewDB` mit Default-Convertern
- [x] Migrationsrunner (embed `db/migrations/*.sql`, `PRAGMA user_version`, in Transaktion)
- [x] Migration 0001: `settings`, `accounts`, `sessions`, `events`
- [x] csid-IDs via bfcodegen (`_gen/id-generate.go`)

### HTTP & Auth
- [x] Router mit Gruppen `/`, `/api`, `/media`, `/static`; Middleware: Logging, gzip (nicht für `/media`), Recovery
- [x] Erststart: Admin-Account mit generiertem Passwort (Klartext in DB), einmalige Log-Ausgabe
- [x] Login-Seite (nur Passwort), Session-Cookie, Logout, CSRF-Token, Login-Rate-Limit
- [x] `yotto reset-password` Subcommand
- [x] HMAC-Secret in `settings` für spätere signierte Medien-URLs
- [x] `/api/health` (Version, Commit, DB ok)

### Frontend-Basis
- [x] `views/layout.templ`: Top-Bar (Logo, Platz für Playlist-Dropdown/Suche/Werkzeuge, Jobs-Pill, Theme, Verwaltung),
      Main, Footer; Admin-Layout mit Navigationsleiste (mobil als Drawer)
- [x] Footer wie ebook-db-webview: Kontext-Slot links, DB-Zeit / Render-Zeit / Commit rechts (Timing-Middleware,
      DB-Zeit über sq-Listener aufsummiert, Platzhalter beim Rendern ersetzt)
- [x] Logo als SVG-Komponente + Favicon (YouTube-artiges Badge mit Download-Pfeil und Strich,
      Schriftzug "YoTto" – T und t dürfen nicht verschmelzen, kein negatives Letter-Spacing)
- [x] CSS-Grundlage: Tokens (Light/Dark über `prefers-color-scheme` + `data-theme`), Typo, Buttons, Formulare, Tabellen,
      Chips, Boxen – Stil wie Prototyp (`docs/prototype/yotto-ui.html`)
- [x] TS-Kern: Controller-Registry (`data-ctrl`), Props-Reader (`data-props`, JSON-Script), DOM-/Fetch-Helfer, Prefs,
      Theme-Umschalter, Popover-/Dropdown-Komponente (Icon-Button + Menü, mobil als Bottom-Sheet), Toasts
- [x] Leere Seiten: Bibliothek (Platzhalter), Verwaltung → Übersicht (Version/Commit)

## Akzeptanzkriterien

- `make build && make run` startet lokal, Login mit geloggtem Passwort klappt, Theme-Umschaltung bleibt erhalten.
- `make docker` baut ein Image, `docker run -v ./_run-data/app:/app` startet und legt DB + Admin an.
- Push auf master baut und deployt (Deploy-Schritt darf bis M9 auf eine Test-Instanz zeigen).
- Seite rendert ohne JS vollständig (JS nur für Interaktion).

### Prüfstand (2026-11-25)

- Lokal: verifiziert. `make build`, Server mit `CONF_NS=local-host`, Login mit dem Admin-Passwort, Theme „Dunkel“ bleibt
  nach Reload und Seitenwechsel erhalten (Chrome, Desktop und 390 px, Light/Dark, keine Konsolenfehler).
- Docker: verifiziert mit vendorter goext-Kopie statt BuildKit-Secret (kein Deploy-Key lokal); Container legt
  `yotto.db` und Admin an, `/api/health` ok, gehashte Assets werden ausgeliefert. `make docker` selbst braucht `.secrets/deps-key`.
- Push/Deploy: nicht prüfbar (kein Push erlaubt, CI-Secret `GOEXT_DEPS_KEY` und Zielhost fehlen).
- Ohne JS: verifiziert über das HTML (alle Inhalte, Navigation, Abmelde-Formular server-gerendert) und mit
  entfernter `js`-Klasse (Admin-Navigation mobil als Linkliste); nur Theme-Menü und Drawer brauchen JS.
