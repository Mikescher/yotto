# M7 – Auto-Dedup & Thumbnail-Export

**Status:** fertig · **Abhängigkeiten:** M6 (Download), M2 (Thumbnails), M4 (LLM-/WebDAV-Verbindung)

## Ziel

Zwei optionale Module pro Playlist: Auto-Dedup verhindert, dass Re-Uploads bereits vorhandener Videos erneut heruntergeladen
werden (vor allem für kuratierte Ordner wie Anime/Kids). Thumbnail-Export schreibt erzeugte Thumbnails als Dateien in die Ablage.
Konzept siehe PLAN §3 "Auto-Dedup" und "Thumbnail-Export-Modul".

## Auto-Dedup

- [x] Migration: Dedup-Felder in `playlist_download`, `dedup_decisions`
- [x] Einstellungen je Playlist: an/aus, Vergleichsmenge (diese Bibliothek / + Download-Ziel / alle Bibliotheken),
      Schwelle, LLM-Verbindung
- [x] Neue Einträge vor dem Download ermitteln (`yt_items` bzw. `yt-dlp --flat-playlist -J`) minus Archive
- [x] Vorfilter ohne LLM: Dauer ±3 s, normalisierte Titel-Ähnlichkeit (Trigramme), gleicher Uploader → Kandidaten
- [x] LLM-Bewertung nur für Kandidaten, strukturierte Antwort `{duplicate, confidence, reason}`; Prompt und Antwort im Job-Log
- [x] Duplikat → ID ins Archive (kein Download), Event "Duplikat übersprungen" + SCN, `dedup_decisions`
- [x] UI: Entscheidungen je Playlist ansehen, "trotzdem herunterladen" (ID aus Archive entfernen, Task neu einreihen)
- [x] Dry-Run: nur bewerten und protokollieren

## Thumbnail-Export

- [x] Migration: `playlist_thumbexport` (Ziel-Verbindung/-Pfad, Format, Modus), `thumbexport_items`
- [x] Kandidaten: Videos ohne Thumbnail-Sidecar, für die yotto ein Thumbnail erzeugt hat
- [x] Export als `<basename>.png` (bzw. konfigurierbar `.jpg`) lokal oder per WebDAV, nie überschreiben
- [x] Modus automatisch (nach Thumbnail-Erzeugung) oder manuell (Button "Jetzt exportieren" mit Anzahl ausstehender Videos)
- [x] Event "Thumbnail exportiert"; nächster Library-Scan erkennt die Datei als normales Sidecar
- [x] Matrix-Spalte "Thumb-Export", Dry-Run nur protokolliert

## Akzeptanzkriterien

- Ein im Test erneut hinzugefügter Re-Upload eines vorhandenen Anime-Videos wird nicht heruntergeladen; die Entscheidung
  ist mit Begründung sichtbar und lässt sich umkehren.
- Playlists ohne Duplikat-Kandidaten verursachen keine LLM-Anfragen.
- Nach einem manuellen Export zeigt die Bibliothek für die betroffenen Videos die exportierten Thumbnails als Sidecar.

Stand der Prüfung (2026-11-26):

- Re-Upload: ✓ per Test `TestReuploadSkippedAndReversible` (Fake-yt-dlp, LLM-Fake): nicht geladen, Entscheidung mit
  Begründung auf der Seite "Auto-Dedup", "trotzdem herunterladen" lädt nach. Ein echter LLM-Aufruf ist nicht geprüft.
- Keine LLM-Anfragen ohne Kandidaten: ✓ per Test `TestNoCandidatesNoLLMRequest` und mit echten Titeln
  (`TestPrefilterRealData`, 0 Anfragen bei 2.019 Fremdvideos).
- Thumbnail-Export: ✓ per Test `TestManualExportIntoLibrary` und im Browser mit einer Kopie von Kids (4 Videos ohne
  Thumbnail + Testvideo in Unterordner): "Jetzt exportieren (5)" → 5 PNG, Rescan, alle 5 Videos haben das PNG als
  Sidecar, Bibliothek zeigt es, 0 ausstehend. WebDAV nur gegen den Test-Fake geprüft.
