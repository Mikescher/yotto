# Referenz: bestehende Skripte & Daten

Die Originale liegen in `_references/` (gitignored, enthalten Zugangsdaten – nichts davon in Repo/Doku übernehmen).

## yt-backup (alle 3 Tage nachts)

- Aktualisiert yt-dlp (`--update`) bzw. lädt es von GitHub-Releases.
- Drei Config-Presets: **mkv** und **webm** (`bestvideo+bestaudio/best`, `--write-description --write-info-json
  --write-thumbnail --all-subs --recode-video <mkv|webm>`) und **mp3** (`--extract-audio --audio-format mp3`);
  alle mit `--cookies <datei>`.
- Gemeinsame Flags: `--no-write-playlist-metafiles --no-overwrites --restrict-filenames --ignore-errors
  --download-archive <archiv> --limit-rate 500K --proxy socks5://… --sleep-requests 2 --sleep-interval 5`.
- Pro Task: Playlist-ID, Zielordner (Nextcloud), Archive-Datei (Nextcloud), Preset, Output-Template, Task-Name.
  Eine Playlist kann mehrere Tasks haben (z. B. Musik als webm-Video nach `Videos/Youtube/Musik` **und** als mp3 nach `Musik/Youtube`).
- Ablauf je Task: Archive per rclone aus Nextcloud holen → yt-dlp in lokales Temp-Dir → Archive zurück →
  `rclone copy --immutable` ins Ziel → pro neuer `.mp3|.mkv|.webm` eine SCN (`@YT-DL`, Titel gekürzt auf 100) → Temp leeren.
- `dl_gen`: generische URL statt Playlist (auskommentiert, war für Odysee).
- Reihenfolge: Tasks nach letztem Erfolgszeitpunkt sortiert (ältester zuerst) → eventual consistency bei Fehlern.
- Output-Templates: `%(upload_date)s - %(title)s.%(ext)s`, `%(playlist_index)s - %(title)s.%(ext)s`,
  `%(id)s - %(title)s.%(ext)s`, `%(title)s.%(ext)s`.
- Ziele mit `[Raw]` (Anime, Kids): Downloads landen in `Anime[Raw]`, kuratierte Fassung (umbenannt, `.info.toml`)
  liegt in `Anime` – dieser Schritt ist manuell.

| Task | Playlist | Ziel | Preset | Template |
|---|---|---|---|---|
| VBT | PLFh9…UwMTX | Videos/Youtube/VBT | mkv | playlist_index |
| VBT_Audio | PLFh9…UwMTX | Musik/VBT | mp3 | playlist_index |
| Favorites | PLFh9…7_yZHcWV | Videos/Youtube/Favorites | mkv | upload_date |
| Shorts | PLFh9…g2BWJJ | Videos/Youtube/Shorts | mkv | upload_date |
| Musik | PLF23A3535898F1659 | Videos/Youtube/Musik | webm | id |
| Musik_Audio | PLF23A3535898F1659 | Musik/Youtube | mp3 | playlist_index |
| Anime | PLFh9…oWHtV5OA | Videos/Youtube/Anime[Raw] | webm | upload_date |
| Kids | PLFh9…sr6b4T1_k | Videos/Youtube/Kids[Raw] | webm | upload_date |
| Talks, Demos | … | Videos/Youtube/… | mkv | upload_date |
| Japanoschlampen, StarStarSpace, HarryPodcast | … | Videos/Youtube/Coldmirror/… | mkv | title |
| SRL, Manhunt | … | Videos/Youtube/… | webm | title |
| AVA_Main, AVA_Shorts, Minecraft, DrBauer, Beats | … | … | webm | playlist_index |
| Beats_Audio | … | Musik/Beats | mp3 | playlist_index |

## tvc-youtube-playlists (jede Nacht)

- Pro Playlist: neueste JSON aus `Backup/TVC/<name>.json/` per WebDAV-PROPFIND holen, aktuelle Liste per
  YouTube Data API (`playlistItems?part=snippet&maxResults=50`, paginiert) erzeugen.
- Nur bei Änderung neue Datei `YYYY_MM_DD_HH_MM.json` hochladen. Format exakt (Python `pretty_format`):
  ```
  {
     "videos": [
        {"id": "3TNpOD6bov8",   "title": "LGTM …"},
        {"id": "…",   "title": "…"}
     ]
  }
  ```
  (3 Leerzeichen vor `"videos"`, 6 vor Einträgen, 3 Leerzeichen nach `"id": "…",`, nur `\` und `"` escaped, kein `\n` am Ende der letzten Zeile außer dem von print).
- "Wirklich entfernt" (→ SCN `@YT-TVC`): ID verschwindet ODER Titel wechselt **zu** "Deleted video"/"Private video".
  Reine Titeländerungen, Wechsel zwischen den Markern und Videos, die markiert *bleiben*, lösen keine Nachricht aus.
  Verschwindet die ID eines schon markierten Eintrags später, ist das wieder „ID weg“ → SCN mit Titel „Deleted video“.
  Verglichen wird gegen die letzte Datei im Ordner, je Eintrag der alten Datei (doppelt gelistete ID → zwei SCN).
- Playlists: yt_favorites, yt_shorts, yt_kids, yt_anime, yt_vbt, yt_music, yt_talks, yt_demo.
- Historie: z. B. `yt_favorites.json/` enthält 786 Dateien seit 2015 → Titelhistorie für Import nutzbar.

## sync-youtube-dl-viewer-data + quickpush

- `cd <order-repo> && quickpush`: `git add .`, Commit `Quickpush-commit from <datum> <zeit> -> [Dateien]`,
  `pull --rebase`, `push`. Repo `_references/youtube-dl-viewer_order` (Anime/Favorites/Musik/Shorts.txt), ~290 Commits.

## Nextcloud-Ordner (`/home/mike/Nextcloud/Videos/Youtube`)

- Ordner wie in der Tabelle oben, Archive-Dateien (`<Name>.archive`) liegen als Geschwister der Ordner.
- Favorites: ~945 Videos, 164 GB, ~1500 `.vtt`, Thumbnails gemischt `.webp`/`.jpg`.
- Anime/Kids: kuratiert mit `.info.toml`, teils ohne info.json.
