# M2 – Jobs & Medien

**Status:** offen · **Abhängigkeiten:** M1

## Ziel

Ein persistentes, einsehbares Job-System und alle ffmpeg-Funktionen: Thumbnails, Hover-Previews, Timeline,
Live-Transcode und Transcode-Cache. Der alte Cache wird übernommen statt neu erzeugt.
Danach kann youtube-dl-viewer abgeschaltet werden.

## Aufgaben

### Job-System (`services/jobs`)
- [ ] Migration: `jobs`, `schedules`, `cache_entries`
- [ ] Queue mit Worker-Pools je Typ (Parallelität aus `settings`), Dedupe über `key`, Prioritäten
      (Request-ausgelöst vor Cron)
- [ ] Zustände: wartend, läuft, ok, fehler, abgebrochen; nach Neustart Aufräumen
- [ ] Log je Job als Datei, Fortschritt gedrosselt in DB, Abbrechen über Context (Prozess-Gruppe killen)
- [ ] Scheduler mit Cron-Ausdrücken (z. B. robfig/cron-Parser); Scan aus M1 auf Job umstellen
- [ ] Prozess-Runner für ffmpeg/ffprobe mit Context, Working-Dir, `-progress pipe:1` (siehe Frage zu goext/cmdext in PLAN §8)
- [ ] SSE-Endpoint `/api/events` (Job-Änderungen), Jobs-Pill in der Top-Bar
- [ ] Verwaltung → Jobs: Filter nach Typ/Zeitraum, Tabelle (Fragment, live), Log-Viewer mit Live-Tail,
      Abbrechen/Wiederholen, alte Jobs nach N Tagen löschen

### Medien (`services/media`)
- [ ] ffprobe: Dauer, Codecs, Auflösung → `videos` (für "braucht Transcode?" und Seeking)
- [ ] Thumbnails: s/m als WebP per ffmpeg aus Sidecar-Bild oder Frame bei ~10 %
- [ ] Previews: 8–32 Frames (alte Formel) → ein JPEG-Sprite + Metadaten (Frames, Raster, Zeitstempel)
- [ ] Hover-Preview im Grid (Mausposition wählt Frame + Scrub-Balken; mobil: horizontales Wischen auf dem Thumbnail)
- [ ] Ansicht "Timeline" in der Bibliothek und Tab "Timeline" auf der Watch-Seite (Klick springt an die Stelle)
- [ ] Live-Transcode: H.264/AAC fMP4 nach stdout → HTTP, Neustart mit `?t=` beim Seeken, Player-Steuerung mit
      echter Gesamtdauer; Prozess endet bei Client-Abbruch
- [ ] Transcode-Cache: pro Playlist "vorab transcodieren", Größenlimit + LRU
- [ ] Automatische Modusauswahl: Datei direkt, wenn der Browser den Codec kann, sonst Transcode
- [ ] Cron: fehlende Thumbnails → Previews → Transcodes, pro Playlist abschaltbar

### Cache-Verwaltung
- [ ] Verwaltung → Cache: Kennzahlen + Tabelle pro Playlist **nur aus der DB** (Abdeckung, Größe, Fehler);
      Aktionen "Fehlende erzeugen", "Verwaiste löschen", "Index abgleichen"
- [ ] Video-Detail (Tab "Datei"): Cache-Status je Art, "neu erzeugen"

### Legacy-Cache-Migration
- [ ] `yotto migrate-cache --legacy-runconf … --legacy-cache … [--dry-run]` (Format in `docs/reference/youtube-dl-viewer.md`)
- [ ] Hash-Berechnung mit echten Dateien aus `/media/youtube-dl-viewer-cache` gegenprüfen (Stichprobe)
- [ ] `prev_*.dat` → Sprite, `thumb_*.dat` → WebP s/m (Magic-Bytes), `stream_*.webm` → Transcode-Cache
- [ ] Bericht: zugeordnet / ohne Video / fehlerhaft

## Akzeptanzkriterien

- Hover-Preview braucht genau einen Bild-Request pro Video.
- Die Cache-Seite lädt in < 200 ms, unabhängig von der Cache-Größe.
- Ein mkv mit H.264 startet im Transcode-Modus in < 3 s und lässt sich an beliebige Stellen spulen.
- Die Migration auf einer Kopie des Produktiv-Caches ordnet ≥ 95 % der Dateien zu.
- Jobs überleben einen Neustart nachvollziehbar (Historie bleibt, Laufende werden als abgebrochen markiert).
