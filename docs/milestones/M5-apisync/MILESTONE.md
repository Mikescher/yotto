# M5 – Playlist-API-Sync (TVC)

**Status:** fertig · **Abhängigkeiten:** M4

## Ziel

yotto ersetzt `tvc-youtube-playlists`: Playlists werden per YouTube Data API abgeglichen, die volle Historie liegt
in der DB, Löschungen lösen genau wie bisher eine SCN aus, und die TVC-JSONs werden weiter (byte-kompatibel)
in die Nextcloud geschrieben. Die UI zeigt gelöschte und ausstehende Videos, die Reihenfolge folgt YouTube.

## Aufgaben

### Sync
- [x] Migration: `playlist_apisync`, `yt_items`, `yt_item_titles`
- [x] `services/youtube`: `playlistItems.list` (part=snippet, 50 pro Seite, paginiert), optional `videos.list` für Dauer
      (für Dedup-Vorfilter in M7), Quota-Zähler pro Tag
- [x] Diff gegen DB: neu, entfernt (ID weg), unavailable (Titel → "Deleted video"/"Private video"), Titeländerung, Positionswechsel
- [x] SCN nur für "wirklich entfernt" (exakt die Regel aus dem Skript, keine Wiederholung bei bereits markierten)
- [x] Events: neues Video in Playlist, als gelöscht markiert, Titel geändert, TVC aktualisiert
- [x] Zeitplan je Playlist (Default täglich 23:30), Dry-Run beachten
- [x] Fehlerfreie API-Antwort gilt; API-/Paginierungsfehler, Antwort ohne `items` und leere Liste bei bekanntem Stand → Abbruch ohne Speichern/SCN

- [x] Option „Gegenprüfen“: verschwundene Videos per `videos.list` prüfen, von Hand entfernte nicht melden
- [x] Watch Later und private Playlists über die Verbindung „YouTube-Konto“ (`services/yttv`, Code-Login);
      `videos.list` läuft weiter über den API-Key

### Reihenfolge aus YouTube
- [x] "Playlist-Reihenfolge" nutzt die API-Position; Videos ohne API-Eintrag (z. B. kuratierte `.info.toml`-Videos)
      nach "zuerst gesehen"
- [x] Order-Export (M3) schreibt in dieser Reihenfolge; neue Einträge im bisherigen Zeilenformat

### TVC-Export
- [x] Writer erzeugt exakt das Python-`pretty_format` (siehe `docs/reference/scripts.md`); Golden-Test gegen echte Dateien
- [x] Nur bei Änderung: neue Datei `YYYY_MM_DD_HH_MM.json` per WebDAV in den konfigurierten Ordner
- [x] Vergleich gegen die letzte Datei im Ordner (wie bisher) **und** gegen DB-Stand

### Historien-Import
- [x] `cmd/scripts/import-tvc <ordner> --playlist <id> --db …`: alle historischen JSONs chronologisch einspielen →
      `yt_items` (first_seen/removed_at) und `yt_item_titles` ab 2015; idempotent

### UI
- [x] Karten-Badges: "gelöscht", "ausstehend" (Platzhalter-Karte ohne Datei), "neu"; Filter-Status entsprechend erweitern
- [x] Footer: Anzahl "auf YT gelöscht", letzter Sync
- [x] Watch-Seite Tab "Verlauf": Titelhistorie, hinzugefügt/entfernt, gesendete Benachrichtigungen (aus `events`)
- [x] Playlists ohne lokale Bibliothek (nur API-Sync) trotzdem ansehbar (Liste mit YouTube-Links)

## Akzeptanzkriterien

- Für yt_favorites erzeugt der Export bei unveränderter Playlist keine neue Datei; bei Änderung eine Datei, die
  das alte Skript identisch erzeugt hätte.
  *Geprüft mit Fake-API/-WebDAV und echten TVC-Dateien (Golden-Tests, `TestUnchangedPlaylistWritesNoFile`,
  `TestChangeWritesLegacyFile`); ein Lauf gegen die echte YouTube-API steht aus (Umstieg, M9).*
- Nach dem Import der Historie zeigt ein Video mit bekannter Umbenennung die alten Titel mit Datum.
  *Geprüft: `import-tvc` mit den 787 echten yt_favorites-Dateien (~2,5 s), „Hexagons are the Bestagons“ (thOifuHs6eY)
  zeigt im Tab „Verlauf“ zehn Titel mit Zeitraum, u. a. „Why Hexagons Are the Best Shape“.*
- Eine im Test entfernte Video-ID erzeugt genau eine SCN.
  *Geprüft mit Fake-SCN (`TestRemovedIDNotifiesOnce`, `TestDeletionMarkerRules`); echter SCN-Versand nicht geprüft.*
