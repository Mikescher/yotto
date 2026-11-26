# M6 – Downloads (yt-dlp)

**Status:** in Arbeit · **Abhängigkeiten:** M4 (WebDAV, SCN), M2 (Jobs)

## Ziel

yotto ersetzt `yt-backup` mit allen Features: yt-dlp aktuell halten, neue Videos je Download-Task laden, Archive-Dateien
nutzen, Ergebnisse lokal ablegen oder per WebDAV in die Nextcloud hochladen, Nutzer per SCN informieren.

## Aufgaben

### yt-dlp-Verwaltung
- [x] Installation nach `/app/bin/yt-dlp` beim Start (GitHub-Release), täglicher Update-Job, Version in der Übersicht
      (eigener Download mit Prüfsumme statt `-U`, versionierte Datei + Symlink)
- [x] deno-Version prüfen/anzeigen (für YouTube-Extraktion nötig)
- [x] Verwaltung → yt-dlp: Presets (Argumente als Text), globale Argumente, Rate-Limit, Sleep, Proxy (als Secret),
      Cookies-Datei hochladen + Ablaufwarnung (Ablaufdatum aus der Datei lesen)
- [x] Standard-Presets anlegen: `mkv-best`, `webm-best`, `mp3` (Inhalt aus yt-backup)

### Download-Tasks
- [x] Migration: `playlist_download`, `download_tasks`
- [x] Task = Preset + Output-Template + Ziel (lokal: Pfad im Container; WebDAV: Verbindung + Pfad) + Archive-Pfad;
      Quelle ist die YouTube-Playlist der Playlist
- [x] Argument-Bau als reine Funktion (`ytdlp.BuildArgs`, Golden-Tests gegen die Aufrufe aus yt-backup)
- [ ] Ablauf: Archive holen (lokal lesen / WebDAV GET) → yt-dlp in `/app/tmp/<job>` (`--newline`, Fortschritt parsen) →
      Teil-Dateien verwerfen → fertige Dateien ablegen (lokal verschieben / WebDAV PUT, nie überschreiben) →
      Archive zurückschreiben → SCN + Event je neuem Video → Job-Verzeichnis **immer** leeren (auch bei Fehler/Abbruch)
- [ ] Archive nur um Videos ergänzen, deren Dateien erfolgreich abgelegt wurden
- [ ] Reihenfolge der Tasks: ältester letzter Erfolg zuerst; Zeitplan je Playlist (Default alle 3 Tage nachts)
      (Zeitplan im Formular und als `download:<playlist>` steht; Reihenfolge im Lauf fehlt)
- [ ] Fehlerklassifikation aus der yt-dlp-Ausgabe (Bot-Check/Cookies, Netzwerk, Video nicht verfügbar) → verständliche Meldung
- [ ] Nach erfolgreichem Download: Rescan der betroffenen Library auslösen
- [ ] "Jetzt ausführen" pro Task/Playlist, Dry-Run (`--simulate`, kein Upload, keine SCN)
      (Button als Platzhalter, Dry-Run-Schalter gespeichert, `--simulate` im Argument-Bau)

### Import
- [x] `cmd/scripts/import-ytbackup <skript> --db …`: Tasks aus den `arr_*`-Blöcken in yt-backup anlegen (Regex reicht)

## Akzeptanzkriterien

- Ein Task gegen eine Test-Playlist lädt neue Videos, lädt sie in einen WebDAV-Testordner hoch, aktualisiert das Archive
  und sendet eine SCN; ein zweiter Lauf lädt nichts erneut.
- Abgelaufene Cookies führen zu einer klaren Fehlermeldung im Job und einer Fehler-SCN.
- Ein Abbruch mitten im Download hinterlässt weder halbe Dateien im Ziel noch ein falsches Archive; der nächste Lauf
  lädt keine Reste aus einem früheren Lauf hoch.
