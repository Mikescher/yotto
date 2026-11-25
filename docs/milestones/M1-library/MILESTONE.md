# M1 – Bibliothek & Wiedergabe

**Status:** offen · **Abhängigkeiten:** M0

## Ziel

Playlists mit Library-Modul anlegen, Ordner scannen und die Videos in allen Ansichten durchsuchen und abspielen
(direkte Modi, ohne ffmpeg). Die bestehende Konfiguration lässt sich aus der runconf importieren.

## Aufgaben

### Playlists
- [ ] Migration: `playlists`, `playlist_library`, `videos`
- [ ] Verwaltung → Playlists: Liste + Detailformular mit Modul-Abschnitten (nur Library aktiv, andere als "bald")
- [ ] Gruppen (z. B. "Coldmirror", "AvA", "Playlists") und manuelle Reihenfolge in der Rail
- [ ] Library-Einstellungen: Ordner, Default-Ansicht, Default-Sortierung, Default-Wiedergabemodus, erlaubte Modi,
      Titel aus Dateiname, Rekursionstiefe, Dateifilter

### Scanner (`services/library`)
- [ ] Inkrementell: nur Dateien mit geänderter size/mtime neu parsen; verschwundene Dateien → `missing_since`
- [ ] Video-Extensions wie bisher + `m4v`, `mov`; Teil-Downloads (`.part`, `.temp`, `.fNNN.<ext>`) ignorieren
- [ ] Sidecars: `.info.json` (nur benötigte Felder in DB, Rohdatei bleibt auf Platte), `.info.toml` (überschreibt),
      `.description`, Thumbnail (`jpg/jpeg/webp/png`), Untertitel `<base>.<lang>.vtt`, Kapitel aus info.json
- [ ] Titelregeln wie youtube-dl-viewer (siehe reference), Fehler in einer Sidecar-Datei betreffen nur dieses Video
- [ ] Scan beim Start (im Hintergrund, UI sofort aus DB), periodisch und manuell; einfacher Goroutine-Trigger
      (das richtige Job-System kommt in M2)

### Bibliothek-UI
- [ ] Rail mit Playlists (Anzahl, Status-Punkt), mobil als Drawer
- [ ] Ansichten: Grid, Grid klein, Detailliert, Kompakt (Tabelle); Breite klein/normal/groß
- [ ] Sortierung: Datum ↑↓, Titel, Dauer, Uploader, Aufrufe, Dateiname ↑↓, Zufall (mit Seed); "Playlist-Reihenfolge" folgt in M3
- [ ] Clientseitiges Sortieren/Filtern/Suchen über `data-*` an den Karten; Präferenzen pro Playlist in localStorage
- [ ] Globale Suche über alle Playlists (Server, SQLite LIKE bzw. FTS5)
- [ ] Thumbnails vorerst direkt aus der Sidecar-Datei (skalierte Varianten kommen in M2), `loading="lazy"`

### Watch-Seite
- [ ] `/watch/<videoID>`: Player, Modus-Umschalter, Titel/Meta, Tabs Beschreibung / Datei & Metadaten
      (Verlauf kommt in M5, Timeline in M2), "Weiter in <Playlist>"
- [ ] Modi: Datei (seekable via `ginext.Seekable`), Download, VLC-Stream (`vlc://` + signierte URL), YouTube-Link
- [ ] Signierte Medien-URLs (HMAC + Ablauf) für `/media/...`
- [ ] Untertitel als `<track>`, Kapitel-Marker im Fortschrittsbalken
- [ ] Tastatur: Leertaste, ←/→, F, Esc

### Legacy-Import
- [ ] `yotto import-legacy runconf <datei>`: legt Playlists + Library-Modul an (name → Gruppe/Name an `/` getrennt,
      path, display, order, videomode, videomode_disabled, use_filename_as_title, width)

## Akzeptanzkriterien

- Import der Produktiv-runconf erzeugt alle 23 Playlists mit passenden Einstellungen.
- Favorites (~945 Videos) lädt nach dem ersten Scan in < 300 ms Serverzeit; ein Rescan ohne Änderungen dauert Sekunden, nicht Minuten.
- Anime/Kids zeigen die Titel aus `.info.toml`.
- Seeking in einer 5-GB-mkv funktioniert (Range > 2 GB).
- Bibliothek ist am Handy bedienbar (Drawer, 2-spaltiges Grid, Player in voller Breite).
