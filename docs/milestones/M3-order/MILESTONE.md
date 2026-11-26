# M3 – Reihenfolge (youtube-dl-viewer_order)

**Status:** fertig · **Abhängigkeiten:** M2 (Git-Push nutzt die Git-Verbindung aus M4; bis dahin Repo-Config direkt)

## Ziel

Die Playlist-Reihenfolge liegt in der DB, ist initial identisch mit den bestehenden Order-Dateien und wird pro Playlist
optional als Datei ins zentrale Git-Repo committet. Ersetzt `sync-youtube-dl-viewer-data` + `quickpush`.
Sobald der API-Sync (M5) läuft, ist die YouTube-Playlist-Position die Quelle der Reihenfolge; die Datei ist dann reiner Export.

## Aufgaben

- [x] Migration: `playlist_order`, `order_entries` (`0007_order.sql`; Dateiform BOM/Zeilenumbruch `0008_order_source_format.sql`)
- [x] Parser für das Order-Format (Regex aus der Referenz; `youtube <id>`, `filename <x>`, `filepath <sha>`,
      `[datum]`, `// kommentar`, `#`-Kommentare, `#(ERR)`-Zeilen erhalten) – `services/ordersync/format.go`
- [x] `cmd/scripts/import-order <ordner> --runconf …`: Dateien den Playlists zuordnen (über `ext_order` aus der runconf)
- [x] Sortierung "Playlist-Reihenfolge ↑/↓" in der Bibliothek (Mehrfachtreffer: letzte Zeile gewinnt)
- [x] Bis M5: neue Videos ans Ende hängen (`<extractor> <id> [yyyy-MM-dd HH:mm] // (auto-add) <titel> (<datei>)`)
- [x] Writer: erzeugt dieselbe Datei wie der alte Viewer (Spalten-Padding, UTF-16-Längen) → erster Export ist ein leerer Diff,
      auch bei BOM, CRLF oder fehlendem Umbruch am Ende
- [x] Order-Modul je Playlist (Dateiname im Repo) + zentrale Repo-Einstellung (Remote, Branch, SSH-Key)
- [x] Job `order.push`: Arbeitskopie in `/app/git/order`, schreiben, commit (`yotto: <playlist> (+N/-M)`),
      `pull --rebase`, `push`; nur bei Änderungen; Dry-Run beachten; Event "Order committed"
- [x] SSH-Key: in yotto erzeugen, Public Key im UI anzeigen
- [x] Gesundheitsmatrix: Spalte "Order"

## Akzeptanzkriterien

- [x] Import + sofortiger Export der vier Bestandsdateien ergibt keinen Diff gegenüber `_references/youtube-dl-viewer_order`.
      (Test `TestImportExportLegacyFiles` mit Kopien in `services/ordersync/testdata/legacy`; zusätzlich re-padded
      `TestRewriteMatchesLegacyWriter`: das Neu-Ausrichten aller Einträge ergibt ebenfalls die Originale; `import-order` auf der
      lokalen DB meldet für alle vier „export identical“, zweiter Lauf „unchanged“; `TestPushUnchangedImportCommitsNothing`: erster
      Push nach dem Import in ein Bare-Repo mit den Originalen erzeugt keinen Commit)
- [ ] Favorites in "Playlist-Reihenfolge ↓" zeigt dieselbe Reihenfolge wie die Live-Instanz. – **Live-Vergleich nicht prüfbar**
      (Live-Instanz nicht erreichbar). Stattdessen gegen `Favorites.txt` mit unabhängig nachgebauter Semantik des alten Viewers
      (letzter passender Eintrag, external-desc) geprüft: 945 Videos, 0 ohne Eintrag, 0 Positionen abweichend; ebenso Shorts (99),
      Anime (38), Musik (131). Im Browser: Server- und Client-Sortierung identisch, ↑ ist exakt die Umkehrung von ↓,
      „Weiter in …“ folgt der Reihenfolge.
