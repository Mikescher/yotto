# M2 – Jobs & Medien

**Status:** in Arbeit · **Abhängigkeiten:** M1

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
- [ ] Verwaltung → Cache: Kennzahlen + Tabelle pro Playlist **nur aus der DB** (Abdeckung, Größe, Fehler);
      Aktionen "Fehlende erzeugen", "Verwaiste löschen", "Index abgleichen"
- [ ] Watch-Seite (Tab "Datei & Metadaten"): Cache-Status je Art, "neu erzeugen"

### Legacy-Cache-Migration
- [ ] `cmd/scripts/migrate-cache --legacy-runconf … --legacy-cache … --db … [--dry-run]` (Format in `docs/reference/youtube-dl-viewer.md`)
- [ ] Hash-Berechnung mit echten Dateien aus `/media/youtube-dl-viewer-cache` gegenprüfen (Stichprobe)
- [ ] `prev_*.dat` → Sprite, `thumb_*.dat` → WebP s/m (Magic-Bytes), `stream_*.webm` → Transcode-Cache, Variante `legacy` (verschieben, gleiche Platte)
- [ ] Bericht: zugeordnet / ohne Video / fehlerhaft

## Akzeptanzkriterien

- Hover-Preview braucht genau einen Bild-Request pro Video.
- Übersicht und Cache-Seite laden in < 200 ms, unabhängig von der Cache-Größe.
- Ein mkv mit H.264 startet im Transcode-Modus in < 3 s und lässt sich an beliebige Stellen spulen.
- Die Migration auf einer Kopie des Produktiv-Caches ordnet ≥ 95 % der Dateien zu.
- Jobs überleben einen Neustart nachvollziehbar (Historie bleibt, Laufende werden als abgebrochen markiert).
