# M8 – Umstieg

**Status:** offen · **Abhängigkeiten:** M2 (Viewer-Ersatz), M5/M6 (Skript-Ersatz)

## Ziel

yotto übernimmt den Produktivbetrieb schrittweise, ohne doppelte Downloads, doppelte TVC-Dateien oder Benachrichtigungen.

## Schritte

1. [ ] Deployment neben youtube-dl-viewer (eigene Subdomain), Bibliotheksordner ro gemountet, Cache als Kopie bzw. eigenes Volume
2. [ ] `import-legacy runconf` → `import-legacy order` → `migrate-cache` (erst `--dry-run`, Bericht prüfen)
3. [ ] Viewer-Parallelbetrieb ~1 Woche; danach youtube-dl-viewer stoppen, Domain umziehen, Order-Push aktivieren
       und `sync-youtube-dl-viewer-data`-Cronjob entfernen
4. [ ] `import-legacy tvc` für alle TVC-Ordner; API-Sync im Dry-Run neben dem alten Skript laufen lassen und
       Ergebnisse vergleichen; danach Dry-Run aus, Cronjob `tvc-youtube-playlists` entfernen
5. [ ] `import-legacy ytbackup`; Download-Tasks im Dry-Run vergleichen; danach scharf schalten, `yt-backup`-Cronjob entfernen
6. [ ] Alten Cache und Container entfernen; Zugangsdaten aus den alten Skripten rotieren (API-Key, WebDAV-App-Passwort)

## Akzeptanzkriterien

- Zu keinem Zeitpunkt schreiben alter und neuer Pfad gleichzeitig dieselben Ziele.
- Nach dem Umstieg laufen auf dem Server keine Cronjobs für YouTube mehr.
