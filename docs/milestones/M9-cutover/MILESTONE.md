# M9 – Umstieg

**Status:** offen · **Abhängigkeiten:** M1–M7

## Ziel

Umstieg an einem Tag, ohne Parallelbetrieb: alte Cronjobs und youtube-dl-viewer aus, yotto an. Vorher wird alles auf
einer Kopie der Daten bzw. im Dry-Run geprüft, damit der Umstiegstag nur noch Ausführen ist.

## Vorbereitung (vor dem Umstiegstag)

- [ ] Test-Instanz mit Kopie des alten Caches und ro-Mounts der Bibliotheken
- [ ] `import-runconf` → `import-order` → `import-tvc` (alle TVC-Ordner) → `import-ytbackup` auf der Test-Instanz
- [ ] `migrate-cache --dry-run`, Bericht prüfen, dann echter Lauf auf der Kopie (aus M2 übernommen: Hash-Stichprobe gegen echte
      Dateien und Zuordnungsquote ≥ 95 %; bei schlechter Quote zuerst runconf-Pfade und `--path-map` prüfen)
- [ ] Dauer der Prüfsummen im Testlauf messen: `migrate-cache` liest jedes Video mit Legacy-Dateien einmal ganz (SHA-256,
      Bericht „Prüfsummen: … /s“; lokal 520–560 MB/s mit warmem Page-Cache, auf der Produktionsplatte begrenzt das Lesen) und
      die Zeit für den Umstiegstag einplanen
- [ ] API-Sync und Downloads einmal im **Dry-Run** gegen die echten Playlists laufen lassen und mit den Ergebnissen
      der alten Skripte vergleichen (gleiche "neu"-/"gelöscht"-Erkennung, gleiche TVC-Datei)
- [ ] Order-Export im Dry-Run: kein Diff gegenüber dem Repo
- [ ] Startskript `/var/docker/__run/yotto.sh` (Volumes `/app` → `/var/docker/yotto`, `/cache` → `/media/youtube-dl-viewer-cache`,
      Bibliotheken ro), Gitea-Deploy-Secret

## Umstiegstag

1. [ ] Cronjobs `yt-backup`, `tvc-youtube-playlists`, `sync-youtube-dl-viewer-data` entfernen; letzten Lauf abwarten
2. [ ] youtube-dl-viewer stoppen
3. [ ] Importe gegen die Produktiv-DB ausführen (Order und TVC nach dem letzten Lauf der alten Skripte)
4. [ ] `migrate-cache` auf `/media/youtube-dl-viewer-cache` (berechnet und speichert die Prüfsummen, verschiebt in die neue Struktur)
5. [ ] yotto starten, Dry-Run aus, Domain umziehen
6. [ ] Erste Läufe (API-Sync, Download, Order-Push) manuell auslösen und in Übersicht/Änderungslog prüfen

## Danach

- [ ] Alte Cache-Dateien (nicht migrierte Reste) und alten Container entfernen
- [ ] Zugangsdaten aus den alten Skripten rotieren (API-Key, WebDAV-App-Passwort, Proxy)

## Akzeptanzkriterien

- Zu keinem Zeitpunkt schreiben alter und neuer Pfad gleichzeitig dieselben Ziele.
- Nach dem Umstieg laufen auf dem Server keine Cronjobs für YouTube mehr.
- Der Cache musste nicht neu aufgebaut werden.
