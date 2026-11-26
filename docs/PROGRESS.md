# Fortschritt (autonomer Lauf M0–M8)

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
- **Abweichung:** eigenes `services/scnapi` statt `goext/scn` (feste URL in goext) → goext-Wunsch: Base-URL/Client konfigurierbar.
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
- Behoben: **Schutz gegen Massen-Entfernung** (≥ 5 und > 50 % weg → Abbruch, Button "Trotzdem übernehmen"), erster Sync ohne lesbaren TVC-Ordner schlägt fehl, Suche/Beschreibungen respektieren deaktivierte Library, "ausstehend" erst nach erstem Sync, "Neu"-Filter, `TZ=Europe/Berlin` als Dockerfile-Default.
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

