# yotto – Plan

yotto ersetzt vier lose gekoppelte Teile (yt-backup, tvc-youtube-playlists, sync-youtube-dl-viewer-data,
youtube-dl-viewer) durch **eine Go-Binary**: Web-UI, REST-API, Streaming, Hintergrundjobs, SQLite.

- Ausgangsanforderungen: [INITIAL_PROMPT.md](INITIAL_PROMPT.md)
- Kurzfassung: [INITIAL_OVERVIEW.md](INITIAL_OVERVIEW.md)
- Referenzen: [reference/youtube-dl-viewer.md](reference/youtube-dl-viewer.md), [reference/scripts.md](reference/scripts.md),
  [reference/goext-and-tooling.md](reference/goext-and-tooling.md)
- UI-Prototyp: [prototype/yotto-ui.html](prototype/yotto-ui.html)

## 1. Leitentscheidungen

| Thema | Entscheidung | Begründung |
|---|---|---|
| Sprache/Runtime | Go ≥ 1.26.10 (goext-Minimum), Modul `yotto` | wie ebook-db-webview |
| HTTP | `goext/ginext` (Gin) | Vorlage, `Seekable()` für Range-Requests |
| Templates | `a-h/templ` v0.3.x, alles server-gerendert | Seite ist beim ersten Byte vollständig |
| DB | SQLite (WAL, foreign_keys) über `goext/sq` + sqlx + `glebarez/go-sqlite` (pure Go, kein CGO) | goext-Standard, einfacher Build |
| Migrationen | eigene: eingebettete `db/migrations/NNNN_*.sql`, Stand in `PRAGMA user_version` | sq hat keine |
| IDs | `bfcodegen` CharsetIDs (`//@csid:type`), z. B. `PLY…`, `VID…`, `JOB…` | ObjectID-Variante ist Mongo-spezifisch |
| Fehler/Logs | `exerr` + zerolog | goext-Standard |
| Notifications | **`goext/scn`** (nicht go-scn) | go-scn hat falschen Modulpfad und Bugs |
| Frontend-JS | TypeScript, gebündelt mit **esbuild über die Go-API** (`_gen/assets`) → kein Node im Build; `tsc --noEmit` optional als Lint | ein Build-Werkzeug, typsicher |
| CSS | handgeschrieben, Custom Properties, Light/Dark, keine Frameworks | Vorgabe |
| Konfiguration | Infrastruktur per Env (`CONF_NS`, Port, Pfade); **alles Fachliche in der DB, editierbar im UI** | Vorgabe |
| Container | Multi-Stage; Runtime **debian:trixie-slim** + ffmpeg + python3 + deno + git + openssh-client | yt-dlp braucht Python und für YouTube eine JS-Runtime (deno); glibc vermeidet musl-Ärger |
| yt-dlp | nicht im Image, sondern zur Laufzeit nach `/app/bin` installiert und täglich aktualisiert | Updates ohne Image-Rebuild |
| Volumes | `/app` (DB, Cache, Temp, Logs, bin, Git-Arbeitskopie) rw; Bibliotheksordner ro unter `/data/…` | Vorgabe |

## 2. Domänenmodell

Zentrales Objekt ist die **Playlist** mit optionalen **Modulen**. Geteilte Dinge (Verbindungen, Presets,
Zugänge) werden einmal angelegt und referenziert.

```
Connection (WebDAV | SCN | Git | YouTube-API)          ← einmal konfiguriert, überall referenziert
YtdlpPreset (Argumente)                                  ← mkv-best, webm-best, mp3, …
Account (Passwort, Rolle, erlaubte Playlists)

Playlist (Name, Gruppe, Sortierindex, YouTube-Playlist-ID oder generische URL)
 ├─ Library-Modul    Ordner im Container, Default-Ansicht/-Sortierung/-Wiedergabe, erlaubte Modi,
 │                   Titel-aus-Dateiname, Preview/Thumbnail/Transcode-Vorgenerierung
 ├─ Download-Modul   1..n DownloadTasks (Preset, Output-Template, Ziel = lokal | WebDAV-Pfad, Archive-Pfad),
 │                   Zeitplan, SCN-Kanal
 ├─ API-Sync-Modul   Zeitplan, TVC-Export (WebDAV-Ordner), SCN bei Löschung
 └─ Order-Modul      Dateiname im zentralen Order-Git-Repo
```

Die Module sind unabhängig. Damit sind alle Fälle aus yt-backup abbildbar: Download ohne Bibliothek
(`Musik_Audio` → mp3 nach `Musik/`), Download in `Anime[Raw]` und Bibliothek auf dem kuratierten `Anime`,
mehrere Tasks pro Playlist.

### Tabellen (erste Fassung)

| Tabelle | Inhalt |
|---|---|
| `settings` | Key/Value (Seitentitel, Parallelität, Standardwerte, HMAC-Secret, …) |
| `accounts` | name, password (**Klartext**, gewollt), role (admin/viewer), all_playlists, created/last_login |
| `account_playlists` | Einschränkung pro Account |
| `sessions` | token, account, expires, user_agent |
| `connections` | type, name, config (JSON), last_test_result |
| `ytdlp_presets` | name, args (Text), description |
| `playlists` | name, group, sort, source_type (youtube/url), source, enabled |
| `playlist_library` / `playlist_download` / `playlist_apisync` / `playlist_order` | Modulkonfiguration 1:1 |
| `download_tasks` | playlist, preset, output_template, target_connection, target_path, archive_path, last_success |
| `videos` | lokal gefundene Datei: playlist, rel_path, size, mtime, youtube_id/extractor, title, upload_date, duration, uploader, width/height, views, likes, sidecar-Pfade, Untertitel (JSON), Kapitel (JSON), info_hash, first_seen, missing_since |
| `yt_items` | Playlist-Stand laut API: playlist, video_id, position, title, channel, published_at, first_seen, last_seen, removed_at, unavailable_since |
| `yt_item_titles` | Titelhistorie (video_id, title, seen_from, seen_to) |
| `order_entries` | playlist, position, key (`youtube <id>` / `filename <x>`), added_at, comment |
| `cache_entries` | video, kind (thumb/preview/transcode), variant, path, size, created, source_size/mtime, error |
| `jobs` | type, key (Dedupe), state, progress, title, playlist/video, created/started/finished, error, log_path, trigger (cron/manuell/request) |
| `schedules` | Modulbezogene Cron-Ausdrücke, last_run, last_success, next_run |
| `events` | Audit/Verlauf: Download, Löschung erkannt, SCN gesendet, Login, Fehler |

Video-Zuordnung zwischen Datei und API-Eintrag läuft über die YouTube-ID aus `info.json`. Dadurch kann die UI
**"auf YouTube gelöscht"** (Datei da, API sagt entfernt/"Deleted video") und **"ausstehend"** (API kennt es, Datei fehlt)
anzeigen.

## 3. Architektur

```
cmd/yotto/main.go            serve | migrate-cache | import-legacy | reset-password
config.go, configNamespaces.go, init.go, dgi.go, errorTypes.go
api/
  router.go                  Gruppen: / (HTML), /api (JSON), /media (Streams, Bilder), /static
  handler/                   *_view.go (templ), *_api.go (JSON), media_*.go
  middleware/                auth (Session-Cookie / signierte Media-Token), gzip, log, csrf
application/                 Lifecycle, Service-Verdrahtung, Start/Stop
db/                          sq-Setup, Migrationen, Repos je Aggregat
models/                      Structs, enums.go, ids.go (csid) → *_gen.go
services/
  library/                   Scanner (inkrementell über size/mtime), Sidecar-Parser (info.json, info.toml, vtt, description)
  media/                     ffprobe, Thumbnails, Preview-Sprites, Transcode (live + Cache)
  jobs/                      persistente Queue, Worker-Pools je Typ, Scheduler (Cron), Dedupe, Log-Dateien, Events (SSE)
  ytdlp/                     Installation/Update, Ausführung, Fortschritt parsen, Teil-Dateien aufräumen
  youtube/                   Data-API-Client (playlistItems), Diff, Lösch-Erkennung
  webdav/                    PROPFIND/GET/PUT/MKCOL
  notify/                    SCN-Wrapper mit Dedupe und Fehler/Recovery-Logik
  ordersync/                 Order-Datei schreiben/lesen, git commit/pull --rebase/push
  legacy/                    runconf-, Order-, TVC-Import, Cache-Migration
views/                       layout.templ, components/*.templ, pages/*.templ
web/
  ts/                        Quellcode (siehe 4.)
  css/                       base.css, components/*.css, pages/*.css → gebündelt
  static/                    logo.svg, favicon, manifest
webassets/                   go:embed der gebauten Assets (+ Hash im Dateinamen für Caching)
_gen/                        enum-/id-/asset-Generatoren
_data/                       dgi.sh, test-output.sh
```

### Hintergrundjobs

- Job-Typen: `library.scan`, `media.thumb`, `media.preview`, `media.transcode`, `ytdlp.update`, `download.task`,
  `apisync.playlist`, `order.push`, `maintenance.*` (Cache aufräumen, DB-Backup).
- Persistiert in `jobs`. Nach einem Neustart werden laufende Jobs als abgebrochen markiert, wartende neu eingereiht.
- Worker-Pool je Typ mit konfigurierbarer Parallelität; Dedupe über `key` (z. B. `preview:<videoID>`).
- Fortschritt + Logzeilen: Log als Datei `/app/logs/jobs/<id>.log`, Fortschritt in DB (gedrosselt).
  Live-Updates an die UI über **Server-Sent Events** (`/api/events`).
- Scheduler: Cron-Ausdrücke pro Modul. Download-Tasks werden wie bisher nach "ältester letzter Erfolg zuerst" sortiert.
- Jeder Fehlschlag landet in `events`. SCN geht nur beim **Wechsel** ok→fehler und fehler→ok raus,
  nicht bei jedem Lauf.
- "Überfällig"-Erkennung: kein Erfolg seit N × Intervall → roter Status in Rail/Dashboard.

### Medien

- **Thumbnails**: Quelle = yt-dlp-Thumbnail-Datei, sonst ffmpeg-Frame bei ~10 % der Laufzeit. Erzeugt per ffmpeg
  in zwei Größen (`s` ~320px, `m` ~640px) als WebP. Eigene Ausgabe-Dateien im Cache; Datendateien bleiben unangetastet.
- **Previews**: N Frames (gleiche Abstandsformel wie bisher, 8–32 Frames) als **ein Sprite-Bild** (JPEG, Frames im Raster)
  + Frame-Anzahl/Raster in `cache_entries`. Hover-Preview und Timeline brauchen damit **einen** Request statt N.
- **Transcode** (Browser-inkompatible Formate, iOS): ffmpeg → H.264/AAC als fragmentiertes MP4, direkt auf den
  HTTP-Response gestreamt. Seeking im Live-Modus: der Player kennt die Dauer (ffprobe/DB) und startet bei einem Sprung
  den Stream mit `?t=<sek>` neu (`-ss` vor `-i`). Mehrere Zuschauer eines Videos teilen sich keinen Prozess.
  Pro Playlist optional **Vorab-Transcode in den Cache** (wie `cron-convert`); gecachte Dateien werden seekable ausgeliefert.
  Limit für Cache-Größe, LRU-Aufräumen.
- **Raw-seekable**: `ginext.Seekable` (http.ServeContent) → korrekte Ranges, auch > 2 GB.
- **Untertitel**: `.vtt` als `<track>` ausliefern (bisher gescannt, aber nie genutzt).
- **Kapitel** aus info.json in Player-Timeline und Timeline-Tab.
- **Medien-URLs** sind signiert (HMAC, Ablaufzeit), damit VLC-Links und Downloads ohne Cookie funktionieren.

### Cache-Layout (neu)

`/app/cache/{thumb,preview,transcode}/<2 Zeichen>/<videoID>-<variant>.<ext>`. Die DB (`cache_entries`) ist der Index:
Die Cache-Seite liest nur die DB und lädt dadurch sofort. Ein Wartungsjob gleicht Index und Dateisystem ab
(verwaiste Dateien, fehlende Einträge). Invalidierung, wenn sich size/mtime der Quelle ändern.

### Legacy-Migration (`yotto migrate-cache`)

Der alte Cache-Name ist `prefix + UPPER(hex(sha256(container_pfad)))`. Das Tool:
1. nimmt die alte runconf (Pfad-Mapping alter Container-Pfad → yotto-Playlist) und das alte Cache-Verzeichnis,
2. berechnet für jedes in yotto bekannte Video den alten Pfad und dessen Hash,
3. konvertiert `prev_*.dat` → Sprite (JPEG-Frames dekodieren und zusammensetzen),
   `thumb_*.dat` → s/m-WebP (Blobs per Magic-Bytes erkennen; die Größen passen nicht exakt → `m`-Blob nehmen, Rest neu
   skalieren), `stream_*.webm` → Transcode-Cache-Eintrag (VP9/WebM, auf Desktop direkt nutzbar),
4. schreibt `cache_entries`, `--dry-run` zeigt nur die Statistik.

Damit muss der Cache nicht neu aufgebaut werden.

### Auth

- Beim ersten Start: Admin-Account mit generiertem Passwort (`cryptext.PronouncablePassword`), **im Klartext in der DB**,
  einmal ins Log geschrieben. `yotto reset-password` als Notausgang.
- Login nur mit Passwort, ohne Benutzernamen. Passwörter müssen eindeutig sein, das Passwort bestimmt den Account.
- Rollen: `admin` (alles), `viewer` (nur Bibliothek, optional auf Playlists beschränkt).
  Optional "Bibliothek ohne Login" (anonymer Viewer mit konfigurierbaren Playlists).
- Session-Cookie (HttpOnly, SameSite=Lax), CSRF-Token für mutierende Requests, Login-Rate-Limit.

## 4. Frontend-Architektur

Ziel: Server rendert die komplette Seite. JS ergänzt Interaktion, ohne selbst Seiten aufzubauen.

- **Controller-Pattern** (Stimulus-artig, ~150 Zeilen eigener Code): `data-ctrl="video-grid"` an einem Element →
  Registry instanziiert die passende TS-Klasse (`connect()`/`disconnect()`), ein MutationObserver bindet nachgeladene
  Fragmente automatisch.
- **Daten an Elementen**: kleine Objekte als `data-props='{…}'` (templ `templ.JSONString`), größere als
  `<script type="application/json" id="…">` (templ `templ.JSONScript`). Für Sortieren/Filtern trägt jede Karte ihre
  Sortierschlüssel als `data-*` → Sortierung, Filter und Suche laufen clientseitig ohne Request.
- **Fragmente**: Wo sich Teile live ändern (Job-Tabelle, Cache-Statistik), rendert der Server templ-Fragmente
  (`?fragment=<name>`), der Client tauscht sie aus (`swap(el, url)`). SSE-Events lösen das aus.
- **Module**: `core/` (registry, dom-Helfer, fetch-Client mit CSRF, prefs in localStorage, SSE-Client, Toasts),
  `controllers/` (grid, hover-preview, player, timeline, filters, job-table, forms, …), `pages/` nur als Einstieg.
- Benutzer-Präferenzen (Ansicht, Breite, Sortierung pro Playlist) in localStorage, Defaults vom Server;
  URL-Query für teilbare Zustände (`?sort=`, `?q=`, `/watch/<id>?t=`).
- Lange Listen (Favorites ~945): alles server-gerendert (gzip ~100 KB), Thumbnails mit `loading="lazy"` und
  `content-visibility: auto` auf Karten. Kein virtuelles Scrolling nötig.

## 5. Seiten

| Bereich | Seiten |
|---|---|
| Bibliothek | Playlist-Ansicht (Grid, Grid klein, Detailliert, Kompakt/Tabelle, Timeline), Filter (Alle/Neu/Auf YT gelöscht/Ausstehend), Suche über alle Playlists, Sammelansichten "Gelöscht" und "Neu" |
| Wiedergabe | Watch-Seite: Player, Moduswahl, Metadaten, Tabs Beschreibung / Timeline / Datei & Metadaten / Verlauf (Titelhistorie, Lösch-Ereignisse), "Weiter in …" |
| Verwaltung | Playlists (Liste + Module), Jobs (Tabelle + Log-Viewer live), Cache (Kennzahlen aus DB, pro Playlist), yt-dlp-Presets & globale Argumente (Proxy, Rate-Limit, Cookies), Verbindungen (WebDAV/SCN/Git/YouTube-API mit Test), Zugang (Accounts), System (Version, ffmpeg/yt-dlp/deno-Versionen, DB, Speicher, Ereignisprotokoll) |
| Sonstiges | Login, Fehlerseiten, `/api/health` |

Die Verwaltung muss mobil nur benutzbar sein. Die Bibliothek wird mobil voll gestaltet: Drawer für Playlists,
2-spaltiges Grid, Touch-Scrubbing statt Hover, Transcode-Default für Formate, die iOS nicht abspielt.

## 6. Was in den Bestandssystemen steckt und leicht vergessen wird

1. **`.info.toml`-Sidecars** (Anime, Kids): überschreiben Metadaten, teils ohne info.json → muss der Scanner können.
2. **`[Raw]`-Ordner**: Download-Ziel ≠ Bibliotheksordner. Wird durch die getrennten Module abgedeckt.
3. **Mehrere Download-Tasks pro Playlist** (Video + mp3) und Download-only-Playlists ohne Bibliothek.
4. **Eventual-Consistency-Reihenfolge** der Download-Tasks (ältester Erfolg zuerst).
5. **Cookies-Datei** (läuft ab → Warnung im UI), **SOCKS5-Proxy**, Rate-Limit, Sleep-Intervalle.
6. yt-dlp braucht inzwischen eine **JS-Runtime (deno)** für YouTube → im Image.
7. **Teil-Downloads** (`*.fNNN.mp4`, `*.part`, `*.temp`) nie hochladen und vom Scanner ignorieren (aktuell sichtbar in Favorites).
8. **TVC-JSON byte-identisch** weiterschreiben, damit die bestehende Historie konsistent bleibt. Außerdem die
   ~800 historischen JSONs je Playlist **importieren** → Titelhistorie ab 2015 in der DB.
9. Lösch-Erkennung genau wie bisher: ID weg **oder** Titelwechsel zu "Deleted video"/"Private video"; keine Doppel-SCN.
10. **Order-Dateien**: der alte Viewer hängt neue Videos automatisch an und schreibt die Datei mit Padding neu.
    yotto muss das Format lesen (inkl. `filename`/`filepath`-Zeilen, Kommentare) und kompatibel schreiben.
11. Untertitel (~1500 `.vtt` allein in Favorites) und Kapitel wurden nie genutzt → jetzt mitnehmen.
12. Alter Viewer schreibt `.png` in Datenordner ("Persist Thumbnails") → yotto schreibt **nie** in Bibliotheksordner.
13. Fehlerhafte info.json darf nur das eine Video betreffen, nicht den ganzen Ordner.
14. **Parallelbetrieb**: Solange die alten Cronjobs laufen, dürfen yotto-Downloads/TVC-Exporte nicht doppelt schreiben →
    globaler **Dry-Run**-Schalter je Modul (ausführen, protokollieren, nichts hochladen/committen/senden).
15. Speicherbedarf Temp: Downloads landen erst in `/app/tmp` → Plattenplatz prüfen, Temp nach jedem Task leeren.
16. Secrets aus den Skripten (WebDAV-Passwort, API-Key, Proxy) wandern in die DB. Der Deploy-Key gehört nicht ins
    Git (anders als in ebook-db-webview).

## 7. Meilensteine

| # | Meilenstein | Ergebnis |
|---|---|---|
| M0 | [Fundament](milestones/M0-foundation/MILESTONE.md) | Leeres, deploybares Gerüst: Build, CI/CD, DB, Auth, Layout, Asset-Pipeline, Logo |
| M1 | [Bibliothek & Wiedergabe](milestones/M1-library/MILESTONE.md) | Playlists mit Library-Modul, Scanner, Hauptansichten, Watch-Seite, direkte Wiedergabe, runconf-Import |
| M2 | [Jobs & Medien](milestones/M2-jobs-media/MILESTONE.md) | Job-System + UI, Thumbnails, Previews, Transcode, Cache-Seite, Cache-Migration |
| M3 | [Reihenfolge](milestones/M3-order/MILESTONE.md) | Order-Import, Sortierung, Git-Export |
| M4 | [Verbindungen & Benachrichtigungen](milestones/M4-connections/MILESTONE.md) | WebDAV/SCN/Git/YouTube-API zentral, Status-/Fehler-Benachrichtigungen |
| M5 | [Playlist-API-Sync](milestones/M5-apisync/MILESTONE.md) | tvc-youtube-playlists ersetzt, gelöscht/ausstehend in der UI |
| M6 | [Downloads](milestones/M6-download/MILESTONE.md) | yt-backup ersetzt |
| M7 | [Zugänge, Mobil & Betrieb](milestones/M7-polish/MILESTONE.md) | Mehrere Accounts, Mobile-Feinschliff, PWA, Backups, System-Seite |
| M8 | [Umstieg](milestones/M8-cutover/MILESTONE.md) | Parallelbetrieb, Migration, alte Cronjobs abschalten |

Nach M2 ersetzt yotto den youtube-dl-viewer, nach M6 alle Skripte.

## 8. Offene Fragen

1. `docs/` steht in `.gitignore`. Sollen Plan und Meilensteine versioniert werden?
2. **Playlist-Reihenfolge**: Bisher wächst die Order-Datei durch Anhängen beim Scan. Sobald der API-Sync läuft, kennt
   yotto die echte YouTube-Position. Soll "Playlist-Reihenfolge" dann der YouTube-Position folgen und die Order-Datei
   nur noch Export sein? Vorschlag: ja, mit Fallback "zuerst gesehen" für Videos ohne API-Daten.
3. **`[Raw]` → kuratiert** (Anime/Kids): bleibt das manuell, oder soll yotto dabei helfen (z. B. `.info.toml` im UI
   anlegen)? Bisher nicht eingeplant.
4. **Generische Quellen** (`dl_gen`, z. B. Odysee): eingeplant als Download-Quelle "URL" ohne API-Sync. Noch gebraucht?
5. **Transcode-Ziel**: H.264/AAC fMP4 (schnell, überall abspielbar) statt VP9 wie bisher. Hardware-Encoding (VAAPI)
   auf dem Server verfügbar?
6. Wo soll der Cache liegen? Bisher `/media/youtube-dl-viewer-cache` (eigene Platte). Vorschlag: eigenes Volume
   `/app/cache` oder per Env umbiegbar.
7. Hinweis zu **goext**: `cmdext` hat keinen `context.Context`, kein Working-Dir, und `.Env()` ersetzt das komplette
   Environment. Für yt-dlp/ffmpeg wäre eine Erweiterung in goext sauberer als ein lokaler Wrapper.
   Soll ich das in goext ergänzen? Du müsstest dann taggen.
