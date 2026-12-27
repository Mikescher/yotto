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
| Prozesse | `goext/cmdext`, erweitert um Context, Working-Dir, geerbtes Env, Prozessgruppen-Kill, ungepufferte Ausgabe | ffmpeg/yt-dlp/git sauber abbrechbar, Streams ohne Speicherverbrauch |
| Notifications | **`goext/scn`** (nicht go-scn) | go-scn hat falschen Modulpfad und Bugs |
| Frontend-JS | TypeScript, gebündelt mit **esbuild über die Go-API** (`_gen/assets`) → kein Node im Build; `tsc --noEmit` optional als Lint | ein Build-Werkzeug, typsicher |
| CSS | handgeschrieben, Custom Properties, Light/Dark, keine Frameworks | Vorgabe |
| Konfiguration | Infrastruktur per Env (`CONF_NS`, Port, Pfade); **alles Fachliche in der DB, editierbar im UI** | Vorgabe |
| Container | Multi-Stage; Runtime **debian:trixie-slim** + ffmpeg + python3 + deno + git + openssh-client | yt-dlp braucht Python und für YouTube eine JS-Runtime (deno); glibc vermeidet musl-Ärger |
| yt-dlp | nicht im Image, sondern zur Laufzeit nach `/app/bin` installiert und täglich aktualisiert (Python-zipapp aus den GitHub-Releases, Prüfsumme aus `SHA2-256SUMS`, versionierte Datei + Symlink) | Updates ohne Image-Rebuild; ein Update stört laufende Downloads nicht |
| Volumes | `/app` (DB, Temp, Logs, bin, Git-Arbeitskopie) → `/var/docker/yotto`; **`/cache`** eigenes Volume → `/media/youtube-dl-viewer-cache`; Bibliotheken ro unter `/data/…` | Cache auf eigener Platte |
| Einmal-Werkzeuge | eigene Binaries unter `cmd/scripts/<name>` (Cache-Migration, Importe), nicht Teil der Server-Binary | Server bleibt schlank |

## 2. Domänenmodell

Zentrales Objekt ist die **Playlist** mit optionalen **Modulen**. Geteilte Dinge (Verbindungen, Presets,
Zugänge) werden einmal angelegt und referenziert.

```
Connection (WebDAV | SCN | Git | YouTube-API | LLM/OpenAI)   ← einmal konfiguriert, überall referenziert
YtdlpPreset (Argumente)                                       ← mkv-best, webm-best, mp3, …
Account (Passwort, Rolle, erlaubte Playlists)

Playlist (Name, Gruppe, Sortierindex, YouTube-Playlist-ID)
 ├─ Library-Modul          Ordner im Container, Default-Ansicht/-Sortierung/-Wiedergabe,
 │                         Titel-aus-Dateiname, Vorab-Erzeugung (Thumbs/Previews/Transcodes)
 ├─ Download-Modul         1..n DownloadTasks (Preset, Output-Template, Ziel lokal|WebDAV, Archive-Pfad),
 │                         Zeitplan, SCN, Auto-Dedup (optional, LLM)
 ├─ API-Sync-Modul         Zeitplan, TVC-Export (WebDAV-Ordner), SCN bei Löschung
 ├─ Order-Modul            Dateiname im zentralen Order-Git-Repo
 └─ Thumbnail-Export-Modul Ziel (lokal|WebDAV), Modus manuell|automatisch
```

Die Module sind unabhängig. Damit sind alle Fälle aus yt-backup abbildbar: Download ohne Bibliothek
(`Musik_Audio` → mp3 nach `Musik/`), Download in `Anime[Raw]` und Bibliothek auf dem kuratierten `Anime`,
mehrere Tasks pro Playlist. Quelle ist immer eine YouTube-Playlist (generische URLs entfallen).

### Tabellen (erste Fassung)

| Tabelle | Inhalt |
|---|---|
| `settings` | Key/Value (Seitentitel, Parallelität je Worker-Pool `job_parallelism.<pool>`, Job-Aufbewahrung, Transcode-Profil, Dry-Run, HMAC-Secret, …) |
| `accounts` | name, password (**Klartext**, gewollt), role (admin/viewer), all_playlists, created/last_login |
| `account_playlists` | Einschränkung pro Viewer ohne `all_playlists` (account, playlist; beide kaskadieren). Die Playlists von "Bibliothek ohne Login" stehen in `settings` (`access.anonymous`, `access.anonymous_playlists` = `*` oder IDs) |
| `sessions` | token_hash (SHA-256 des Cookies), account, expires, last_seen, user_agent, ip |
| `connections` | type (webdav/scn/git/youtube/youtube_account/llm), name, config (JSON, inkl. Secrets), last_test_ok/result/at |
| `status_states` | letzter Zustand je überwachtem Subjekt (Job-Key, überfälliger Zeitplan, Modul-Aufgabe): failing, Fehler, seit → SCN nur beim Wechsel |
| `ytdlp_presets` | name, args (Text in yt-dlp-Konfig-Syntax), description; Standard-Presets einmalig beim Start angelegt. Globale Optionen (Argumente, Rate-Limit, Sleep, Proxy als Secret) als `settings` `ytdlp.*`, Cookie-Datei unter `<data>/ytdlp/cookies.txt` |
| `playlists` | name, group, sort, youtube_playlist_id, enabled, unlisted (nicht in Auswahl/Suche, per URL erreichbar) |
| `playlist_library` / `playlist_download` / `playlist_apisync` / `playlist_order` / `playlist_thumbexport` | Modulkonfiguration 1:1 (`playlist_order`: enabled, filename + Sync-Stand changed_at/synced_at/last_commit/last_error + Dateiform src_bom/src_eol/src_final_eol; `playlist_apisync`: enabled, YouTube-Verbindung, YouTube-Konto (nur Watch Later/private Playlists), reverse_order, notify, notify_verified, dry_run, TVC an/Verbindung/Ordner + Sync-Stand; Zeitplan als `schedules`-Zeile `apisync:<playlist>`; `playlist_download`: enabled, notify, dry_run, dedup_enabled/scope/threshold/connection/dry_run; Zeitplan `download:<playlist>`; `playlist_thumbexport`: enabled, Verbindung (NULL = lokal), Zielpfad, Format png/jpg, Modus manual/auto + last_run/last_success/last_error) |
| `thumbexport_items` | je Video das zuletzt exportierte (oder schon vorhandene) Thumbnail: Ziel (`<Verbindung>\|<Pfad>`), Pfad, Ergebnis exported/exists, Quelle size/mtime |
| `download_tasks` | playlist, name (eindeutig je Playlist), enabled, sort, preset, output_template (nur Dateiname mit `%(ext)s`), target_connection + target_path, archive_connection + archive_path (Verbindung NULL = lokaler Pfad im Container, nie in einem Bibliotheksordner oder in yottos Daten-/Cache-Ordner, auch nicht über Symlinks; kein Archive wird von zwei Tasks geteilt), last_run/last_success/last_error |
| `videos` | lokal gefundene Datei: playlist, rel_path, size, mtime, youtube_id/extractor, title, upload_date, duration, uploader, width/height, views, likes, codecs, sidecar-Pfade, thumb_sig (Quelle des Thumbnails), info_hash, first_seen, missing_since, file_hash (SHA-256 der Datei) + Größe/mtime, zu denen sie berechnet wurde |
| `yt_items` | Playlist-Stand laut API: playlist, video_id, position (+ position_rev, extra_positions bei doppelt gelisteten Videos), title (API-Titel inkl. "Deleted video"), channel, privacy, duration, published_at, added_at, details_at, source (api/import), first_seen, last_seen, removed_at, removed_available (beim Verschwinden auf YouTube noch da, also nicht gelöscht), unavailable_since |
| `yt_item_titles` | Titelhistorie je Playlist (playlist, video_id, title, seen_from, seen_to = letzte Sichtung, source) |
| `api_quota` | YouTube-API-Einheiten je Verbindung und Tag (pazifische Zeit) |
| `order_entries` | jede Zeile der Order-Datei: playlist, line, kind (entry/comment/error), extractor, entry_id, date, comment, raw (importierter Text; NULL = von yotto angehängt), added_at |
| `cache_entries` | hash (= `videos.file_hash`), kind (thumb/preview/transcode), variant (PK zu dritt), path (relativ zu `/cache`), size, meta (JSON: Frames/Raster, Codecs), error, created, last_access (LRU) |
| `video_probes` | ffprobe je Video: source_size/mtime, Dauer, Container, Video-/Audio-Codec, Auflösung, fps, Bitrate, Fehler |
| `dedup_decisions` | je Task und neuer YouTube-ID: Kandidat (Titel, Uploader, Dauer, Datum, Quelle api/ytdlp), Match (Bibliotheks-Video bzw. Archive-Eintrag, Momentaufnahme), Vorfilter-Score + alle Kandidaten, LLM-Antwort (duplicate, confidence, reason, Modell, Fehler), Entscheidung duplicate/keep/error, Schwelle, Dry-Run, archived_at, overridden(+_at/_by), restored_at |
| `jobs` | num (laufende Nummer), type, key (Dedupe), state, priority, trigger, title, params (JSON), playlist/video/account, parent/retry_of/schedule_key, progress + progress_text, result, error, created/started/finished; Log-Pfad = `/app/logs/jobs/<id>.log` (aus der ID) |
| `schedules` | key (PK, z. B. `library.scan_all`, `download:<playlist>`), job_type + params, playlist (FK, kaskadiert), cron, enabled, next_run, last_run, last_success, last_job |
| `events` | **Änderungslog**: Typ, Playlist, Video, Job, Account, Text, Details (JSON), Zeitpunkt |
| `event_videos` | alle Videos eines Sammel-Events (für den Verlauf eines Videos) |

Video-Zuordnung zwischen Datei und API-Eintrag läuft über die YouTube-ID aus `info.json`. Dadurch zeigt die UI
**"auf YT gelöscht"** (Datei da, API sagt entfernt/"Deleted video") und **"ausstehend"** (API kennt es, Datei fehlt;
Platzhalter-Karte mit YouTube-Link, nur bei aktivem API-Sync nach einem erfolgreichen Lauf). Steht die ID im
yt-dlp-Archive eines Download-Tasks der Playlist (Stand des letzten Laufs, Tabelle `download_archive_ids`), fehlt die
Datei absichtlich (gelöscht, verschoben) und es gibt keine Platzhalter-Karte. Eine Playlist mit API-Sync, aber ohne Bibliothek ist trotzdem
ansehbar: alle Einträge, die die YouTube-Playlist je hatte, als Platzhalter (gelöschte mit ihrem letzten echten Titel).

### Änderungslog

Jede fachliche Änderung schreibt ein Event: neues Video in Playlist gefunden, Video heruntergeladen, Duplikat übersprungen,
Preview/Thumbnail erzeugt, Thumbnail exportiert, TVC-Datei geschrieben, Video als gelöscht markiert, Titel geändert,
Order committed, Einstellung geändert, Job fehlgeschlagen/wiederhergestellt. Verwaltung → Änderungslog filtert nach Art,
Playlist und Zeitraum; die Watch-Seite zeigt im Tab "Verlauf" den YouTube-Stand (zuerst/zuletzt gesehen, entfernt/nicht verfügbar),
die Titelhistorie aus `yt_item_titles` und die Events des Videos (gelöscht mit Hinweis "SCN gesendet", Scan, Medien).
Massen-Events (z. B. 900 Previews nach einer Migration) werden pro Job zusammengefasst. Events werden nie gelöscht.
API (`services/events`): `Write(ctx, Entry)` schreibt sofort; `NewBatch()` bzw. in Jobs `r.Events()` sammelt und schreibt
am Ende je Typ + Playlist bis 10 Einzel-Events, darüber ein Sammel-Event (`{count, items}`, alle Videos in `event_videos`).
Im Job-Kontext tragen Events automatisch Job und Account. `VideoEvents(ctx, videoID, limit)` liefert den Verlauf eines Videos.

## 3. Architektur

```
cmd/yotto/main.go            Server (+ reset-password)
cmd/scripts/                 Einmal-Werkzeuge, eigene Binaries:
  migrate-cache/               alter youtube-dl-viewer-Cache → /cache + cache_entries
  import-runconf/              runconf → Playlists + Library-Modul
  import-order/                Order-Dateien → order_entries
  import-tvc/                  historische TVC-JSONs → yt_items / yt_item_titles
  import-ytbackup/             yt-backup-Skript → Download-Tasks
  fake-ytdlp/                  Dev-Werkzeug: yt-dlp-Attrappe mit Szenario-Datei (nie gegen YouTube)
config.go, configNamespaces.go, init.go, dgi.go, errorTypes.go
api/
  router.go                  Gruppen: / (HTML), /api (JSON), /media (Streams, Bilder), /static
  handler/                   *_view.go (templ), *_api.go (JSON), media_*.go
  middleware/                auth (Session-Cookie / signierte Media-Token), gzip, log, csrf, timing
application/                 Lifecycle, Service-Verdrahtung, Start/Stop
db/                          sq-Setup, Migrationen, Repos je Aggregat
models/                      Structs, enums.go, ids.go (csid) → *_gen.go
services/
  library/                   Scanner (inkrementell über size/mtime), Sidecar-Parser (info.json, info.toml, description)
  media/                     ffprobe, Thumbnails, Preview-Sprites, Transcode (Profile, live + Cache)
  jobs/                      persistente Queue, Worker-Pools je Typ, Scheduler (Cron), Dedupe, Log-Dateien, SSE
  events/                    Änderungslog schreiben/lesen, Sammel-Events (Batch)
  overview/                  Verwaltung → Übersicht: Kennzahlen, Systeminfos, Probleme, Gesundheitsmatrix
                             (jedes Playlist-Modul registriert eine Spalte per `RegisterModule`)
  ytdlp/                     Installation/Update, Presets, globale Optionen, Cookies, Argument-Bau (`BuildArgs`, `Redact`)
  download/                  Download-Modul: Tasks, Validierung, Gesundheitsspalte, Kommandozeile je Task; Lauf (Ausführung,
                             Fortschritt, Teil-Dateien aufräumen, Ablage)
  dedup/                     Kandidaten-Vorfilter + LLM-Bewertung
  youtube/                   Data-API-Client (playlistItems, videos)
  yttv/                      InnerTube-Client der TV-App: Code-Login und Playlists eines Kontos inkl. Watch Later (inoffiziell)
  apisync/                   Job `apisync.playlist`: Diff gegen yt_items, Lösch-SCN, Events, Quota, TVC-Export, Order-Abgleich;
                             eine fehlerfreie API-Antwort gilt, Fehler übernehmen nichts
  tvc/                       TVC-Snapshot lesen/schreiben (Format von yt-playlist-dl)
  connections/               Verbindungen: Typen + Formularfelder, CRUD (Secrets nie zurück), "verwendet von" (RegisterUsage),
                             Test je Typ, typisierter Zugriff (WebDAV(), SendSCN() über goext/scn, Git(), YouTube(), YouTubeAccount(), LLM()), Explain() für Fehlertexte;
                             Code-Login des YouTube-Kontos im Hintergrund (`ytlogin.go`)
  httpx/                     gemeinsame HTTP-Bausteine: StatusError, Redaction, Backoff
  webdav/                    PROPFIND/GET/PUT/MKCOL/DELETE/MOVE, Retry, Dry-Run
  llm/                       OpenAI-kompatible Chat Completions mit JSON-Schema-Antwort
  notify/                    Job `notify.send` (Dedupe per MessageID, Retry, Dry-Run), Status-Logik (Fehler/Recovery,
                             Überfällig) über `status_states`
  ordersync/                 Order-Datei lesen/schreiben (Format + Padding des alten Viewers), Rang für die Sortierung,
                             Anhängen nach Scans, Job `order.push` (git commit/pull --rebase/push in das Repo der Git-Verbindung
                             aus Einstellungen → Order-Repository)
  thumbexport/               Thumbnails als Datei neben die Videos schreiben (lokal/WebDAV)
  legacy/                    Parser + Logik, die die cmd/scripts-Werkzeuge nutzen
views/                       layout.templ, components/*.templ, pages/*.templ
web/ts, web/css, web/static  Frontend-Quellen
webassets/                   go:embed der gebauten Assets (+ Hash im Dateinamen für Caching)
_gen/                        enum-/id-/asset-Generatoren
_data/                       dgi.sh, test-output.sh, yotto.sh
```

### Hintergrundjobs

- Job-Typen: `library.scan`, `media.thumb`, `media.preview`, `media.transcode`, `ytdlp.update`, `download.playlist` (Zeitplan `download:<playlist>`),
  `apisync.playlist`, `order.push`, `thumbexport.playlist`, `notify.send`, `maintenance.*` (Cache aufräumen, Job-Logs rotieren). DB-Backups laufen extern.
- Job-Logs: ein Log endet bei 20 MB; `maintenance.jobs_cleanup` (täglich) löscht beendete Jobs samt Log nach N Tagen, Logs ohne Job
  und, solange der Log-Ordner über der Grenze `job_log_limit_mb` (Standard 1 GB) liegt, die ältesten Logs beendeter Jobs (die Jobs bleiben).
  Das Änderungslog wird nie gelöscht.
- Persistiert in `jobs`. Nach einem Neustart werden laufende Jobs als abgebrochen markiert, wartende neu eingereiht.
- Worker-Pool je Typ mit konfigurierbarer Parallelität; Dedupe über `key` (z. B. `preview:<videoID>`).
- Fortschritt + Logzeilen: Log als Datei `/app/logs/jobs/<id>.log`, Fortschritt gedrosselt in der DB.
  Live-Updates an die UI über **Server-Sent Events** (`/api/events`).
- Scheduler: Cron-Ausdrücke pro Modul (robfig/cron, 5 Felder oder `@daily`/`@every 6h`); ein verpasster Lauf wird nach dem
  Start einmal nachgeholt. Ein Zeitplan reiht genau einen Job ein; Fan-out-Jobs (z. B. `library.scan_all`) reihen ihre
  Einzeljobs selbst ein. Die Download-Tasks einer Playlist laufen in ihrem Job wie bisher nach "ältester letzter Erfolg zuerst".
- Job-API (`services/jobs`): `RegisterPool` + `jobs.Register(svc, Definition[P]{Type, Label, Pool, Describe, Run})` liefert
  ein typisiertes `*Type[P]` mit `Enqueue(ctx, params, Options)`; `Describe` leitet Key/Titel/Playlist ab, `Run` bekommt
  `*jobs.Run` (Logf/Warnf/Errorf, Progress, SetResult, DryRun, `Command`/`Exec` für Prozesse über cmdext).
  Zeitpläne deklariert `DeclareSchedule`. Prioritäten: manuell 20 > automatisch 10 > Start/Zeitplan 0.
- Fehlgeschlagene Jobs schreiben "Job fehlgeschlagen" ins Änderungslog, je Key nur bei geändertem Fehlertext.
- SCN nur beim **Wechsel** ok→fehler und fehler→ok, nicht bei jedem Lauf (`status_states`, überlebt Neustarts). Job-Typen mit
  `ReportStatus` melden automatisch je Job-Key, Module sonst per `notify.Report(ctx, Subject, err)`. "Überfällig" (kein Erfolg
  seit N Intervallen, N einstellbar; übersprungene Läufe zählen als Erfolg) wird wie ein Fehler behandelt. Nachrichten laufen
  als Job `notify.send` an die SCN-Verbindung aus den Einstellungen.
- **Dry-Run** (global und je Modul): Jobs laufen und protokollieren, laden aber nichts hoch, committen nicht und senden nichts.
  Gedacht für Testläufe vor dem Umstieg und nach Konfigurationsänderungen.

### Medien

- **ffprobe** (Job, vor Thumbnails): Dauer, Container, Codecs, Auflösung → `video_probes`; füllt Lücken von info.json (Bibliothek,
  Watch-Seite, `canPlayType`) und liefert die echte Dauer für Previews und Seeking.
- **Thumbnails**: Quelle = yt-dlp-Thumbnail-Datei, sonst ffmpeg-Frame bei ~10 % der Laufzeit. Ein ffmpeg-Aufruf erzeugt zwei Größen
  (`s` ≤ 320px, `m` ≤ 640px) als WebP im Cache; die Karten nutzen `srcset`. Die Quelle steckt in der Cache-Variante, ein neues,
  ersetztes oder entferntes Sidecar führt beim nächsten Medien-Lauf zu einem neuen Thumbnail. Bibliotheksordner bleiben unangetastet (Export nur über das Thumbnail-Export-Modul).
- **Previews**: 8–32 Frames (alte Abstandsformel, je Keyframe an/vor der Zeit) als **ein Sprite-Bild** (JPEG, Zellen 320 × 180, max. 8 Spalten)
  + Frames/Raster/Zeiten in `cache_entries.meta`. Hover spielt die Frames per Timer ab (~400 ms je Frame, wie bisher), Timeline zeigt sie als Streifen.
  Ein Request pro Video statt N.
- **Prüfsumme**: SHA-256 der Videodatei, gestreamt und abbrechbar, als erste Phase der Medien-Jobs; neu nur, wenn sich Größe oder mtime ändern.
  Cache-Dateien hängen an ihr (siehe Cache-Layout), ohne Prüfsumme gibt es keine.
- **Jobs**: `media.playlist` je Playlist (Prüfsummen → Probe → Thumbnails → Previews, dann `media.transcode` einreihen; Events gesammelt), Zeitplan `media.generate_all`, nach Scans mit
  Änderungen und manuell; `media.video` für ein einzelnes Video auf Anfrage. Fehlversuche werden gespeichert und erst nach einer Inhaltsänderung wiederholt.
- **Transcode**: Profile konfigurierbar (Einstellungen). Standard **H.264/AAC als fragmentiertes MP4** (`libx264 -preset veryfast`,
  max. 720p), Alternativen VP9/Opus WebM und eigene ffmpeg-Argumente. Kein Hardware-Encoding (Server hat keins).
  Live (`/media/live/<id>?t=<sek>`): ffmpeg schreibt nach stdout, direkt in den HTTP-Response. Seeking: der Player kennt die Dauer
  (ffprobe), zeigt eine eigene Leiste und startet den Stream bei einem Sprung mit `?t=<sek>` neu (`-ss` vor `-i`). Client-Abbruch
  beendet ffmpeg; gleichzeitige Live-Transcodes sind begrenzt (Einstellung). Dieser Weg bleibt für Browser ohne natives HLS (Firefox).
  **HLS** (`/media/hls/<id>/index.m3u8`, für iOS und alle Browser mit nativem HLS): VOD-Playlist mit 6-s-Segmenten aus der
  ffprobe-Dauer, Segmente `<session>-<n>.ts` (MPEG-TS, immer H.264/AAC mit Auflösung/Preset/CRF der Einstellungen). Je Session ein
  ffmpeg mit dem hls-Muxer, der fortlaufende Segmente ab dem angefragten erzeugt (Keyframes alle 2 s, `-ss` + `-output_ts_offset`, damit
  Segment n immer bei n·6 s liegt); ein Sprung außerhalb seines Fensters startet ihn dort neu. Gedrosselt mit `-readrate`, angehalten (SIGSTOP)
  bei mehr als 2 min Vorsprung vor der letzten Anfrage, gestoppt nach 60 s ohne Anfrage (eine Segment-Anfrage wartet höchstens 30 s, sonst 504); teilt sich das Live-Limit mit `/media/live` (eine seit 15 s untätige Session gibt ihren Platz ab). Native Seeking
  und echte Dauer im Player.
  Pro Playlist optional **Vorab-Transcode in den Cache** (wie `cron-convert`) als Job `media.transcode` im eigenen Pool, nur für
  Dateien, die Browser nicht direkt abspielen; gecachte Dateien werden seekable ausgeliefert (`/media/transcode/<id>`).
  Gültig nur bei gleichen Encode-Argumenten (Signatur in `meta`). Größenlimit + LRU (letzte Wiedergabe bzw. Download).
- **Wiedergabemodi**: Automatisch (Datei, wenn der Browser den Codec kann – auf iPhone/iPad nur MP4/M4V/MOV –, sonst gecachter MP4-Transcode,
  sonst HLS, wo der Browser es nativ spielt, sonst Live-Transcode), Transcode, Datei, Download,
  VLC-Stream, YouTube. Default je Playlist, umschaltbar über einen Icon-Button in der Bibliothek. Bei externen Modi
  (Download, VLC, YouTube) öffnet ein Klick auf das Video direkt das Ziel; ein ⓘ-Button an der Karte führt zur Detailseite.
- **Raw-seekable**: `ginext.Seekable` (http.ServeContent) → korrekte Ranges, auch > 2 GB.
- **Medien-URLs** sind signiert (HMAC über Pfad, Account, Ablauf und das aktuelle Passwort des Accounts, Ablaufzeit 24 h), damit VLC-Links
  und Downloads ohne Cookie funktionieren. Ein neues Passwort oder ein gelöschter Account macht sie ungültig, entzogene Playlists wirken
  sofort (Prüfung bei jedem Request). Sie entstehen erst
  beim Klick über `/go/<videoID>/<modus>` (302 auf signierte URL, `vlc://…` oder die Originalseite); der Player nutzt das Session-Cookie. Ausnahme: Die Watch-Seite
  enthält die signierte HLS-Playlist-URL; eine Signatur gilt für `/media/hls/<id>/` insgesamt, die Playlist gibt sie an die Segmente weiter
  (iOS lädt Medien nicht zuverlässig mit Cookie).

### Cache-Layout (neu)

`/cache/{thumb,preview,transcode}/<erste 2 hex>/<sha256>[-<variant>].<ext>` mit der SHA-256 der Videodatei (Thumbnails
`-<s|m>-<quelle>`, Transcodes `-<profil>`, Preview ohne Variante), ausgeliefert über `/media/thumb/<videoID>/<s|m>` und `/media/preview/<videoID>` mit
`?v=<Version>` (immutable, ETag = Prüfsumme + Version). Die Thumbnail-Quelle ist `videos.thumb_sig`, vom Scanner gesetzt: `f` ohne
Sidecar-Bild (Frame), sonst `<endung>-<größe>-<mtime ms>` (Zahlen base 36) des Sidecars, z. B. `s-jpg-2ix1-mfz5k3q8`; die Route
ergänzt sie aus der Videozeile. Videos mit derselben Datei (Kopien, umbenannte Dateien, mehrere Playlists) teilen
sich die Einträge (Thumbnails nur bei gleicher Quelle); eine geänderte Datei bekommt eine neue Prüfsumme, ein geändertes Sidecar eine neue
Thumbnail-Variante und damit neue Einträge, die alten sind verwaist. Die DB (`cache_entries`) ist der Index:
Die Cache-Seite liest nur die DB (Aggregat über `videos` × `cache_entries`, als Snapshot im Medien-Service gehalten und im
Hintergrund neu berechnet; Live-Nachricht `cache` bei Änderungen) und lädt dadurch sofort. Wartungsjobs: `maintenance.cache_reconcile`
gleicht Index und Dateisystem ab (nur unter `thumb/`, `preview/`, `transcode/`: Einträge löschen, die keine Videozeile mehr hat – Prüfsumme bzw. bei Thumbnails Prüfsumme + Quelle –,
Dateien ohne Eintrag löschen, Einträge ohne Datei entfernen, Größen korrigieren; wöchentlich und manuell), `maintenance.cache_orphans`
löscht zusätzlich Dateien, die nur noch verschwundene Videos haben, und nicht mehr genutzte Transcodes (nur manuell). Ein fehlender Ordner
lässt die Videozeilen (mit Prüfsumme) stehen und löscht damit nichts automatisch. Das Wurzelverzeichnis des
Volumes gehört dem alten Viewer (`prev_*.dat` …) und wird von yotto nie angefasst.

### Legacy-Migration (`cmd/scripts/migrate-cache`)

Der alte Cache-Name ist `prefix + UPPER(hex(sha256(container_pfad)))`. Das Werkzeug:
1. nimmt die alte runconf (Pfad-Mapping alter Container-Pfad → yotto-Playlist), das alte Cache-Verzeichnis und die yotto-DB,
2. berechnet für jedes in yotto bekannte Video den alten Pfad und dessen Hash, für Videos mit Legacy-Dateien zusätzlich die
   SHA-256 der Videodatei (aus der DB übernommen, wenn Größe/mtime passen, sonst gelesen und gespeichert),
3. konvertiert `prev_*.dat` → Sprite (JPEG-Frames dekodieren und zusammensetzen),
   `thumb_*.dat` → s/m-WebP (Blobs per Magic-Bytes erkennen, `m`-Blob nehmen, Rest neu skalieren),
   `stream_*.webm` → Transcode-Cache-Eintrag (VP9/WebM, auf Desktop direkt nutzbar),
4. schreibt `cache_entries` unter der Prüfsumme; `--dry-run` rechnet die Prüfsummen, schreibt aber nichts und zeigt nur die Statistik.

Da der neue Cache unter `/cache` auf derselben Platte wie der alte liegt, werden Transcodes verschoben statt kopiert (bei EXDEV
kopiert, das Original bleibt). Alter Pfad = runconf-`path` unverändert + `/` + `rel_path` (.NET `Path.Join`), Hash über die UTF-8-Bytes
wie .NET sie liefert (ungültiges UTF-8 → U+FFFD je maximal subpart, keine Normalisierung). `thumb_*.dat` nur für Videos mit
Sidecar-Bild; Previews ohne bekannte Dauer werden übersprungen. Optionen `--cache`, `--path-map ALT=NEU`; idempotent.

### Auto-Dedup (Download-Modul, optional)

Problem: Ein Video wird aus der Playlist entfernt und später (meist als Re-Upload mit anderer ID) wieder hinzugefügt, oder die
kuratierte Fassung (`Anime/` mit eigenen `.info.toml`-IDs) existiert schon. Dieselbe YouTube-ID verhindert bereits das
yt-dlp-Archive; Dedup betrifft also nur **andere IDs mit gleichem Inhalt**.

1. Vor dem Download die neuen Einträge (minus Archive, minus freigegebene IDs) per yt-dlp `--flat-playlist -J` (gleicher
   Aufrufweg wie der Download, einmal je Job) ermitteln, Datum aus `yt_items`; nur wenn das scheitert, aus `yt_items`
   (API-Sync aktiv, letzter Erfolg ≤ 12 h). Einhängestelle:
   `download.Service.SetBeforeDownload` (je Task, nach dem Holen des Archives, vor yt-dlp; `TaskRun.Archive.Add/Remove`,
   `TaskRun.AfterArchiveWrite`). Vergleichsmenge je Playlist: Bibliothek der Playlist / + Bibliotheken im Download-Ziel und
   Videos im Archive des Tasks (Metadaten aus `yt_items`) / alle Bibliotheken + Archive.
2. **Vorfilter ohne LLM** (`services/dedup`): Dauer ±3 s (ohne Dauer nur sehr ähnliche Titel), Titel-Ähnlichkeit über Trigramme
   nach Normalisierung (Groß/Klein, Akzente, Vollbreite, Klammerzusätze, Hashtags, Füllwörter wie „Official Video“/„HD“/„1080p“),
   gleicher Uploader senkt die Hürde; widersprüchliche Folgen-/Teil-/OP-/ED-Nummern und OP vs. ED schließen aus. Höchstens 3
   Kandidaten. Kein Kandidat → normal herunterladen (der Normalfall kostet nichts).
3. **LLM-Bewertung** (LLM-Verbindung) nur für Kandidaten, eine Anfrage je Eintrag: Titel, Uploader, Dauer, Beschreibung-Anfang,
   Upload-Datum beider Seiten (fremde Texte JSON-quotiert) → `{duplicate, match, confidence, reason}`; Prompt und Antwort im
   Job-Log. Eine frühere Antwort zum selben Video der Playlist mit denselben Kandidaten wird wiederverwendet (z. B. für den
   Audio-Task). LLM-Fehler oder ungültige Antwort (Feld fehlt, Duplikat ohne gültigen `match`) → normal laden (fail-open) + Warnung.
4. Duplikat mit Konfidenz ≥ Schwelle → ID ins Archive eintragen (wird nie geladen), nach dem Rückschreiben Event "Duplikat
   übersprungen" + SCN, Eintrag in `dedup_decisions`. Seite „Auto-Dedup“ je Playlist zeigt Kandidat und Match nebeneinander;
   "trotzdem herunterladen" markiert alle Entscheidungen zum Video als freigegeben und reiht einen Lauf ein, der die ID über den
   normalen Archive-Rückschreibweg wieder entfernt; danach überspringt Dedup das Video nie wieder. Dry-Run (Modul oder Download):
   nur bewerten und protokollieren.

Vorteil gegenüber "laden, dann verwerfen": keine Bandbreite für Duplikate, Entscheidung nachvollziehbar und umkehrbar.

### Thumbnail-Export-Modul

Ersetzt "Persist Missing Thumbnails": Für Videos ohne Thumbnail-Datei, deren aktuelles yotto-Thumbnail aus einem Frame
stammt, wird dieser Frame (gleiche Position, höchstens 1280 px breit) als `<basename>.png` (bzw. `.jpg`) ins konfigurierte
Ziel geschrieben (lokaler Ordner oder WebDAV, typischerweise der Bibliotheksordner bzw. sein Nextcloud-Pendant), unter dem
relativen Pfad des Videos in der Bibliothek, nie überschreibend (Part-Datei + Hardlink bzw. MOVE ohne Overwrite; ein
Thumbnail in einem anderen Sidecar-Format gilt als vorhanden).
Modus **automatisch** (nach jedem Medien-Job, der Thumbnails erzeugt hat) oder **manuell** (Button "Jetzt exportieren"
mit Anzahl ausstehender Videos). Job `thumbexport.playlist` (eigener Pool), danach ein Scan der Bibliothek: Der Scanner
findet die Datei als normales Sidecar, die Thumbnails werden daraus neu erzeugt und das Video ist kein Kandidat mehr.
Ziele außerhalb der Bibliothek merkt sich `thumbexport_items`. Dry-Run protokolliert nur.

### Auth

- Beim ersten Start: Admin-Account mit generiertem Passwort (`cryptext.PronouncablePassword`), **im Klartext in der DB**,
  einmal ins Log geschrieben. `yotto reset-password` als Notausgang.
- Login nur mit Passwort, ohne Benutzernamen. Passwörter müssen eindeutig sein, das Passwort bestimmt den Account.
- Rollen: `admin` (alles), `viewer` (nur Bibliothek, optional auf Playlists beschränkt).
  Optional "Bibliothek ohne Login" (anonymer Viewer "Gast" mit konfigurierbaren Playlists, standardmäßig aus).
- Verwaltung → Zugang: Accounts anlegen/ändern/löschen, Passwort im Klartext (beliebige Länge, eindeutig; "Neu generieren"),
  Rolle, Playlists (alle/Auswahl), letzter Login. Der letzte Admin und der eigene Zugang lassen sich nicht herabstufen/löschen.
  Neues Passwort oder neue Rolle beenden die Sessions des Accounts (außer der eigenen aktuellen); Playlist-Änderungen wirken ab dem
  nächsten Request, weil Account und Playlists bei jedem Request frisch geladen werden.
- Sichtbarkeit: eine Regel (`canBrowse`: Playlist + Bibliotheksmodul aktiv, Account darf die Playlist sehen) für Seiten, Fragmente,
  JSON, Suche, Dropdown, Verlauf und alle `/media`- und `/go`-Routen; fremde Playlists/Videos antworten mit 404. Ein Test läuft alle
  registrierten Routen ab (`api/access_test.go`); eine neue Route ohne Zugriffsregel lässt ihn scheitern.
- Session-Cookie (HttpOnly, SameSite=Lax), CSRF-Token für mutierende Requests (Double-Submit-Cookie `yotto_csrf` +
  Formularfeld `_csrf` bzw. Header `X-CSRF-Token`, Cross-Site-Requests über `Sec-Fetch-Site`, ersatzweise `Origin`, abgelehnt), Login-Rate-Limit (je IP und global).

## 4. Frontend-Architektur

Ziel: Server rendert die komplette Seite. JS ergänzt Interaktion, ohne selbst Seiten aufzubauen.

- **Controller-Pattern** (Stimulus-artig, ~150 Zeilen eigener Code): `data-ctrl="video-grid"` an einem Element →
  Registry instanziiert die passende TS-Klasse (`connect()`/`disconnect()`), ein MutationObserver bindet nachgeladene
  Fragmente automatisch.
- **Daten an Elementen**: kleine Objekte als `data-props='{…}'` (templ `templ.JSONString`), größere als
  `<script type="application/json" id="…">` (templ `templ.JSONScript`). Für Sortieren/Filtern trägt jede Karte ihre
  Sortierschlüssel als `data-*` → Sortierung, Filter und Suche laufen clientseitig ohne Request.
- **Fragmente**: Wo sich Teile live ändern (Job-Tabelle, Übersicht), rendert der Server templ-Fragmente
  (`?fragment=<name>`), der Client tauscht sie aus (`swap(el, url)`). SSE-Events lösen das aus.
- **Module**: `core/` (Registry, DOM-Helfer, Fetch-Client mit CSRF, Prefs in localStorage, SSE-Client, Toasts, Popover),
  `controllers/` (grid, hover-preview, player, timeline, filter-popover, playlist-picker, job-table, forms, …).
- Benutzer-Präferenzen (Ansicht, Breite, Sortierung, Wiedergabemodus pro Playlist) in localStorage, Defaults vom Server;
  URL-Query für teilbare Zustände (`?sort=`, `?q=`, `?f=`, `/watch/<id>?t=`).
- Lange Listen (Favorites ~945): alles server-gerendert (gzip ~130 KB), Thumbnails mit `loading="lazy"` und
  `content-visibility: auto` auf Karten. Kein virtuelles Scrolling nötig. Beschreibungsauszüge rendert der Server nur für
  die Ansicht Detailliert; schaltet der Client dorthin, lädt er sie über `/api/playlists/<id>/descriptions` nach.
- **Footer** auf jeder Seite (wie ebook-db-webview): links Kontext (Playlist, Anzahl Videos, Größe, gelöscht, letzter Sync),
  rechts DB-Zeit, Render-Zeit, Commit-Hash. Zeiten misst eine Middleware, eingesetzt über einen Platzhalter beim Rendern.

## 5. Seiten

| Bereich | Seiten |
|---|---|
| Bibliothek | Top-Bar: Logo, **Playlist-Dropdown** (gruppiert, durchsuchbar), Suche, Icon-Buttons mit Dropdown für Ansicht (Grid, Grid klein, Grid groß, Detailliert, Kompakt, Timeline), Sortierung, Breite, **Filter** (Popover: Status Neu/Gelöscht/Ausstehend – nur die Status, die Karten der Playlist haben können, mehrere = oder –, Dauer, Upload-Jahr, Uploader; URL `?f=new&f=gone&f=pending`) und Wiedergabemodus. Aktive Filter und Suche als Chips mit × über der Liste. Keine Seitenleiste. |
| Wiedergabe | Watch-Seite: Player, dezenter Icon-Button für den Modus, Download, YouTube-Link; Tabs Beschreibung / Timeline / Datei & Metadaten / Verlauf; "Weiter in …" |
| Verwaltung | **Übersicht** (Einstieg: Kennzahlen, Gesundheit Playlists × Module, Probleme, Systeminfos wie ffmpeg-/yt-dlp-/deno-Version, Speicher, letzte Änderungen), **Änderungslog**, Playlists (Liste + Module), Jobs (Tabelle + Live-Log), Cache, yt-dlp (Presets, globale Argumente, Cookies), Verbindungen, Zugang, Einstellungen (Allgemein, Transcoding, Parallelität, Dry-Run) |
| Sonstiges | Login, Fehlerseiten, `/api/health` |

Die Verwaltung muss mobil nur benutzbar sein (Navigation als Drawer). Die Bibliothek wird mobil voll gestaltet: Top-Bar zweizeilig
(Playlist-Dropdown + Werkzeuge in der zweiten Zeile), 2-spaltiges Grid, Popover als Bottom-Sheet, Transcode (HLS) für Formate,
die iOS nicht abspielt. Touch: Tippen aufs Thumbnail spielt die Frame-Vorschau, erneutes Tippen bzw. Tippen auf den Titel öffnet das
Video; Tap-Flächen mindestens 44 px (`pointer: coarse`); im Player springt ein Doppeltipp links/rechts ±10 s.

## 6. Was in den Bestandssystemen steckt und leicht vergessen wird

1. **`.info.toml`-Sidecars** (Anime, Kids): überschreiben Metadaten, teils ohne info.json → muss der Scanner können.
2. **`[Raw]`-Ordner**: Download-Ziel ≠ Bibliotheksordner. Abgedeckt durch getrennte Module; Duplikate verhindert Auto-Dedup.
3. **Mehrere Download-Tasks pro Playlist** (Video + mp3) und Download-only-Playlists ohne Bibliothek.
4. **Eventual-Consistency-Reihenfolge** der Download-Tasks (ältester Erfolg zuerst).
5. **Cookies-Datei** (läuft ab → Warnung im UI), **SOCKS5-Proxy**, Rate-Limit, Sleep-Intervalle.
6. yt-dlp braucht inzwischen eine **JS-Runtime (deno)** für YouTube → im Image.
7. **Teil-Downloads** (`*.fNNN.<ext>`, `*.part`, `*.temp`) nie hochladen und vom Scanner ignorieren. Der Fund in Favorites
   (`….f616.mp4`) entstand vermutlich so: Lauf abgebrochen, bevor yt-dlp Video- und Audiospur zusammengeführt und das Skript
   das Temp-Verzeichnis geleert hatte; der nächste Lauf hat mit `rclone copy` alles im Temp-Verzeichnis hochgeladen.
   yotto lädt nur fertige Dateien hoch und leert das Job-Verzeichnis immer.
8. **TVC-JSON byte-identisch** weiterschreiben; die ~800 historischen JSONs je Playlist per `cmd/scripts/import-tvc`
   einspielen → Titelhistorie ab 2015.
9. Lösch-Erkennung genau wie bisher: ID weg **oder** Titelwechsel zu "Deleted video"/"Private video"; keine Doppel-SCN.
   Einträge mit diesem Platzhalter werden per `videos.list` gegengeprüft: liefert YouTube das Video (nicht privat), gilt
   sein echter Titel (playlistItems meldet zeitweise ganze Seiten öffentlicher Videos als "Deleted video").
   Mit „Gegenprüfen“ (`notify_verified`) gilt das auch für verschwundene IDs: kennt `videos.list` das Video noch, wurde
   es von Hand entfernt → keine SCN, nicht „auf YT gelöscht“. Über ein YouTube-Konto gelesene Playlists prüfen immer,
   weil die TV-Schnittstelle gelöschte und private Videos einfach auslässt.
10. **Reihenfolge**: Quelle ist die YouTube-Playlist-Position aus dem API-Sync; Videos ohne API-Daten nach "zuerst gesehen".
    Gibt es Order-Einträge, bleiben sie die gespeicherte Reihenfolge, und der Sync überträgt nur Änderungen auf YouTube
    (verschobene und neue Videos) als minimale Zeilenverschiebung; ohne Änderung auf YouTube bleibt die Datei byte-gleich
    (der erste Export entspricht dem Import). Ohne Order-Einträge sortiert die Bibliothek direkt nach API-Position.
11. Alter Viewer schreibt `.png` in Datenordner → in yotto nur explizit über das Thumbnail-Export-Modul.
12. Fehlerhafte info.json darf nur das eine Video betreffen, nicht den ganzen Ordner.
13. Speicherbedarf Temp: Downloads landen erst in `/app/tmp` → Plattenplatz in der Übersicht anzeigen, Temp nach jedem Task leeren.
14. Secrets aus den Skripten (WebDAV-Passwort, API-Key, Proxy) wandern in die DB. Der Deploy-Key gehört nicht ins Git
    (BuildKit-/CI-Secret statt `.secrets/` wie in ebook-db-webview).

## 7. Meilensteine

| # | Meilenstein | Ergebnis |
|---|---|---|
| M0 | [Fundament](milestones/M0-foundation/MILESTONE.md) | Leeres, deploybares Gerüst: Build, CI/CD, DB, Auth, Layout, Footer, Asset-Pipeline, Logo |
| M1 | [Bibliothek & Wiedergabe](milestones/M1-library/MILESTONE.md) | Playlists mit Library-Modul, Scanner, Hauptansicht, Watch-Seite, direkte Wiedergabe, runconf-Import |
| M2 | [Jobs & Medien](milestones/M2-jobs-media/MILESTONE.md) | Job-System, Änderungslog, Admin-Übersicht, Thumbnails, Previews, Transcode, Cache-Seite, Cache-Migration |
| M3 | [Reihenfolge](milestones/M3-order/MILESTONE.md) | Order-Import, Sortierung, Git-Export |
| M4 | [Verbindungen & Benachrichtigungen](milestones/M4-connections/MILESTONE.md) | WebDAV/SCN/Git/YouTube-API/LLM zentral, Fehler-/Überfällig-Benachrichtigungen |
| M5 | [Playlist-API-Sync](milestones/M5-apisync/MILESTONE.md) | tvc-youtube-playlists ersetzt, gelöscht/ausstehend in der UI, Reihenfolge aus YouTube |
| M6 | [Downloads](milestones/M6-download/MILESTONE.md) | yt-backup ersetzt |
| M7 | [Auto-Dedup & Thumbnail-Export](milestones/M7-dedup-thumbexport/MILESTONE.md) | Duplikate per LLM vermeiden, Thumbnails in die Ablage schreiben |
| M8 | [Zugänge, Mobil & Betrieb](milestones/M8-polish/MILESTONE.md) | Mehrere Accounts, Mobile-Feinschliff, Betrieb |
| M9 | [Umstieg](milestones/M9-cutover/MILESTONE.md) | Importe, Cache-Migration, Umschalten an einem Tag |

Nach M2 kann youtube-dl-viewer ersetzt werden, nach M6 alle Skripte. Der Umstieg passiert trotzdem gesammelt in M9.

## 8. Später / Ideen

- Untertitel (`.vtt` als `<track>`) und Kapitel aus info.json im Player.
- Wiedergabeposition / "gesehen" pro Account.
- Perceptual Hash der Thumbnails als zusätzliches Dedup-Signal.

## 9. Offene Fragen

Keine offenen Fragen.
