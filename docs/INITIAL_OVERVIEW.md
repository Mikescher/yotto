# yotto – Überblick

Eine Go-Binary ersetzt yt-backup, tvc-youtube-playlists, den Order-Sync und youtube-dl-viewer. Details: [PLAN.md](PLAN.md).

## Technik

- **Go** + `goext` (ginext, sq, exerr, confext, scn, cmdext, bfcodegen) · **templ** (server-gerendert) · **SQLite** (pure Go, eigene Migrationen)
- **TypeScript**, gebündelt per esbuild-Go-API, kleines Controller-Pattern (`data-ctrl`, Daten in `data-props`/JSON-Script)
- Handgeschriebenes CSS, Light/Dark, kompakt
- **Docker** (debian-slim + ffmpeg + python3/deno für yt-dlp + git), Volumes `/app` und `/cache`, Bibliotheken ro unter `/data`
- Einmal-Werkzeuge (Importe, Cache-Migration) als eigene Binaries unter `cmd/scripts/`
- Gitea-Workflow: test · lint · build/push · deploy per SSH (wie ebook-db-webview)

## Kernidee

**Playlist** + unabhängige **Module**: Bibliothek (abspielen), Download (yt-dlp → lokal/WebDAV, optional Auto-Dedup per LLM),
API-Sync (TVC, Lösch-Erkennung, Reihenfolge), Order (Git-Export), Thumbnail-Export. Verbindungen (WebDAV, SCN, Git, YouTube-API, OpenAI),
yt-dlp-Presets und Zugänge werden einmal angelegt und referenziert. Alles im Web-UI konfigurierbar; persistente Jobs mit Live-Logs;
Änderungslog; SCN bei Fehlern und Wiederherstellung.

## Schritte

| | |
|---|---|
| M0 Fundament | Build, CI/CD, DB, Login (Admin-PW generiert), Layout mit Footer (Timings, Commit), Logo |
| M1 Bibliothek | Scanner (inkrementell, info.json/toml), Playlist-Dropdown, Ansichten, Filter, Suche, Watch-Seite, Wiedergabemodi, runconf-Import |
| M2 Jobs & Medien | Job-System, Änderungslog, Admin-Übersicht, Thumbnails, Preview-Sprites (Hover + Timeline), Transcode-Profile mit Seeking, Cache-Seite, **Cache-Migration** |
| M3 Reihenfolge | Order-Dateien importieren, sortieren, kompatibel nach Git exportieren |
| M4 Verbindungen | zentrale WebDAV/SCN/Git/API/LLM-Konfiguration, Fehler-/Überfällig-Benachrichtigungen |
| M5 API-Sync | TVC-JSON byte-kompatibel, Historie seit 2015 importiert, "gelöscht"/"ausstehend", Reihenfolge aus YouTube |
| M6 Downloads | yt-dlp auto-update, Presets, Tasks, Archive, WebDAV-Upload, SCN |
| M7 Dedup & Thumb-Export | Re-Uploads per Vorfilter + LLM erkennen und nicht laden; Thumbnails in die Ablage schreiben |
| M8 Feinschliff | mehrere Zugänge mit Playlist-Filter, Mobile/PWA, Backups |
| M9 Umstieg | Importe, Cache-Migration, Umschalten an einem Tag (vorher Dry-Run-Tests) |

## Seiten

Bibliothek (Playlist-Dropdown, Ansicht/Sortierung/Breite/Filter/Wiedergabe als Icon-Buttons, aktive Filter als Chips) ·
Watch (Player, Timeline, Metadaten, Verlauf) · Login ·
Verwaltung: Übersicht · Änderungslog · Playlists · Jobs · Cache · yt-dlp · Verbindungen · Zugang · Einstellungen

## Neu gegenüber heute

Suche & Filter · gelöschte/ausstehende Videos sichtbar · Titelhistorie · Seeking beim Transcode · Login & Accounts ·
Fehler-Benachrichtigungen · Änderungslog · Auto-Dedup · mobile Ansicht · Cache-Infos sofort statt minutenlang

Prototyp: [prototype/yotto-ui.html](prototype/yotto-ui.html)
