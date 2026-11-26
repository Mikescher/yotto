# M7 – Auto-Dedup & Thumbnail-Export

**Status:** in Arbeit · **Abhängigkeiten:** M6 (Download), M2 (Thumbnails), M4 (LLM-/WebDAV-Verbindung)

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

- [ ] Migration: `playlist_thumbexport` (Ziel-Verbindung/-Pfad, Modus)
- [ ] Kandidaten: Videos ohne Thumbnail-Sidecar, für die yotto ein Thumbnail erzeugt hat
- [ ] Export als `<basename>.png` (bzw. konfigurierbar `.jpg`) lokal oder per WebDAV, nie überschreiben
- [ ] Modus automatisch (nach Thumbnail-Erzeugung) oder manuell (Button "Jetzt exportieren" mit Anzahl ausstehender Videos)
- [ ] Event "Thumbnail exportiert"; nächster Library-Scan erkennt die Datei als normales Sidecar

## Akzeptanzkriterien

- Ein im Test erneut hinzugefügter Re-Upload eines vorhandenen Anime-Videos wird nicht heruntergeladen; die Entscheidung
  ist mit Begründung sichtbar und lässt sich umkehren.
- Playlists ohne Duplikat-Kandidaten verursachen keine LLM-Anfragen.
- Nach einem manuellen Export zeigt die Bibliothek für die betroffenen Videos die exportierten Thumbnails als Sidecar.
