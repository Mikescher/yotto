# M9 – Umstieg

**Status:** offen · **Abhängigkeiten:** M1–M7

## Ziel

Umstieg an einem Tag, ohne Parallelbetrieb: alte Cronjobs und youtube-dl-viewer aus, yotto an. Vorher wird alles auf
einer Kopie der Daten bzw. im Dry-Run geprüft, damit der Umstiegstag nur noch Ausführen ist.

## Vorbereitung (vor dem Umstiegstag)

- [x] Produktiv-DB offline gebaut (lokal, Bibliotheken aus dem Nextcloud-Sync per `-map`/`--path-map`, danach
      `playlist_library.path` auf `/data/Youtube/…`, `dry_run=true`, `schedules.next_run_at = NULL`), Cache direkt per sshfs migriert
- [x] `import-runconf` → `import-order` → `import-tvc` (alle TVC-Ordner) → `import-ytbackup`
- [x] `migrate-cache --dry-run`, Bericht prüfen, dann echter Lauf auf der Kopie (aus M2 übernommen: Hash-Stichprobe gegen echte
      Dateien und Zuordnungsquote ≥ 95 %; bei schlechter Quote zuerst runconf-Pfade und `--path-map` prüfen)
- [x] Dauer der Prüfsummen im Testlauf messen: `migrate-cache` liest jedes Video mit Legacy-Dateien einmal ganz (SHA-256,
      Bericht „Prüfsummen: … /s“; lokal 520–560 MB/s mit warmem Page-Cache, auf der Produktionsplatte begrenzt das Lesen) und
      die Zeit für den Umstiegstag einplanen (gemessen: 337 GB in 3,5–5 min lokal; Migration über sshfs 61 min)
- [ ] API-Sync und Downloads einmal im **Dry-Run** gegen die echten Playlists laufen lassen und mit den Ergebnissen
      der alten Skripte vergleichen (gleiche "neu"-/"gelöscht"-Erkennung, gleiche TVC-Datei)
- [x] Order-Export im Dry-Run: kein Diff gegenüber dem Repo
- [x] Startskript `/var/docker/__run/yotto.sh` (Volumes `/app` → `/var/docker/yotto`, `/cache` → `/media/youtube-dl-viewer-cache`,
      Bibliotheken ro; Port `127.0.0.1:9321:80`, `production` lauscht auf 80), Gitea-Secrets `GOEXT_DEPS_KEY`,
      `DOCKERHUB_TOKEN`, `SSH_KEY_MSCOMDEPLOYBOT`

## Umstiegstag

1. [x] Cronjobs `yt-backup`, `tvc-youtube-playlists`, `sync-youtube-dl-viewer-data` entfernen; letzten Lauf abwarten
2. [x] youtube-dl-viewer stoppen
3. [x] Importe gegen die Produktiv-DB ausführen (Order und TVC nach dem letzten Lauf der alten Skripte)
4. [x] `migrate-cache` auf `/media/youtube-dl-viewer-cache` (berechnet und speichert die Prüfsummen, verschiebt in die neue Struktur)
5. [ ] yotto starten, Dry-Run aus, Domain umziehen
6. [ ] Erste Läufe (API-Sync, Download, Order-Push) manuell auslösen und in Übersicht/Änderungslog prüfen

## Danach

- [ ] Alte Cache-Dateien (nicht migrierte Reste) und alten Container entfernen
- [ ] Zugangsdaten aus den alten Skripten rotieren (API-Key, WebDAV-App-Passwort, Proxy)

## Akzeptanzkriterien

- Zu keinem Zeitpunkt schreiben alter und neuer Pfad gleichzeitig dieselben Ziele.
- Nach dem Umstieg laufen auf dem Server keine Cronjobs für YouTube mehr.
- Der Cache musste nicht neu aufgebaut werden.
