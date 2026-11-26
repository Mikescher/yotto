# M8 – Zugänge, Mobil & Betrieb

**Status:** in Arbeit (Zugänge und Betrieb fertig, Mobil offen) · **Abhängigkeiten:** M1–M7 (kann teilweise vorgezogen werden)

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
- [ ] Touch: Tippen auf Thumbnail startet die Frame-Vorschau, große Tap-Flächen, Player-Gesten (Doppeltipp ±10 s)
- [ ] iOS: "Automatisch" wählt Transcode für nicht abspielbare Container/Codecs, `playsinline`
- [ ] Lighthouse-Check der Bibliothek auf Mobilgeräten

### Betrieb
- [x] Übersicht vervollständigen: alle Module in der Gesundheitsmatrix, Versionen (yotto, ffmpeg, yt-dlp, deno), Speicher
- [x] Log-Rotation für Job-Logs (Events im Änderungslog bleiben dauerhaft in der DB): Logs ohne Job, Gesamtgrenze
  `job_log_limit_mb`; Job-Logs (Größe, Dateien, Grenze) in der Übersicht

## Akzeptanzkriterien

- Ein "Kinder"-Zugang sieht nur Kids/Anime, auch über direkte URLs und die Suche.
- Die Bibliothek ist am iPhone ohne Zoomen bedienbar, und jedes Video lässt sich abspielen.
