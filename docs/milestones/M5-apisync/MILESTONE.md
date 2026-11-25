# M5 – Playlist-API-Sync (TVC)

**Status:** offen · **Abhängigkeiten:** M4

## Ziel

yotto ersetzt `tvc-youtube-playlists`: Playlists werden per YouTube Data API abgeglichen, die volle Historie liegt
in der DB, Löschungen lösen genau wie bisher eine SCN aus, und die TVC-JSONs werden weiter (byte-kompatibel)
in die Nextcloud geschrieben. Die UI zeigt gelöschte und ausstehende Videos, die Reihenfolge folgt YouTube.

## Aufgaben

### Sync
- [ ] Migration: `playlist_apisync`, `yt_items`, `yt_item_titles`
- [ ] `services/youtube`: `playlistItems.list` (part=snippet, 50 pro Seite, paginiert), optional `videos.list` für Dauer
      (für Dedup-Vorfilter in M7), Quota-Zähler pro Tag
- [ ] Diff gegen DB: neu, entfernt (ID weg), unavailable (Titel → "Deleted video"/"Private video"), Titeländerung, Positionswechsel
- [ ] SCN nur für "wirklich entfernt" (exakt die Regel aus dem Skript, keine Wiederholung bei bereits markierten)
- [ ] Events: neues Video in Playlist, als gelöscht markiert, Titel geändert, TVC aktualisiert
- [ ] Zeitplan je Playlist (Default täglich 23:30), Dry-Run beachten

### Reihenfolge aus YouTube
- [ ] "Playlist-Reihenfolge" nutzt die API-Position; Videos ohne API-Eintrag (z. B. kuratierte `.info.toml`-Videos)
      nach "zuerst gesehen"
- [ ] Order-Export (M3) schreibt in dieser Reihenfolge; neue Einträge im bisherigen Zeilenformat

### TVC-Export
- [ ] Writer erzeugt exakt das Python-`pretty_format` (siehe `docs/reference/scripts.md`); Golden-Test gegen echte Dateien
- [ ] Nur bei Änderung: neue Datei `YYYY_MM_DD_HH_MM.json` per WebDAV in den konfigurierten Ordner
- [ ] Vergleich gegen die letzte Datei im Ordner (wie bisher) **und** gegen DB-Stand

### Historien-Import
- [ ] `cmd/scripts/import-tvc <ordner> --playlist <id> --db …`: alle historischen JSONs chronologisch einspielen →
      `yt_items` (first_seen/removed_at) und `yt_item_titles` ab 2015; idempotent

### UI
- [ ] Karten-Badges: "gelöscht", "ausstehend" (Platzhalter-Karte ohne Datei), "neu"; Filter-Status entsprechend erweitern
- [ ] Footer: Anzahl "auf YT gelöscht", letzter Sync
- [ ] Watch-Seite Tab "Verlauf": Titelhistorie, hinzugefügt/entfernt, gesendete Benachrichtigungen (aus `events`)
- [ ] Playlists ohne lokale Bibliothek (nur API-Sync) trotzdem ansehbar (Liste mit YouTube-Links)

## Akzeptanzkriterien

- Für yt_favorites erzeugt der Export bei unveränderter Playlist keine neue Datei; bei Änderung eine Datei, die
  das alte Skript identisch erzeugt hätte.
- Nach dem Import der Historie zeigt ein Video mit bekannter Umbenennung die alten Titel mit Datum.
- Eine im Test entfernte Video-ID erzeugt genau eine SCN.
