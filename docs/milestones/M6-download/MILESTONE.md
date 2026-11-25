# M6 – Downloads (yt-dlp)

**Status:** offen · **Abhängigkeiten:** M4 (WebDAV, SCN), M2 (Jobs)

## Ziel

yotto ersetzt `yt-backup` mit allen Features: yt-dlp aktuell halten, neue Videos je Download-Task laden, Archive-Dateien
nutzen, Ergebnisse lokal ablegen oder per WebDAV in die Nextcloud hochladen, Nutzer per SCN informieren.

## Aufgaben

### yt-dlp-Verwaltung
- [ ] Installation nach `/app/bin/yt-dlp` beim Start (GitHub-Release), täglicher Update-Job (`-U`), Version im UI
- [ ] deno-Version prüfen/anzeigen (für YouTube-Extraktion nötig)
- [ ] Verwaltung → yt-dlp: Presets (Argumente als Text, Validierung über `yt-dlp --ignore-config --simulate`-Trockenlauf
      optional), globale Argumente, Rate-Limit, Sleep, Proxy (als Secret), Cookies-Datei hochladen + Ablaufwarnung
- [ ] Standard-Presets anlegen: `mkv-best`, `webm-best`, `mp3` (Inhalt aus yt-backup)

### Download-Tasks
- [ ] Migration: `playlist_download`, `download_tasks`
- [ ] Task = Preset + Output-Template + Ziel (lokal: Pfad im Container; WebDAV: Verbindung + Pfad) + Archive-Pfad
- [ ] Quelle: YouTube-Playlist der Playlist oder freie URL
- [ ] Ablauf: Archive holen (lokal lesen / WebDAV GET) → yt-dlp in `/app/tmp/<job>` (`--newline`, Fortschritt parsen) →
      Teil-Dateien verwerfen → Dateien ablegen (lokal verschieben / WebDAV PUT, nie überschreiben) → Archive zurückschreiben →
      SCN je neuem Video (Titel gekürzt, Body wie bisher) → Temp löschen
- [ ] Archive nur zurückschreiben, wenn die zugehörigen Dateien erfolgreich hochgeladen wurden
- [ ] Reihenfolge der Tasks: ältester letzter Erfolg zuerst; Zeitplan je Playlist (Default alle 3 Tage nachts)
- [ ] Fehlerklassifikation aus der yt-dlp-Ausgabe (Bot-Check/Cookies, Netzwerk, Video nicht verfügbar) → verständliche Meldung
- [ ] Nach erfolgreichem Download: Rescan der betroffenen Library auslösen (falls Bibliothek denselben Ordner nutzt bzw.
      der gemountete Nextcloud-Ordner betroffen ist)
- [ ] "Jetzt ausführen" pro Task/Playlist, Dry-Run-Schalter (`--simulate`, kein Upload, keine SCN)

### Import
- [ ] `yotto import-legacy ytbackup <skript>`: Tasks aus den `arr_*`-Blöcken in yt-backup anlegen (Regex reicht)

## Akzeptanzkriterien

- Ein Task gegen eine Test-Playlist lädt neue Videos, lädt sie in einen WebDAV-Testordner hoch, aktualisiert das Archive
  und sendet eine SCN; ein zweiter Lauf lädt nichts erneut.
- Abgelaufene Cookies führen zu einer klaren Fehlermeldung im Job und einer Fehler-SCN.
- Ein Abbruch mitten im Download hinterlässt weder halbe Dateien im Ziel noch ein falsches Archive.
