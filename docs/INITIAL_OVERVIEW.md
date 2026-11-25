# yotto – Überblick

Eine Go-Binary ersetzt yt-backup, tvc-youtube-playlists, den Order-Sync und youtube-dl-viewer. Details: [PLAN.md](PLAN.md).

## Technik

- **Go** + `goext` (ginext, sq, exerr, confext, scn, bfcodegen) · **templ** (server-gerendert) · **SQLite** (pure Go, eigene Migrationen)
- **TypeScript**, gebündelt per esbuild-Go-API, kleines Controller-Pattern (`data-ctrl`, Daten in `data-props`/JSON-Script)
- Handgeschriebenes CSS, Light/Dark, kompakt
- **Docker** (debian-slim + ffmpeg + python3/deno für yt-dlp + git), Volume `/app`, Bibliotheken ro unter `/data`
- Gitea-Workflow: test · lint · build/push · deploy per SSH (wie ebook-db-webview)

## Kernidee

**Playlist** + unabhängige **Module**: Bibliothek (abspielen), Download (yt-dlp → lokal/WebDAV), API-Sync (TVC, Lösch-Erkennung),
Order (Git). Verbindungen (WebDAV, SCN, Git, YouTube-API), yt-dlp-Presets und Zugänge werden einmal angelegt und referenziert.
Alles im Web-UI konfigurierbar; persistente Jobs mit Live-Logs; SCN bei Fehlern und Wiederherstellung.

## Schritte

| | |
|---|---|
| M0 Fundament | Build, CI/CD, DB, Login (Admin-PW generiert), Layout, Logo |
| M1 Bibliothek | Scanner (inkrementell, info.json/toml/vtt), Grid/Detail/Tabelle, Suche, Watch-Seite, Seekable/Download/VLC/YouTube, runconf-Import |
| M2 Jobs & Medien | Job-System + UI, Thumbnails, Preview-Sprites (Hover + Timeline), Live-Transcode mit Seeking, Cache-Seite, **Migration des alten Caches** |
| M3 Reihenfolge | Order-Dateien importieren, sortieren, kompatibel nach Git exportieren |
| M4 Verbindungen | zentrale WebDAV/SCN/Git/API-Konfiguration, Fehler-/Überfällig-Benachrichtigungen |
| M5 API-Sync | TVC-JSON byte-kompatibel, Historie seit 2015 importiert, "gelöscht"/"ausstehend" in der UI |
| M6 Downloads | yt-dlp auto-update, Presets, Tasks, Archive, WebDAV-Upload, SCN |
| M7 Feinschliff | mehrere Zugänge mit Playlist-Filter, Mobile/PWA, Backups, System-Seite |
| M8 Umstieg | Parallelbetrieb mit Dry-Run, Import, alte Cronjobs abschalten |

## Seiten

Bibliothek (Playlist-Ansichten, Suche, "Gelöscht", "Neu") · Watch (Player, Timeline, Metadaten, Verlauf) · Login ·
Verwaltung: Playlists · Jobs · Cache · yt-dlp · Verbindungen · Zugang · System

## Neu gegenüber heute

Suche · Untertitel & Kapitel · gelöschte/ausstehende Videos sichtbar · Titelhistorie · Seeking beim Transcode ·
Login & Accounts · Fehler-Benachrichtigungen · mobile Ansicht · Cache-Infos sofort statt minutenlang

Prototyp: [prototype/yotto-ui.html](prototype/yotto-ui.html)
