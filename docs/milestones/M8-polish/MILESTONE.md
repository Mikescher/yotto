# M8 – Zugänge, Mobil & Betrieb

**Status:** offen · **Abhängigkeiten:** M1–M7 (kann teilweise vorgezogen werden)

## Ziel

Mehrere Zugänge mit Playlist-Einschränkung, die Bibliothek fühlt sich am Handy nativ an, und der Betrieb ist ohne
Shell auf dem Server möglich.

## Aufgaben

### Zugänge
- [ ] Verwaltung → Zugang: Accounts anlegen, Passwort anzeigen/ändern (Klartext), Rolle, erlaubte Playlists
- [ ] Eindeutigkeit der Passwörter erzwingen; Login ordnet über das Passwort zu
- [ ] Optional: Bibliothek ohne Login (anonymer Viewer mit eigener Playlist-Auswahl)
- [ ] Alle Bibliotheks-, Such- und Medien-Endpunkte respektieren die Einschränkung

### Mobil
- [ ] Touch: Tippen auf Thumbnail startet die Frame-Vorschau, große Tap-Flächen, Player-Gesten (Doppeltipp ±10 s)
- [ ] iOS: "Automatisch" wählt Transcode für nicht abspielbare Container/Codecs, `playsinline`
- [ ] Lighthouse-Check der Bibliothek auf Mobilgeräten

### Betrieb
- [ ] Übersicht vervollständigen: alle Module in der Gesundheitsmatrix, Versionen (yotto, ffmpeg, yt-dlp, deno), Speicher
- [ ] Log-Rotation für Job-Logs (Events im Änderungslog bleiben dauerhaft in der DB)

## Akzeptanzkriterien

- Ein "Kinder"-Zugang sieht nur Kids/Anime, auch über direkte URLs und die Suche.
- Die Bibliothek ist am iPhone ohne Zoomen bedienbar, und jedes Video lässt sich abspielen.
