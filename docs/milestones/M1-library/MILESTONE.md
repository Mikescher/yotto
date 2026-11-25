# M1 – Bibliothek & Wiedergabe

**Status:** in Arbeit · **Abhängigkeiten:** M0

## Ziel

Playlists mit Library-Modul anlegen, Ordner scannen und die Videos in allen Ansichten durchsuchen und abspielen
(direkte Modi, ohne ffmpeg). Die bestehende Konfiguration lässt sich aus der runconf importieren.
UI-Vorlage: `docs/prototype/yotto-ui.html`.

## Aufgaben

### Playlists
- [x] Migration: `playlists`, `playlist_library`, `videos`
- [x] Verwaltung → Playlists: Liste + Detailformular mit Modul-Abschnitten (nur Library aktiv, andere als "bald")
- [x] Gruppen (z. B. "Coldmirror", "AvA", "Playlists") und manuelle Reihenfolge
- [x] Library-Einstellungen: Ordner, Default-Ansicht, Default-Sortierung, Default-Wiedergabemodus, Titel aus Dateiname,
      Rekursionstiefe, Dateifilter

### Scanner (`services/library`)
- [x] Inkrementell: nur Dateien mit geänderter size/mtime neu parsen; verschwundene Dateien → `missing_since`
- [x] Video-Extensions wie bisher + `m4v`, `mov`; Teil-Downloads (`.part`, `.temp`, `.fNNN.<ext>`) ignorieren
- [x] Sidecars: `.info.json` (nur benötigte Felder in DB, Rohdatei bleibt auf Platte), `.info.toml` (überschreibt),
      `.description`, Thumbnail (`jpg/jpeg/webp/png`)
- [x] Titelregeln wie youtube-dl-viewer (siehe reference), Fehler in einer Sidecar-Datei betreffen nur dieses Video
- [x] Scan beim Start (im Hintergrund, UI sofort aus DB), periodisch und manuell; einfacher Goroutine-Trigger
      (das Job-System kommt in M2)

### Bibliothek-UI
- [x] Top-Bar: Playlist-Dropdown (gruppiert, durchsuchbar, Anzahl + Status-Punkt), Suche ("Suche"), Icon-Buttons mit Dropdown
      für Ansicht, Sortierung, Breite, Filter, Wiedergabemodus; keine Seitenleiste
- [x] Ansichten: Grid, Grid klein, Grid groß, Detailliert, Kompakt (Tabelle); Breite schmal/normal/breit/voll
      (Timeline kommt mit den Previews in M2)
- [x] Sortierung: Datum ↑↓, Titel, Dauer, Uploader, Dateiname, Zufall (mit Seed); "Playlist-Reihenfolge" folgt in M3
- [x] Filter-Popover: Status (vorerst "Neu"; gelöscht/ausstehend kommen in M5), Dauer, Upload-Jahr von–bis, Uploader
- [x] Aktive Filter + Suchbegriff als Chips mit × über der Liste, "Alle zurücksetzen"
- [x] Clientseitiges Sortieren/Filtern/Suchen über `data-*` an den Karten; Präferenzen pro Playlist in localStorage,
      teilbar über URL-Query
- [x] Globale Suche über alle Playlists (Server, SQLite LIKE bzw. FTS5)
- [x] Footer: Playlist, Anzahl (gefiltert/gesamt), Größe, letzter Scan
- [x] Thumbnails vorerst direkt aus der Sidecar-Datei (skalierte Varianten kommen in M2), `loading="lazy"`
- [x] Mobil: Top-Bar zweizeilig, Popover als Bottom-Sheet, 2-spaltiges Grid

### Wiedergabe
- [ ] Wiedergabemodus je Playlist (Default) + Umschalter in der Top-Bar; Modi: Automatisch, Datei (seekable via
      `ginext.Seekable`), Download, VLC-Stream (`vlc://` + signierte URL), YouTube
- [ ] Externe Modi (Download, VLC, YouTube): Klick auf ein Video öffnet direkt das Ziel; ⓘ-Button an Karte/Zeile führt
      zur Detailseite
- [ ] Signierte Medien-URLs (HMAC + Ablauf) für `/media/...`
- [ ] `/watch/<videoID>`: Player, Titel/Meta, dezente Icon-Buttons (Modus, Download, YouTube), Tabs Beschreibung /
      Datei & Metadaten (Timeline in M2, Verlauf in M5), "Weiter in <Playlist>"
- [ ] Tastatur: Leertaste, ←/→, F, Esc

### Legacy-Import
- [x] `cmd/scripts/import-runconf <datei>`: legt Playlists + Library-Modul an (name → Gruppe/Name an `/` getrennt,
      path, display, order, videomode, use_filename_as_title, width)

## Akzeptanzkriterien

- Import der Produktiv-runconf erzeugt alle 24 Playlists mit passenden Einstellungen.
- Favorites (~945 Videos) lädt nach dem ersten Scan in < 300 ms Serverzeit (sichtbar im Footer); ein Rescan ohne
  Änderungen dauert Sekunden, nicht Minuten.
- Anime/Kids zeigen die Titel aus `.info.toml`.
- Seeking in einer 5-GB-mkv funktioniert (Range > 2 GB).
- Bibliothek ist am Handy bedienbar.
