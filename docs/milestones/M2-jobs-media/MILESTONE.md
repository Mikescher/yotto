# M2 – Jobs & Medien

**Status:** fertig · **Abhängigkeiten:** M1

## Ziel

Ein persistentes, einsehbares Job-System mit Änderungslog und Admin-Übersicht, dazu alle ffmpeg-Funktionen: Thumbnails,
Hover-Previews, Timeline, Live-Transcode und Transcode-Cache. Der alte Cache wird übernommen statt neu erzeugt.

## Aufgaben

### Job-System (`services/jobs`)
- [x] Migration: `jobs`, `schedules`, `cache_entries`, `events`
- [x] Queue mit Worker-Pools je Typ (Parallelität aus `settings`), Dedupe über `key`, Prioritäten
      (Request-ausgelöst vor Cron)
- [x] Zustände: wartend, läuft, ok, fehler, abgebrochen; nach Neustart aufräumen
- [x] Log je Job als Datei, Fortschritt gedrosselt in DB, Abbrechen über Context (cmdext mit Prozessgruppen-Kill)
- [x] Scheduler mit Cron-Ausdrücken (z. B. robfig/cron-Parser); Scan aus M1 auf Job umstellen
- [x] SSE-Endpoint `/api/events` (Job-Änderungen), Jobs-Pill in der Top-Bar
- [x] Verwaltung → Jobs: Filter nach Typ/Zeitraum, Tabelle (Fragment, live), Log-Viewer mit Live-Tail,
      Abbrechen/Wiederholen, alte Jobs nach N Tagen löschen
- [x] Globaler Dry-Run-Schalter in den Einstellungen (wirkt ab M3 auf Order/Upload/SCN)

### Änderungslog & Übersicht
- [x] `services/events`: Event schreiben (Typ, Playlist, Video, Text, Details), Massen-Events pro Job zusammenfassen
- [x] Erste Event-Typen: neues Video gefunden, Video verschwunden, Preview/Thumbnail erzeugt, Transcode gecacht,
      Einstellung geändert, Job fehlgeschlagen
- [x] Verwaltung → Änderungslog: Filter nach Art, Playlist, Zeitraum; paginiert
- [x] Verwaltung → Übersicht (Einstieg der Verwaltung): Kennzahlen (Videos, Speicher, Jobs, Fehler 24 h, Preview-Abdeckung),
      Systeminfos (yotto/Commit, ffmpeg-, ffprobe-Version, DB-Größe, Plattenplatz `/app`, `/cache`, `/app/tmp`, Laufzeit),
      Probleme, letzte Änderungen; Gesundheitsmatrix Playlists × Module wächst mit den Modulen in M3–M7

### Medien (`services/media`)
- [x] ffprobe: Dauer, Codecs, Auflösung → `videos` (für "Automatisch"-Modus und Seeking)
- [x] Thumbnails: s/m als WebP per ffmpeg aus Sidecar-Bild oder Frame bei ~10 %
- [x] Previews: 8–32 Frames (alte Formel) → ein JPEG-Sprite + Metadaten (Frames, Raster, Zeitstempel)
- [x] Hover-Preview: Frames per Timer abspielen (~400 ms je Frame, kurze Pause am Ende, Fortschrittsbalken), wie bisher
- [x] Ansicht "Timeline" in der Bibliothek (Frame-Streifen je Video, Klick springt an die Stelle) und Tab "Timeline" auf der Watch-Seite
- [x] Transcode-Profile in den Einstellungen: H.264/AAC fMP4 (Standard, `veryfast`, CRF 23, max. 720p), VP9/Opus WebM,
      eigene ffmpeg-Argumente; Preset/CRF/Auflösung einstellbar
- [x] Live-Transcode nach stdout → HTTP, Neustart mit `?t=` beim Seeken, Player-Steuerung mit echter Gesamtdauer;
      Prozess endet bei Client-Abbruch
- [x] Transcode-Cache: pro Playlist "vorab transcodieren", Größenlimit + LRU
- [x] Modus "Automatisch": Datei direkt, wenn der Browser den Codec kann (`canPlayType` + Codec-Info aus ffprobe), sonst Transcode
- [x] Cron: fehlende Thumbnails → Previews → Transcodes, pro Playlist abschaltbar
      (`media.generate_all` → `media.playlist` → `media.transcode`, Schalter „Vorab erzeugen“ je Playlist)

### Cache-Verwaltung
- [x] Verwaltung → Cache: Kennzahlen + Tabelle pro Playlist **nur aus der DB** (Abdeckung, Größe, Fehler);
      Aktionen "Fehlende erzeugen", "Verwaiste löschen", "Index abgleichen"
      (Snapshot mit Hintergrund-Neuberechnung, Wartungsjobs `maintenance.cache_reconcile` / `maintenance.cache_orphans`)
- [x] Watch-Seite (Tab "Datei & Metadaten"): Cache-Status je Art, "neu erzeugen"
- [x] Cache-Dateien über die SHA-256 der Videodatei (`videos.file_hash`, Hash-Phase in `media.playlist`/`media.video`):
      unabhängig von Pfad/Umbenennen, geteilt zwischen Playlists, alte Einträge verwaisen bei neuem Inhalt

### Legacy-Cache-Migration
- [x] `cmd/scripts/migrate-cache --legacy-runconf … --legacy-cache … --db … [--cache …] [--path-map ALT=NEU] [--dry-run]` (Format in `docs/reference/youtube-dl-viewer.md`)
- [ ] Hash-Berechnung mit echten Dateien aus `/media/youtube-dl-viewer-cache` gegenprüfen (Stichprobe) – **nicht prüfbar** ohne den
      Produktiv-Cache, verschoben nach M9; abgesichert durch Tests mit Hashes aus `sha256sum` (Pfad-Join, Umlaute NFC/NFD, ungültiges UTF-8)
- [x] `prev_*.dat` → Sprite, `thumb_*.dat` → WebP s/m (Magic-Bytes), `stream_*.webm` → Transcode-Cache, Variante `legacy` (verschieben, gleiche Platte; bei EXDEV kopieren)
- [x] Bericht: zugeordnet / ohne Video / fehlerhaft

## Akzeptanzkriterien

- [x] Hover-Preview braucht genau einen Bild-Request pro Video. (Browser: Hover über 3,5 s → ein Request `/media/preview/<id>?v=…`)
- [x] Übersicht und Cache-Seite laden in < 200 ms, unabhängig von der Cache-Größe. (Lokal: Übersicht 18–27 ms, Cache-Seite 6–11 ms;
      Test mit 20.000 Videos / 62.000 Einträgen: Cache-Seite 1,5 ms aus dem Snapshot, erste Berechnung ≈ 230 ms, Übersicht 77–160 ms; nach Review mit Indizes aus 0006: SQL der Übersicht ≈ 90 ms bei 20.570 Videos / 61.710 Einträgen, Ordner- und Plattenprüfung warten höchstens 100 ms)
- [x] Ein mkv mit H.264 startet im Transcode-Modus in < 3 s und lässt sich an beliebige Stellen spulen. (Echte 1080p-H.264-mkv:
      erste 200 KB fMP4 nach 0,65 s, Sprung auf 250 s spielt nach 0,75 s)
- [ ] Die Migration auf einer Kopie des Produktiv-Caches ordnet ≥ 95 % der Dateien zu. – **nicht prüfbar** (kein Produktiv-Cache lokal),
      prüfen in M9; synthetischer Cache aus 8 echten Videos: 18 von 19 Dateien zugeordnet (die 19. ist absichtlich ohne Video), Lauf idempotent
- [x] Jobs überleben einen Neustart nachvollziehbar (Historie bleibt, Laufende werden als abgebrochen markiert). (Server mit laufendem
      Job per SIGKILL beendet → nach dem Start „abgebrochen: Server neu gestartet“, Historie vollständig; Test `TestRestartRecovery`)
