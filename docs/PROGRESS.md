# Fortschritt (autonomer Lauf M0–M8)

## Morgen-Zusammenfassung (2026-11-26)

M0–M8 sind fertig, jeweils mit Review-Agent danach. 104 Commits auf master (nichts gepusht, keine Tags, goext unverändert),
16 Migrationen, 6 Werkzeuge unter `cmd/scripts/` (davon `fake-ytdlp` nur für Tests). `make build`, `make test`, `make lint`
sind am Ende grün. Echte Daten wurden nur gelesen; in /home/mike/Nextcloud ist seit Laufbeginn keine Datei neu entstanden.

Lokal zum Ansehen: `make run`, DB `_run-data/app/yotto.db` (24 Playlists aus der runconf, gescannt, Favorites mit
TVC-Historie), Admin-Passwort `PifZuzoftGibikso`. Die lokale Dev-Config erzwingt Dry-Run.

### Stand je Meilenstein

| | Stand | Nicht prüfbar / offen |
|---|---|---|
| M0 Fundament | fertig | Push/CI-Deploy (Secret + Zielhost fehlen) |
| M1 Bibliothek | fertig | Safari/iOS |
| M2 Jobs & Medien | fertig | Hash-Stichprobe und ≥ 95 %-Migration gegen echten Alt-Cache (lokal keiner vorhanden); Dauer der Prüfsummen auf der Produktionsplatte |
| M3 Reihenfolge | fertig | Live-Vergleich Favorites (Ersatzprüfung: 945 Videos, 0 Abweichungen) |
| M4 Verbindungen | fertig | echte Dienste; "Überfällig" nur per Test |
| M5 API-Sync | fertig | echter YouTube-Sync, TVC-Upload, Lösch-SCN (nur gegen Fakes) |
| M6 Downloads | fertig | echter YouTube-Download (nur mit Fake-yt-dlp) |
| M7 Dedup & Thumb-Export | fertig | echter LLM-Aufruf, echtes Nextcloud-WebDAV |
| M8 Zugänge, Mobil, Betrieb | fertig | echtes iPhone (HLS in Chrome-iPhone-Emulation + Android-Emulator geprüft) |

Wichtigste Funde der Reviews: git im Order-Push hätte bei kaputter Arbeitskopie im yotto-Repo selbst gearbeitet (behoben,
Repo geprüft: unverändert) · YouTube-Antwort ohne `items` hätte alles als gelöscht markiert · Proxy-Secrets in
yt-dlp-Ausgaben · verlorene Download-Läufe in der Queue · Dedup prüfte Re-Uploads seit dem letzten Sync nicht ·
HLS-Links erneuerten ihre Signatur selbst. Alles behoben.

### Entscheidungen, die du dir ansehen solltest

211 Einträge in [DECISIONS.md](DECISIONS.md); Auswahl (Z. = Zeile dort). Achtung: Die Agents haben PLAN.md an ihre
Entscheidungen angepasst – Abweichungen vom ursprünglichen Plan siehst du nur im Diff gegen `6eb6239`.

**M0**
- **Dry-Run nur in Dev erzwungen** (Z. 5) – in `production` entscheidet allein der DB-Schalter `dry_run`. Ist er aus, wirkt alles sofort nach außen.
- **Login-Rate-Limit** (Z. 8, 23) – 10 Fehlversuche/IP und 100 global in 15 min, danach 429 auch bei richtigem Passwort; Passwortsuche nicht timing-safe. Global lässt sich jeder 15 min aussperren.
- **goext über BuildKit-Secret** (Z. 9) – lokal `.secrets/deps-key`, CI `GOEXT_DEPS_KEY`.
- **Port 127.0.0.1:9322, `/cache` = Volume des alten Viewers** (Z. 14) – yotto schreibt nur in `thumb/`, `preview/`, `transcode/`.

**M1**
- **runconf-Übersetzung** (Z. 27) – `transcoded` → Automatisch + Vorab-Transcode; Sortierungen category/views/rating → Datum ↓; `*_disabled`, thumbnailmode, theme ignoriert.
- **Leerer Scan bricht ab** (Z. 30) – schützt vor fehlendem Mount, nicht vor halb verfügbarem Ordner.
- **Symlinks nach außen ignoriert** (Z. 54).
- **"Neu" = 30 Tage** (Z. 42) – fest codiert.
- **Signierte Medien-URLs 24 h** (Z. 45) – erzeugt erst beim Klick über `/go/…`; kopierter Link funktioniert 24 h ohne Login.
- **VLC-Links aus `X-Forwarded-*`** (Z. 46) – keine Einstellung "öffentliche URL"; Reverse-Proxy muss die Header setzen.

**M2**
- **Preview-Sprites** (Z. 79) – 320×180 statt 480 px, Keyframe-Frames (bis ~5 s daneben), dafür schnell.
- **Transcode-Cache-Limit 100 GB** (Z. 88) – voll → Vorab-Transcode endet als "Cache voll".
- **Cache per SHA-256 der Videodatei** (Z. 214) – jede Datei wird einmal ganz gelesen (erster Lauf nach dem Update hasht die ganze Bibliothek, Medien-Pool 1 gleichzeitig); dafür überlebt der Cache Umbenennen/Mount-Wechsel und Kopien teilen ihn. Der bisherige lokale Cache wurde nicht übernommen.
- **Wöchentlicher Index-Abgleich löscht unbekannte Dateien** (Z. 92) in `thumb/`, `preview/`, `transcode/` (älter als 1 h) und Einträge, deren Prüfsumme keine Videozeile mehr hat – auf dem geteilten Volume relevant.
- **Legacy-Hash** (Z. 94) – runconf-`path` + `rel_path` ohne Unicode-Normalisierung; Pfade müssen exakt stimmen. migrate-cache hasht zusätzlich die Videodateien (Z. 215) – Laufzeit am Umstiegstag einplanen.
- **migrate-cache verschiebt `stream_*.webm`** (Z. 95) – der alte Viewer verliert seine Transcodes; Rückweg eingeschränkt.

**M3**
- **SSH-Host-Key per accept-new** (Z. 108).
- **DB gewinnt beim Order-Push** (Z. 109) – Handänderungen im Order-Repo gehen bei Konflikt verloren.

**M4**
- **Verbindungs-Secrets im Klartext in der DB** (Z. 116) – UI/Logs zeigen nur "gesetzt"; DB-Backups enthalten sie.
- **"Testen" wirkt trotz Dry-Run** (Z. 117) – SCN-Test sendet echt.
- **Überfällig = 2. verpasster Termin + 15 min; Status-SCN nur mit gesetzter Einstellung `notify.connection`** (Z. 119, 120).

**M5**
- **Order-Datei bleibt Quelle der Reihenfolge** (Z. 126) – der Sync überträgt nur YouTube-Änderungen als minimale Verschiebung (Favorites weicht heute in 62/920 von YouTube ab). Abweichung von PLAN §6.10 in der Urfassung.
- **Schalter "Neue Videos oben"** (Z. 127) – Standard aus, für Favorites beim Umstieg einschalten.
- **SCN-Regel mit Zweitmeldung** (Z. 129, 139) – exakt wie das Skript: verschwindet ein bereits als gelöscht markierter Eintrag später ganz, kommt eine zweite SCN.
- **Keine Sperre bei vielen Entfernungen** (Z. 130, 140) – fehlerfreie API-Antwort gilt; nur Fehler oder leere Liste bei bekanntem Stand → Abbruch ohne Übernahme.
- **Dry-Run speichert den API-Stand** (Z. 131) – im Dry-Run gesehene Löschungen werden später nicht mehr gemeldet. Beim Umstieg beachten.
- **API-only-Playlists im Dropdown** (Z. 136, 137).
- **Zeitzone über `TZ=Europe/Berlin`** (Z. 132, 141) – TVC-Dateinamen, Cron, Order-Stempel; ohne TZ sortieren TVC-Dateien falsch.

**M6**
- **import-ytbackup-Zuordnung** (Z. 151) – Audio-Tasks werden zweiter Task derselben Playlist; Module bleiben ohne `-enable` aus.
- **Existierende Zieldatei → nicht überschreiben, Video trotzdem ins Archive** (Z. 155) – eine kaputte Altdatei verhindert Neuladen dauerhaft.

**M7**
- **Dedup fail-open** (Z. 170, 185) – LLM-Fehler → normal laden, nicht erneut prüfen.
- **Dedup-Defaults** (Z. 171) – Vergleichsmenge "Download-Ziel", Schwelle 80 %.
- **Thumbnail-Export rendert Frame neu** (Z. 179) – Originalauflösung bis 1280 px statt Cache-Thumbnail.
- **Export in Bibliotheksordner erlaubt, "automatisch" startet sofort** (Z. 180, 182) – einzige Stelle, an der yotto in Bibliotheken schreibt.

**M8**
- **Passwörter ≥ 6 Zeichen, Login trimmt Leerzeichen am Rand** (Z. 192, 211).
- **Bibliothek ohne Login** (Z. 194) – Gast-Account, Standard aus.
- **HLS für iOS, Chrome, Android** (Z. 199, 202) – ein fortlaufender ffmpeg je Zuschauer, immer H.264; Firefox behält Live-Stream mit eigener Leiste. Große Erweiterung, auf echtem iPhone ungeprüft.
- **Signierte HLS-URL im HTML der Watch-Seite** (Z. 201, 208) – 24 h für alle Segmente.
- **HLS-Vorlauf bleibt bis Session-Ende auf Platte** (Z. 210) – ~0,5 GB je Zuschauer (2 h, 720p) unter `<data>/tmp`.

### Vor M9 zu tun

**Secrets & Deploy**
- CI-Secret `GOEXT_DEPS_KEY` anlegen (lokal für `make docker`: `.secrets/deps-key`, gitignored, existiert noch nicht).
- `/var/docker/__run/yotto.sh` auf dem Server (Vorlage `_data/yotto.sh`): Port `127.0.0.1:9322`, `/app` → `/var/docker/yotto`, `/cache` → `/media/youtube-dl-viewer-cache`, Bibliotheken ro unter `/data`, `TZ=Europe/Berlin`.
- Reverse-Proxy setzt `X-Forwarded-Proto` und `X-Forwarded-Host`.
- Produktion startet ohne erzwungenen Dry-Run: globalen Dry-Run bis zum Umschalten bewusst an, dann aus (Lücke Z. 131 beachten).

**In der UI konfigurieren**
- Verbindungen: SCN (+ Einstellung `notify.connection`), Git (Order-Repo, SSH-Key erzeugen und als Deploy-Key hinterlegen), YouTube-API, WebDAV/Nextcloud, LLM. Secrets aus `_references` nur über die UI eintragen.
- yt-dlp-Seite: Cookie-Datei hochladen, Proxy eintragen. Transcode-Cache-Limit an die Platte anpassen. Accounts anlegen (z. B. "Kinder").

**Schalter**
- "Neue Videos oben" für Favorites an, übrige Playlists prüfen.
- Module nach `import-ytbackup -enable` bzw. von Hand einschalten.
- Dedup erst im Modul-Dry-Run einfahren, Schwelle/Vergleichsmenge festlegen. Thumbnail-Export Modus und Ziel festlegen.
- Lokal ist der Schedule `media.generate_all` aus (würde ~1.900 Videos verarbeiten) – nur relevant, falls die lokale DB weiterverwendet wird.

**Importe** (M9-Checkliste ist angepasst)
- `import-runconf -map` → `import-order` → `import-tvc --tz Europe/Berlin` → `import-ytbackup` → `migrate-cache --path-map`, jeweils zuerst `--dry-run`.
- Vor dem echten migrate-cache klären, ob der alte Viewer seine Streams verlieren darf (Z. 95).
- Erster API-Sync mit TVC-Export braucht eine lesbare letzte TVC-Datei.

**Nicht prüfbare Kriterien, im Dry-Run bzw. auf der Test-Instanz nachholen**
- iPhone/iOS-Safari (HLS), echter YouTube-Download, echter API-Sync + TVC-Upload + Lösch-SCN, echter LLM-Aufruf,
  Nextcloud-WebDAV, Order-Push gegen das echte Remote, "Überfällig" live, CI-Deploy,
  migrate-cache ≥ 95 % (Risiken: runconf-Pfade, inzwischen ersetzte Dateien, Umlaute).

**goext-Wünsche** (goext wurde nicht geändert)
- ginext/HTTP-Server: Header-Timeout (Slowloris).
- Dateien bei frühem Client-Abbruch schließen (M2-Review).
- `cmdext`: Prozess pausieren/fortsetzen (SIGSTOP/SIGCONT), um den HLS-Vorlauf zu begrenzen.

---

Orchestrator-Protokoll. Nach jedem Sub-Agent ein Eintrag. Bei Neustart hier weitermachen.

Paketplan:
- M0: a) Build/Docker/CI/DB/HTTP/Auth · b) Frontend-Basis
- M1: a) Playlists + Scanner · b) Bibliothek-UI · c) Watch + Wiedergabe + runconf-Import
- M2: a) Job-System · b) Änderungslog/Übersicht · c) Medien · d) Cache-Seite + migrate-cache
- M3 · M4 · M5: a) Sync/Reihenfolge/TVC-Export b) Historien-Import + UI · M6: a) yt-dlp + Tasks b) Import
- M7: a) Auto-Dedup b) Thumbnail-Export · M8
- Nach jedem Meilenstein: Review-Agent.

## Log

### M0a – Backend-Gerüst · ccd0188
- Build/Makefile/Generatoren, Docker + CI, SQLite + Migrationsrunner (0001), Session-Login, CSRF, Rate-Limit, reset-password, /api/health.
- Geprüft: build/test/lint grün, make run + curl-Login, Docker-Build mit vendorter goext-Kopie.
- Offen: CI braucht Secret `GOEXT_DEPS_KEY`; Deploy erwartet `/var/docker/__run/yotto.sh`. 11 DECISIONS-Einträge.

### M0b – Frontend-Basis · 542da6b
- Layout (Top-Bar, Admin-Rail/Drawer, Footer mit Timings), Logo/Favicon, CSS-Tokens Light/Dark, TS-Kern (Registry, Props, Fetch/CSRF, Prefs, Theme, Dropdown/Bottom-Sheet, Toasts, swap).
- Geprüft im Browser (Light/Dark/390px), build/test/lint/tscheck grün. M0 auf "fertig".
- Offen: CI-Deploy nicht prüfbar; `window.yotto`-Debug-Handle (Review entscheidet). 6 DECISIONS-Einträge.

### M0 Review · 3a827cd
- Behoben: Sliding-Session-Cookie, CSRF via Sec-Fetch-Site (Proxy-fest), Open-Redirect-Lücken, Migrations-Lock, busy_timeout zuerst, 404 mit Middleware, window.yotto entfernt.
- Bewusst nicht geändert (DECISIONS): Passwort-Lookup nicht timing-safe, Fehlversuchszähler pro IP wird bei Erfolg zurückgesetzt.
- M0 fertig.

### M1a – Playlists, Scanner, runconf-Import · d60f887
- Migration 0002, Admin-Playlists (Gruppen, Reihenfolge, Library-Einstellungen), inkrementeller Scanner (Start/periodisch/manuell), `cmd/scripts/import-runconf -map`.
- Echt geprüft: runconf → 24 Playlists (nicht 23, "MC Manhunt" neu; Kriterium angepasst), 2.057 Videos/362 GB in 2,5 s, inkrementell ~0,2 s.
- Lokale Test-DB: `_run-data/app/yotto.db` (gitignored, Standard für make run). 11 DECISIONS-Einträge.
- Übergangsregeln: order-* → Datum ↓ bis M3, transcode → auto und timeline → grid bis M2.

### M1b – Bibliothek-UI · ad61795
- Routen /p/<id>, /search, Top-Bar mit Playlist-Dropdown/Ansicht/Sortierung/Breite/Filter/Modus, 5 Ansichten, Chips, Prefs in localStorage, Filter in URL, /media/thumb, Mobil-Layout.
- Geprüft im Browser (Light/Dark/390px), Server- und Client-Sortierung identisch über 945 Favorites; Favorites 30–37 ms, 128 KB gzip.
- Offen für M1c: externe Modi, ⓘ, signierte URLs, Watch-Seite. 8 DECISIONS-Einträge (u. a. LIKE statt FTS5, "Neu" = 30 Tage).

### M1c – Watch-Seite & Wiedergabe · 75005e3
- /watch/<id> mit Player, Tabs, "Weiter in", ?t=; /media/file + /media/download mit Ranges, signierte URLs (24 h, erzeugt per /go/<id>/<mode>); externe Modi + ⓘ; Automatisch per canPlayType; Tastatur.
- Geprüft in Chrome: mp4/mkv(VP9, AV1)/webm, Range ab 4,93 GB → 206, signierte URL ohne Cookie, Manipulation → 403. M1 fertig.
- Nicht prüfbar: Safari/iOS. Offen: Server-Shutdown wartet auf offene Streams. 9 DECISIONS-Einträge.

### M1 Review · 963165b
- Behoben: Shutdown bricht Streams sofort ab (sonst 5 s), Scan vs. Playlist-Löschung, Scan-Status-Reset, Symlinks nach außen, Dauer-Sortierung, Teil-Downloads mit Suffix.
- Geprüft ohne Befund: Signaturen, Path-Traversal, /go-Redirects, Berechtigungen, XSS, Titelregeln, Import-Idempotenz.
- Nicht geändert: kleiner Spalt beim Player mobil, kein Header-Timeout (bräuchte goext). M1 fertig.

### M2a – Job-System · 199cabf
- Migration 0003 (jobs, schedules, cache_entries), persistente Queue mit Pools/Dedupe/Prioritäten, Restart-Recovery, Job-Logs, Prozessgruppen-Kill, Cron-Scheduler, library.scan als Job, SSE /api/events, Jobs-Seite live, Jobs-Pill, Einstellungsseite (Dry-Run, Parallelität, Schedules).
- Geprüft: Tests (Queue/Scheduler/Kill/Recovery), Browser Light/Dark/390px.
- API: `jobs.Register(j, jobs.Definition[P]{…})`, `t.Enqueue`, `j.DeclareSchedule`. Offen: Jobs-Tabelle mobil scrollt seitlich; dev-only Job `dev.process`. 11 DECISIONS-Einträge.

### M2b – Änderungslog & Übersicht · 9bda631
- Event-Service mit Sammel-Events pro Job (`r.Events()`), Tabelle `event_videos`, `VideoEvents` für M5; Änderungslog mit Filtern/Pagination/Live; Übersicht mit Kennzahlen, Problemen, Gesundheitsmatrix (`Overview.RegisterModule`), Systeminfos.
- Geprüft: Tests, Browser Light/Dark/390px, Probleme mit präparierter DB-Kopie.
- Offen: os.Stat auf Bibliotheksordner bei jedem Laden (Hänger bei Netzlaufwerk möglich); Batching nur bei Jobs über viele Videos. 7 DECISIONS-Einträge.

### M2c1 – ffprobe, Thumbnails, Previews · 299206f
- `video_probes` (Migration 0005), WebP-Thumbs s/m, Preview-Sprites (Keyframe-Seeking), Hover-Preview, Timeline-Ansicht + Watch-Tab, Medien-Routen mit Langzeit-Caching, Spalte "Medien" in der Matrix.
- Jobs: `media.playlist` (probe → thumbs → previews, gebündelte Events, Schedule `media.generate_all`), `media.video` on demand.
- Echt geprüft: 1,4–2,2 s/Video. Browser Light/Dark/390px.
- Offen: Schedule `media.generate_all` in der lokalen DB deaktiviert (sonst ~1.900 Videos) – muss in den Einstellungen wieder an. 8 DECISIONS-Einträge.

### M2c2 – Transcode · aabd8c5
- Profile (H.264 fMP4 Standard, VP9, eigene), Live-Transcode mit ?t=-Seeking und eigener Leiste, Live-Limit (503), Transcode-Cache mit Range/LRU/Invalidierung, Job `media.transcode` in der Cron-Kette, Modus Automatisch/Transcode. VLC bleibt bei der Originaldatei.
- Echt geprüft: erstes Bild 0,59 s, Seeking 0,63–0,78 s (AV1/VP9), kein ffmpeg nach Abbruch.
- Offen: **iOS-Safari spielt Live-Transcode vermutlich nicht** (braucht Ranges) → in M8 relevant (Akzeptanz "jedes Video am iPhone"). H.264-mkv-Messung fehlt. 8 DECISIONS-Einträge.

### M2d – Cache-Seite & migrate-cache · d648433
- Cache-Seite aus DB mit gespeichertem Snapshot (62k Einträge: 1,5 ms), Aktionen Fehlende/Verwaiste/Abgleich (wöchentlich), Watch-Tab Cache-Status, `cmd/scripts/migrate-cache` (prev/thumb/stream, .NET-exakter Hash, idempotent, Dry-Run).
- Akzeptanz: Hover 1 Request ✓, < 200 ms ✓ (Übersicht bei 62k knapp 77–160 ms), H.264-mkv 0,65 s ✓, Neustart ✓, Migration ≥ 95 % **nicht prüfbar** (M9).
- M9-Risiken: runconf-Pfade müssen exakt stimmen; ersetzte Dateien nicht erkennbar; Umlaute nur per Test. M2 fertig.

### M2 Review · b648c34
- 18 Bugs behoben: Job-Log-Tail bei langen Zeilen, Shutdown-Status, migrate-cache robust (kaputte .dat, geänderte Videos, unterbrochene Läufe, SIGINT), Übersicht gegen hängende Mounts begrenzt (100 ms, 30 s Cache) + Indizes (Migration 0006), Events trotz Abbruch, Verwaiste-Löschen vs. Neuerzeugung, Video-Lock beim Transcode, pausierte Live-Streams enden nach 90 s, ffmpeg nie im Bibliotheksordner.
- Nicht geändert: Dry-Run ohne read-only-DB, offene Dateien bei frühem Client-Abbruch (bräuchte goext), ms-Race migrate-cache vs. Abgleich.
- M2 fertig.

### M3 – Reihenfolge · 47b74b2
- Migration 0007, Parser/Writer (`services/ordersync`), `import-order`, Sortierung Playlist-Reihenfolge ↑/↓, Auto-Append nach Scan, Order-Modul + Repo-Einstellungen mit ed25519-Key, Job `order.push` (nur gegen Bare-Repos getestet), Matrix-Spalte "Order".
- Akzeptanz: Import→Export byte-identisch für alle 4 Dateien ✓; Live-Vergleich nicht prüfbar, Ersatzprüfung 945 Favorites 0 Abweichungen.
- Offen: bei Rebase-Konflikt gewinnt die DB; `TestCancel` (jobs) einmal flaky (isoliert 30/30 grün). 7 DECISIONS-Einträge.

### M3 Review · 7cd912d
- Behoben: echter Race in services/jobs (Cancel vor In-Memory-Registrierung → TestCancel-Flake), **git lief bei kaputter Arbeitskopie im übergeordneten yotto-Repo** (jetzt GIT_CEILING_DIRECTORIES + Reparatur/Neuklon; yotto-Repo geprüft: unverändert), BOM/CRLF/fehlender EOL im Export (Migration 0008), Credentials in Remote-URL abgelehnt.
- Nicht geändert: gemischte Zeilenenden, alte Datei bleibt bei Umbenennung im Repo. M3 fertig.

### M4 – Verbindungen & Benachrichtigungen · 5873443
- Migration 0009 (connections, status_states), 5 Verbindungstypen mit Testen/"verwendet von"/Secret-Schutz, Clients webdav/youtube/llm, `notify.send`-Job, SCN nur bei Zustandswechsel, Überfällig-Erkennung, Order-Push auf Git-Verbindung (Settings-Übernahme beim Start).
- Akzeptanz ✓ (Tests gegen Fakes + Browser gegen lokalen WebDAV-Fake): falsches Passwort verständlich; genau 1 Fehler- + 1 Recovery-SCN, auch über Neustart.
- **Abweichung:** eigener SCN-Client statt `goext/scn` (feste URL in goext); später durch `goext/scn` ersetzt (siehe unten).
- Offen: Überfällig nur per Test geprüft; SCN-Testklick sendet auch im Dry-Run.

### M4 Review · fc84748
- 11 behoben: WebDAV-Redirect als Scheinerfolg, PUT-Retry-Race, 207 bei DELETE/MOVE; **YouTube 200 ohne items → hätte in M5 alles als gelöscht markiert**; API-Key bei Cross-Host-Redirect; Retry-After/Quota; Überfällig-Race + sofort überfällig nach Reaktivierung; Migrations-Event; LLM-Testprompt-Tokens.
- Nicht geändert: kein Stall-Timeout bei WebDAV-Streams, SSH-Key einer Git-Verbindung nicht entfernbar, `max_completion_tokens` nicht überall kompatibel. M4 fertig.

### M5a – API-Sync, Reihenfolge, TVC-Export · e4ee51e
- Migrationen für playlist_apisync/yt_items/yt_item_titles, Job `apisync.playlist` (Diff, SCN-Regel, Events, Quota nach pazifischem Tag), API-Sync-Abschnitt im Formular, TVC-Writer, Matrix-Spalte.
- Golden-Test: 999 echte TVC-Dateien, 418 byte-identisch, 580 alte CRLF-Dateien identisch bis auf CR, 1 Datei von 2015 mit "time"-Feld weicht ab. Akzeptanz-Tests gegen Fakes ✓.
- Reihenfolge: Order-Datei bleibt Stand, nur YouTube-Änderungen werden übertragen (Favorites weicht in 62/920 von YT ab). Schalter "Neue Videos oben" muss beim Umstieg für Favorites an.
- Prüfen im Review: löst das Verschwinden eines bereits als gelöscht markierten Eintrags wirklich eine SCN aus (Skript-Regel)? 9 DECISIONS-Einträge.

### M5b – TVC-Import & UI · 44679e3
- `import-tvc` (gleiche Diff-Logik, keine SCN, ein Sammel-Event, idempotent), Badges gelöscht/ausstehend/neu + Filter, Footer, Watch-Tab "Verlauf", API-only-Playlists.
- Echt: Favorites 787 Dateien in 2,5 s; "Hexagons are the Bestagons" zeigt 10 Titel mit Datum ✓. Export/SCN-Kriterien nur gegen Fakes; echter YouTube-Lauf nicht prüfbar (M9).
- Offen: Dateinamen-Zeitzone hängt an `TZ=Europe/Berlin` (Container muss TZ setzen; import-tvc hat `--tz`). M5 fertig.

### M5 Review · e5843a5
- SCN-Regel gegen Skript geklärt: auch Verschwinden eines bereits markierten Eintrags → SCN (Skript-Logik zitiert in DECISIONS; reference/scripts.md korrigiert).
- Behoben: **Schutz gegen Massen-Entfernung** (Schwelle mit Freigabe-Button, inzwischen entfernt, s. u.), erster Sync ohne lesbaren TVC-Ordner schlägt fehl, Suche/Beschreibungen respektieren deaktivierte Library, "ausstehend" erst nach erstem Sync, "Neu"-Filter, `TZ=Europe/Berlin` als Dockerfile-Default.
- M5 fertig.

### M6a – yt-dlp-Verwaltung & Task-Konfiguration · 41d64ba
- `ytdlp.update` (GitHub-Release + Checksumme, täglich), yt-dlp-Seite (Presets, globale Args, Rate/Sleep, Proxy als Secret, Cookie-Upload mit Ablaufwarnung), Download-Abschnitt im Formular, Argument-Bau mit Golden-Tests gegen yt-backup, `import-ytbackup` (Kopie: 21 Tasks / 18 Playlists, idempotent), Matrix-Spalte.
- Hinweis: Audio-Tasks sind zweite Tasks derselben Playlist (PLAN §2); Import aktiviert Module nur mit `-enable`. deno lokal nicht installiert (im Image vorhanden). 10 DECISIONS-Einträge.

### M6b – Download-Job · a2aa0d1
- Job je Playlist (Tasks ältester Erfolg zuerst), Archive nur bei 404 leer, yt-dlp mit Fortschritt/Fehlerklassen, Teil-Dateien verworfen, Ablage ohne Überschreiben (WebDAV Part+MOVE, lokal Hardlink), Archive nur um Abgelegtes ergänzt, SCN YT-DL, Rescan, Temp immer leer, Jetzt ausführen, Dry-Run.
- Akzeptanz: alle 3 Kriterien per Tests mit Fake-yt-dlp (`cmd/scripts/fake-ytdlp`) + WebDAV/SCN-Fakes und im Browser ✓; echter YouTube-Download nicht prüfbar. M6 fertig.
- M7-Hook: `download.Service.SetBeforeDownload(fn)`, `tr.Archive.Add(download.YouTubeEntry(id))`. 11 DECISIONS-Einträge.

### M6 Review · ef68545
- 10 behoben: **Secrets in yt-dlp-Ausgabe** (Proxy/Cookies jetzt überall maskiert), Archive vor Rückschreiben neu gelesen + gemergt (CRLF/BOM), geteilte Archive verboten, lokale Ziele durch Symlinks/data/cache geprüft, **wartende Läufe gingen verloren → jetzt `jobs.Definition.Merge`**, Update löscht keine benutzte yt-dlp-Version, Temp beim Start leeren, Rescan nach Abbruch, Fake-yt-dlp abgesichert, Cookie-Ordner 0700.
- Nicht geändert: Sidecar eines fehlgeschlagenen Videos mit gleichem Namen wird mit abgelegt; abgekürzte yt-dlp-Optionen. M6 fertig.

### M7a – Auto-Dedup · 67f61ec
- Migration 0012, Einstellungen im Download-Abschnitt, Einträge aus yt_items (≤ 12 h) oder `--flat-playlist`, Vorfilter (Dauer/Trigramme/Uploader), LLM nur für Kandidaten, Duplikat → Archive + Event + SCN, Seite "Auto-Dedup" mit "trotzdem herunterladen".
- Akzeptanz (Dedup) ✓ per Tests gegen Fakes; echter LLM-Call nicht prüfbar. Vorfilter echt: 152 synthetische Re-Uploads 100 % gefunden, 5 % mit Zusatzkandidat (andere Staffel), 0 LLM-Anfragen bei 2.019 Fremdvideos.
- **Fail-open** bei LLM-Fehler (lieber doppelt laden). Offen: yt_items-Quelle übersieht Einträge seit dem letzten Sync. 9 DECISIONS-Einträge.

### M7b – Thumbnail-Export · 8ed4746
- Migration 0013 (`playlist_thumbexport`, `thumbexport_items`), Export in Originalauflösung (≤ 1280 px) als png/jpg lokal/WebDAV ohne Überschreiben, Job `thumbexport.playlist` automatisch/manuell, Rescan, Event, Matrix-Spalte.
- Akzeptanz: Export → Sidecar in der Bibliothek ✓ (Browser mit Kopie von Kids im Scratchpad); Dedup-Kriterien per Tests ✓; echter LLM/Nextcloud-WebDAV nicht prüfbar. M7 fertig.
- Kontrolle Orchestrator: keine neuen Dateien in /home/mike/Nextcloud seit Laufbeginn.

### M7 Review · 87b79b0
- Behoben: **Re-Uploads seit dem letzten API-Sync wurden nicht geprüft** (jetzt flat-playlist je Job, yt_items nur Ergänzung/Fallback), LLM-Antwort-Validierung (fehlerhaft → fail-open), Prompt-Injection-Härtung, LLM-Wiederverwendung an Kandidaten gebunden, Override entfernt ID immer, Thumb-Export: alle Sidecar-Formate zählen, Pfade im Ziel, Part-Reste lokal.
- Nicht geändert: CJK-Trigramme pro Zeichen, BOM bei entfernter erster Archive-Zeile, Label "1 Duplikate". M7 fertig.

### M8a – Zugänge & Betrieb · 1a11df2
- Verwaltung → Zugang (Klartext-Passwort, eindeutig, Rollen, Playlist-Auswahl, Selbstschutz), Migration 0014 `account_playlists`, Gast-Bibliothek (Standard aus), signierte Links ans aktuelle Passwort gebunden, Job-Log-Rotation (Waisen + 1 GB Gesamtgrenze).
- Routen-Test über alle 81 Routen (schlägt bei neuer Route ohne Regel fehl); gefundene Lücke (Dedup-Event im Verlauf fremder Playlist) behoben. Kinder-Kriterium ✓ (Test + Browser).
- Offen: Viewer auf /admin bekommt schlichten 403-Text. TestCancel-Testrace erneut behoben (10/10 grün). 10 DECISIONS-Einträge.

### M8b – Mobil & iOS-Wiedergabe · 867e51d
- HLS (VOD-Playlist aus ffprobe-Dauer, 6-s-TS-Segmente, ein fortlaufender ffmpeg je Zuschauer, Signatur für Playlist+Segmente) für iOS/Chrome/Android; Firefox behält Live-Leiste. iOS-"Automatisch": nur MP4/M4V/MOV direkt. Touch-Vorschau, 44-px-Tap-Flächen, Doppeltipp ±10 s.
- Geprüft: HLS per ffprobe/ffmpeg gegen laufenden Server (36 Segmente lückenlos), Chrome iPhone-Emulation + Android-Emulator; Lighthouse mobil A11y 100, BP 100, SEO 91, LCP 2,2 s, CLS 0.
- Nicht prüfbar: echtes iPhone/iOS-Safari. M8 fertig. 9 DECISIONS-Einträge.

### M8 Review · dac1ebe
- 8 behoben: HLS-Signatur erneuerte sich selbst (geteilte Links liefen nie ab), Segment-Timeout 30 s/504, Cleanup-Race, Shutdown wartet auf Encoder, SSE-Ping verhinderte Cookie-Erneuerung, Routen-Test um Gast + HLS ergänzt (82 Routen), Fehlerdetails nur für Admins, Enter nach Touch/Passwort mit Leerzeichen.
- Nicht geändert: vorauslaufende HLS-Segmente bleiben bis Session-Ende (≤ ~0,5 GB/Zuschauer bei 2 h 720p); beliebig viele HLS-Sessions je Client (Encoder-Limit greift). M8 fertig.


### M4 · eigener SCN-Client → goext/scn · 9d3cc5a
- SCN-Versand direkt über `goext/scn` (`connections.SendSCN`), Feld „Server-URL“ entfernt, Migration 0015 löscht `server_url` aus bestehenden Verbindungen.
- Tests faken den Versand über `connections.Config.SCNSender` (`connections/scntest`); `notify.send` wiederholt Server-/Netzfehler, nicht falschen Key/Kontingent/400.

### Tests · Netz-Schutz & flaky TestAdminLog · f568079
- Ursache: Events derselben Millisekunde wurden nach zufälliger ID sortiert (~30 Inserts/ms); jetzt `created_at DESC, rowid DESC` (Einfügereihenfolge, nutzt die vorhandenen Indizes). Hintergrundjobs laufen in API-Tests nicht (`StartBackground` wird nie aufgerufen).
- Schutz: `internal/nonet` (`nonet.Main` in jedem TestMain, Meta-Test erzwingt das) lässt nur Loopback durch: DefaultTransport, Resolver, `GIT_ALLOW_PROTOCOL=file` und Proxy-Variablen für Subprozesse; strace über `make test`: nur 127.0.0.1.

### M5 · Sperre bei vielen Entfernungen entfernt · 697f38e
- Fehlerfreie API-Antwort gilt (Schwelle, Freigabe-Button, Job-Parameter weg); Fehler, Antwort ohne `items` und leere Liste bei bekanntem Stand übernehmen weiter nichts.

### M2 · Cache per SHA-256 der Videodatei · 45b569a, 016eb86
- `videos.file_hash` (+ Größe/mtime), Hash-Phase vor Probe/Thumbs/Previews und für Transcode-Kandidaten; `cache_entries` an der Prüfsumme (Migration 0016 leert, einmaliger Abgleich entfernt das alte Layout), migrate-cache hasht selbst und speichert.
- Echt geprüft (Kids, Kill la Kill Parody Shorts): 69 Dateien / 625 MB mit 520–560 MB/s (warmer Page-Cache); Hover, Timeline, gecachter Transcode, HLS, Cache-Seite hell/dunkel ohne Konsolenfehler. Der restliche lokale Cache ist leer, bis „Erzeugen“ läuft.

### M2 · Thumbnail-Quelle in der Cache-Variante · 8e7edcb
- Variante `s-<quelle>`/`m-<quelle>` aus `videos.thumb_sig` (`f` oder `<endung>-<größe>-<mtime ms>`, Migration 0017): geändertes Sidecar → neues Thumbnail ohne „Neu erzeugen“, alte Einträge verwaist; Kopien mit verschiedenen Sidecars eigene Thumbnails; Export → Scan → Thumbnail aus dem Sidecar → genau ein weiterer Export-Lauf ohne Kandidaten.
- Echt geprüft (DB-Kopie, Kids/Kill la Kill): Start-Abgleich löschte 138 alte `-s/-m.webp`, 69 Videos neu erzeugt (59 aus Sidecar), Bibliothek 56/56 Karten mit `srcset`, Watch-Poster und Status „aus Sidecar“, keine Konsolenfehler.
