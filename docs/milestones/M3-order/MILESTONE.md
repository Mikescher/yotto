# M3 – Reihenfolge (youtube-dl-viewer_order)

**Status:** offen · **Abhängigkeiten:** M1 (Git-Push nutzt die Git-Verbindung aus M4; bis dahin Repo-Config direkt)

## Ziel

Die Playlist-Reihenfolge liegt in der DB, ist initial identisch mit den bestehenden Order-Dateien und wird pro Playlist
optional als Datei ins zentrale Git-Repo committet. Ersetzt `sync-youtube-dl-viewer-data` + `quickpush`.

## Aufgaben

- [ ] Migration: `playlist_order`, `order_entries`
- [ ] Parser für das Order-Format (Regex aus der Referenz; `youtube <id>`, `filename <x>`, `filepath <sha>`,
      `[datum]`, `// kommentar`, `#`-Kommentare, `#(ERR)`-Zeilen erhalten)
- [ ] `yotto import-legacy order <ordner>`: Dateien den Playlists zuordnen (über `ext_order` aus der runconf)
- [ ] Sortierung "Playlist-Reihenfolge ↑/↓" in der Bibliothek (Mehrfachtreffer: letzte Zeile gewinnt)
- [ ] Neue Videos werden wie bisher ans Ende gehängt (`<extractor> <id> [yyyy-MM-dd HH:mm] // (auto-add) <titel> (<datei>)`)
- [ ] Writer: erzeugt dieselbe Datei wie der alte Viewer (Spalten-Padding) → erster Export ist ein leerer Diff
- [ ] Order-Modul je Playlist (Dateiname im Repo) + zentrale Repo-Einstellung (Remote, Branch, SSH-Key)
- [ ] Job `order.push`: Arbeitskopie in `/app/git/order`, schreiben, commit (`yotto: <playlist> (+N/-M)`),
      `pull --rebase`, `push`; nur bei Änderungen; Fehler → Event/SCN (M4)
- [ ] SSH-Key: in yotto erzeugen, Public Key im UI anzeigen

## Akzeptanzkriterien

- Import + sofortiger Export der vier Bestandsdateien ergibt keinen Diff gegenüber `_references/youtube-dl-viewer_order`.
- Favorites in "Playlist-Reihenfolge ↓" zeigt dieselbe Reihenfolge wie die Live-Instanz.
- Siehe PLAN §8 Frage 2 (YouTube-Position als Quelle) – Entscheidung vor Umsetzung klären.
