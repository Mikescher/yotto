# M5 – Playlist-API-Sync (TVC)

**Status:** offen · **Abhängigkeiten:** M4

## Ziel

yotto ersetzt `tvc-youtube-playlists`: Playlists werden per YouTube Data API abgeglichen, die volle Historie liegt
in der DB, Löschungen lösen genau wie bisher eine SCN aus, und die TVC-JSONs werden weiter (byte-kompatibel)
in die Nextcloud geschrieben. Die UI zeigt gelöschte und ausstehende Videos.

## Aufgaben

### Sync
- [ ] Migration: `playlist_apisync`, `yt_items`, `yt_item_titles`
- [ ] `services/youtube`: `playlistItems.list` (part=snippet, 50 pro Seite, paginiert), Quota-Zähler pro Tag
- [ ] Diff gegen DB: neu, entfernt (ID weg), unavailable (Titel → "Deleted video"/"Private video"), Titeländerung, Positionswechsel
- [ ] SCN nur für "wirklich entfernt" (exakt die Regel aus dem Skript, keine Wiederholung bei bereits markierten)
- [ ] Zeitplan je Playlist (Default täglich 23:30), Dry-Run-Schalter

### TVC-Export
- [ ] Writer erzeugt exakt das Python-`pretty_format` (siehe `docs/reference/scripts.md`); Golden-Test gegen echte Dateien
- [ ] Nur bei Änderung: neue Datei `YYYY_MM_DD_HH_MM.json` per WebDAV in den konfigurierten Ordner
- [ ] Vergleich gegen die letzte Datei im Ordner (wie bisher) **und** gegen DB-Stand

### Historien-Import
- [ ] `yotto import-legacy tvc <ordner> --playlist <id>`: alle historischen JSONs chronologisch einspielen →
      `yt_items` (first_seen/removed_at) und `yt_item_titles` ab 2015

### UI
- [ ] Karten-Badges: "auf YT gelöscht", "ausstehend" (Platzhalter-Karte ohne Datei), "neu"
- [ ] Filter in der Playlist-Ansicht + Sammelansicht "Auf YouTube gelöscht" über alle Playlists
- [ ] Watch-Seite Tab "Verlauf": Titelhistorie, hinzugefügt/entfernt, gesendete Benachrichtigungen
- [ ] Playlists ohne lokale Bibliothek (nur API-Sync) trotzdem ansehbar (Liste mit YouTube-Links)

## Akzeptanzkriterien

- Für yt_favorites erzeugt der Export bei unveränderter Playlist keine neue Datei; bei Änderung eine Datei, die
  das alte Skript identisch erzeugt hätte.
- Nach dem Import der Historie zeigt ein Video mit bekannter Umbenennung die alten Titel mit Datum.
- Eine im Test entfernte Video-ID erzeugt genau eine SCN.
