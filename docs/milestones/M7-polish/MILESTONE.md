# M7 – Zugänge, Mobil & Betrieb

**Status:** offen · **Abhängigkeiten:** M1–M6 (kann teilweise vorgezogen werden)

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
- [ ] Touch-Scrubbing auf Thumbnails, große Tap-Flächen, Player-Gesten (Doppeltipp ±10 s)
- [ ] iOS: Auto-Transcode für nicht abspielbare Container/Codecs, `playsinline`
- [ ] PWA: Manifest, Icons, Standalone-Modus (kein Offline-Modus)
- [ ] Lighthouse-Check der Bibliothek auf Mobilgeräten

### Betrieb
- [ ] Verwaltung → System: Versionen (yotto, ffmpeg, yt-dlp, deno), DB-Größe, Speicherplatz `/app`, `/app/cache`, `/app/tmp`,
      Laufzeit, Allgemeine Einstellungen (Seitentitel, Parallelität, Scan-Intervall)
- [ ] Dashboard-Kachel "Gesundheit": je Playlist und Modul letzter Erfolg / überfällig / Fehler
- [ ] Nächtliches DB-Backup (`VACUUM INTO`) lokal + optional per WebDAV, Aufbewahrung N Tage
- [ ] Log-Rotation für Job-Logs
- [ ] Optional: zuletzt gesehen / Wiedergabeposition pro Account (Resume)

## Akzeptanzkriterien

- Ein "Kinder"-Zugang sieht nur Kids/Anime, auch über direkte URLs und die Suche.
- Die Bibliothek ist am iPhone ohne Zoomen bedienbar, und jedes Video lässt sich abspielen.
