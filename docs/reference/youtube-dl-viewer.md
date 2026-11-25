# Referenz: youtube-dl-viewer (v0.46)

Feature-Inventar des Vorgängers (`../youtube-dl-viewer`, C#/.NET). Quelle für "was muss yotto können"
und für die Cache-Migration. Pfadangaben relativ zum youtube-dl-viewer-Repo.

## Konfiguration (runconf)

- Globale Optionen: `--display` (grid, compact, tabular, detailed, gridx2, grid_half, timeline),
  `--width` (small 850px, medium 1200px, wide 1800px, full), `--order` (date-desc/asc, title, category,
  views, rating, uploader, external-desc/asc, random, filename-asc/desc), `--thumbnailmode`
  (off, intelligent, sequential, parallel), `--videomode` (disabled, raw-seekable, raw, transcoded,
  download, vlc-stream, vlc-local, url), `--theme`, `--disable-*` für alle davon.
- Jobs: `--max-parallel-convert` 1, `--max-parallel-genprev` 2, `--max-parallel-genthumb` 5.
- Previews: `--preview-width` 480, `--previewcount-max` 32, `--previewcount-min` 8.
- Cron: `--cronrefresh-interval` (prod 21600s), `--cron-refresh`, `--cron-genprev`, `--cron-convert`, `--cron-genthumbs`.
- `--trim-info-json` (Default an), `--htmltitle`, `--webm-convert-params` (prod ` -cpu-used -1 `).
- Pro Pfad (JSON in `--path`): `name`, `path`, `use_filename_as_title`, `recursion`, `filter` (Glob),
  `ext_order` (Order-Datei, muss existieren), `update_ext_order` (Default true), `htmltitle`,
  Overrides für display/width/order/thumbnailmode/videomode/theme + `*_disabled`-Listen.
- Produktiv-Config: `_references/youtube-dl-viewer.runconf`, Startskript `_references/youtube-dl-viewer.sh`
  (Container-Pfade `/data/Youtube/<Name>`, Cache `/cache`, Order `/order/*.txt`).

## Video-Erkennung (`Model/DataDirReader.cs`)

- Video-Extensions: `mkv, mp4, webm, avi, flv, wmv, mpg, mpeg` (case-insensitive).
- Sidecars über gleichen Basisnamen (case-sensitive): `<base>.description` (Beschreibung; info.json-description
  wird NICHT benutzt), Thumbnail = erstes von `<base>.{jpg,jpeg,webp,png}`, Untertitel `<base>.<lang>.vtt`
  (werden gescannt, aber nie ausgeliefert), `<base>.info.json`, `<base>.info.toml` (überschreibt alles).
- `.info.toml`-Keys: id, title, extractor_key, upload_date, like_count, dislike_count, uploader, duration,
  webpage_url, view_count, width, height. Wird in `Anime/` und `Kids/` für manuell kuratierte Videos benutzt.
- Titel: `use_filename_as_title` → Dateiname ohne Ext; sonst info.json `fulltitle ?? title`; ohne info.json
  Dateiname MIT Extension; TOML `title` gewinnt immer.
- UID: `extractor_key::id` (aus info.json) bzw. `"SHA256"+sha256(path)[0:18]`; bei Duplikaten im Ordner
  werden alle IDs des Ordners umgeschrieben.
- Genutzte info.json-Felder: upload_date, title, fulltitle, categories, like_count, dislike_count, uploader,
  channel_url, uploader_url, duration, tags, webpage_url, view_count, extractor_key, width, height, id.
- Keine Sonderbehandlung für Shorts, Kapitel, mehrere Formate. Teil-Downloads (`*.f616.mp4`) erscheinen als
  eigene Videos (sichtbar in der Live-Instanz).

## Cache-Layout (für Migration exakt)

Flaches Verzeichnis, Dateiname = `<prefix><SHA>.<ext>`, `SHA` = SHA-256 über die UTF-8-Bytes des
Video-Pfads, 64 Zeichen **Hex uppercase**, ungekürzt. Kein Size/mtime, keine Versionsmarke.
Pfad = `--path`-Wert exakt wie konfiguriert + `/` + Dateiname (Container-Pfad, keine Normalisierung),
z. B. `/data/Youtube/Favorites/20060302 - The_Firm_-_Star_Trekkin.mkv`.

```csharp
// Util/StringExtensions.cs
var hash = sha.ComputeHash(Encoding.UTF8.GetBytes(v));
foreach (var b in hash) sb.Append(b.ToString("X2"));
// Controller/PreviewController.cs:23 (Linux)
return Path.Combine(Program.Args.CacheDir, "prev_" + pathVideo.Sha256() + ".dat");
```

| Art | Datei | Quelle |
|---|---|---|
| Preview-Frames | `prev_<SHA>.dat` | `Controller/PreviewController.cs:15-24` |
| Thumbnails | `thumb_<SHA>.dat` | `Controller/ThumbnailController.cs:48-56` |
| Transcode | `stream_<SHA>.webm` | `Controller/VideoController.cs:16-24` |

### `prev_*.dat` (little-endian, `Jobs/Impl/PreviewGenJob.cs:172-210`)

```
byte   N                                  // Anzahl Frames (max 255)
N × { int64 absOffset; int32 length; }    // Header = 1 + 12N Bytes
N × JPEG-Blob, hintereinander
```
- Einzelne JPEGs, `scale=480:-1`. Abstand `d = dur/32`; `d<5 → d=5`; `d > dur/8 → d = dur/8`;
  Frames bei `t = 0, d, 2d, … < dur`. Frame 0 (t=0) ist oft schwarz → Frame 1 dient als Fallback-Thumbnail.

### `thumb_*.dat` (little-endian, `Jobs/Impl/ThumbnailGenJob.cs:43-100`)

```
byte 24, byte 34, byte 52, byte version(=1)
int64 createdUnixSecondsUTC
4 × { int32 offset; int32 size; uint16 magickFormatCode }   // Header = 52 Bytes
blob0 = xs 70x40, blob1 = s 210x118, blob2 = m 320x180 (fit, Aspect erhalten, default WebP)
blob3 = Original-Thumbnail unverändert
```
- Bug: Format-Code ist immer das Quellformat, nicht das tatsächliche Encoding → bei Migration Magic-Bytes sniffen.

### `stream_*.webm`

Vollständiger VP9-WebM-Transcode: `ffmpeg -i <src> -f webm -vcodec libvpx-vp9 <webm-convert-params> <tmp>`.

## ffmpeg

- Probe: `ffprobe -v fatal -show_entries format=duration -of default=noprint_wrappers=1:nokey=1 <src>`
- Preview-Frame: `ffmpeg -ss <t> -i <src> -strict unofficial -vframes 1 -vf scale=480:-1 <tmp>/<i>.jpg`
- Thumbnails: ImageMagick (nicht ffmpeg).
- Live-Transcode: startet ConvertJob (VP9, langsam), liefert die wachsende Datei chunked aus, **kein Seeking**
  bis die Datei fertig im Cache liegt. Mehrere Zuschauer teilen sich einen ffmpeg-Prozess.

## Playback-Modi

| Modus | Verhalten |
|---|---|
| raw-seekable | `<video>` auf `/…/seek` (Range: nur Start geparst, int32 → >2 GB kaputt) |
| raw / download | `/…/file` als Attachment |
| transcoded | `<video>` auf `/…/stream` (webm) |
| vlc-stream | `vlc://http://host/…/seek` |
| vlc-local | `vlc://file:///…` (entfällt in yotto) |
| url | öffnet `webpage_url` |

## Jobs & Cron

- Job-Manager je Typ (Convert 1, PreviewGen 2, ThumbGen 5, DataCollect ∞, PersistThumb 1), FIFO,
  Dedupe über Quellpfad, max. 256 fertige Jobs im Speicher, nichts persistiert.
- Cron (prod 6 h): Rescan, dann fehlende Thumbnails → Previews → Converts (nur Ordner mit Default-Modus `transcoded`).
- Jobs-Seite pollt alle 100 ms und rendert eine ASCII-Tabelle.

## UI

- Kein Login, keine Suche, kein Filter, einzige Taste: Escape. Zustand komplett im URL-Hash
  (`display=`, `order=`, `dir=`, `play=`, `seed=` …), nichts in localStorage.
- Display-Modi: grid (12rem, Like-Bar, Dauer, Titel, Link-Button), gridx2 (20rem), grid_half (6rem),
  detailed (alle Metadaten + Beschreibung, aufklappbar), compact, tabular (ohne Thumbs), timeline (Frame-Streifen).
- Hover-Preview: liest `PreviewImageCount`, wechselt Frames alle ~333 ms (ein Request pro Frame).
- Thumbnail-Lademodi (intelligent = sichtbare parallel, Rest sequentiell).
- Admin-Seiten: Jobs, Config, Datadump, System Status, Cache Status (O(files×videos) → extrem langsam),
  "Persist Missing Thumbnails" (schreibt `.png` in die Datenordner!).

## Externe Order-Dateien (`Config/OrderingList.cs`)

- Zeilenformat (youtube-dl-Archive-kompatibel): `<extractor> <id> [yyyy-MM-dd HH:mm] // Kommentar`;
  außerdem `filename <name>` und `filepath <sha256(full path)>`; `#` und `//` = Kommentar.
- Regex: `^(?<extractor>[A-Za-z0-9_]+)\s+(?<id>.+?)(?:\s+(?:\[(?<date>[0-9\-: ]+)\]\s*)?(?://\s*(?<comment>.*?)\s*)?)?\s*$`
- Index = Position unter den Eintragszeilen; `external-desc` = letzte Zeile zuerst. Mehrfachtreffer: letzte gewinnt.
- **Der Viewer schreibt die Datei**: nach jedem Scan werden unbekannte Videos angehängt
  (`<ekey> <id> [datum] // (auto-add) <titel> (<datei>)`), Datei wird mit Spalten-Padding neu geschrieben,
  unparsebare Zeilen bekommen `#(ERR) `. Kein Drag & Drop.

## Bekannte Bugs/Schwächen (nicht übernehmen)

- `--debug`/`--no-debug` wirkungslos, `--no-auto-previews` toter Flag.
- Range-Handling ohne Content-Length, int32-Overflow.
- Alle Endpunkte GET (auch mutierende), keine Auth, Stacktraces im 500er.
- Fehler in einer info.json bricht den Scan des ganzen Ordners ab.
- Jeder Scan liest alle info.json/description vollständig neu.
