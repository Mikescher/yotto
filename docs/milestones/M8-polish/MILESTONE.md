# M8 – Zugänge, Mobil & Betrieb

**Status:** fertig · **Abhängigkeiten:** M1–M7 (kann teilweise vorgezogen werden)

## Ziel

Mehrere Zugänge mit Playlist-Einschränkung, die Bibliothek fühlt sich am Handy nativ an, und der Betrieb ist ohne
Shell auf dem Server möglich.

## Aufgaben

### Zugänge
- [x] Verwaltung → Zugang: Accounts anlegen, Passwort anzeigen/ändern (Klartext), Rolle, erlaubte Playlists
- [x] Eindeutigkeit der Passwörter erzwingen; Login ordnet über das Passwort zu
- [x] Optional: Bibliothek ohne Login (anonymer Viewer mit eigener Playlist-Auswahl)
- [x] Alle Bibliotheks-, Such- und Medien-Endpunkte respektieren die Einschränkung (Test über alle registrierten Routen:
  `api/access_test.go`)

### Mobil
- [x] Touch: Tippen auf Thumbnail öffnet das Video (Frame-Vorschau nur bei Maus-Hover), große Tap-Flächen, Player-Gesten (Doppeltipp ±10 s)
- [x] iOS: "Automatisch" wählt Transcode für nicht abspielbare Container/Codecs, `playsinline`; Transcode als HLS
  (`/media/hls/<id>/index.m3u8`, Segmente on demand, natives Seeking)
- [x] Lighthouse-Check der Bibliothek auf Mobilgeräten (Werte in DECISIONS.md)

### Betrieb
- [x] Übersicht vervollständigen: alle Module in der Gesundheitsmatrix, Versionen (yotto, ffmpeg, yt-dlp, deno), Speicher
- [x] Log-Rotation für Job-Logs (Events im Änderungslog bleiben dauerhaft in der DB): Logs ohne Job, Gesamtgrenze
  `job_log_limit_mb`; Job-Logs (Größe, Dateien, Grenze) in der Übersicht

## Akzeptanzkriterien

- Ein "Kinder"-Zugang sieht nur Kids/Anime, auch über direkte URLs und die Suche.
- Die Bibliothek ist am iPhone ohne Zoomen bedienbar, und jedes Video lässt sich abspielen.

## Prüfung der Akzeptanzkriterien (2026-11-26)

- "Kinder"-Zugang: erfüllt – `api/access_test.go` (Akzeptanztest mit eingeschränktem Viewer, direkte URLs, Suche, signierte Links,
  Sweep über alle Routen inkl. `/media/hls/:id/:file`).
- Bibliothek am iPhone ohne Zoomen bedienbar: in Chrome mit iPhone-Emulation (390 × 844, Touch) geprüft – kein horizontales Scrollen,
  Bottom-Sheets, Tippen → Öffnen, Tap-Flächen ≥ 44 px, Lighthouse mobil Barrierefreiheit 100. Auf einem echten iPhone
  **nicht prüfbar (iOS-Gerät fehlt)**.
- Jedes Video abspielbar: HLS gegen den laufenden Server validiert (`ffprobe` auf die Playlist: H.264/AAC, Dauer 210,419 s; `ffmpeg -i
  <playlist> -c copy` lädt alle 36 Segmente lückenlos; Sprung auf Segment 30/31/12 mit passenden Zeitstempeln), in Chrome 158 (iPhone-UA,
  nativ HLS) und Chrome 157 im Android-Emulator abgespielt und gesprungen. In iOS-Safari **nicht prüfbar (iOS-Gerät fehlt)**.
