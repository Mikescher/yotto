# Fortschritt (autonomer Lauf M0–M8)

Orchestrator-Protokoll. Nach jedem Sub-Agent ein Eintrag. Bei Neustart hier weitermachen.

Paketplan:
- M0: a) Build/Docker/CI/DB/HTTP/Auth · b) Frontend-Basis
- M1: a) Playlists + Scanner · b) Bibliothek-UI · c) Watch + Wiedergabe + runconf-Import
- M2: a) Job-System · b) Änderungslog/Übersicht · c) Medien · d) Cache-Seite + migrate-cache
- M3 · M4 · M5: a) Sync/Reihenfolge/TVC-Export b) Historien-Import + UI · M6: a) yt-dlp + Tasks b) Import
- M7: a) Auto-Dedup b) Thumbnail-Export · M8
- Nach jedem Meilenstein: Review-Agent.

## Log

### M0a – Backend-Gerüst · ccd0188
- Build/Makefile/Generatoren, Docker + CI, SQLite + Migrationsrunner (0001), Session-Login, CSRF, Rate-Limit, reset-password, /api/health.
- Geprüft: build/test/lint grün, make run + curl-Login, Docker-Build mit vendorter goext-Kopie.
- Offen: CI braucht Secret `GOEXT_DEPS_KEY`; Deploy erwartet `/var/docker/__run/yotto.sh`. 11 DECISIONS-Einträge.

### M0b – Frontend-Basis · 542da6b
- Layout (Top-Bar, Admin-Rail/Drawer, Footer mit Timings), Logo/Favicon, CSS-Tokens Light/Dark, TS-Kern (Registry, Props, Fetch/CSRF, Prefs, Theme, Dropdown/Bottom-Sheet, Toasts, swap).
- Geprüft im Browser (Light/Dark/390px), build/test/lint/tscheck grün. M0 auf "fertig".
- Offen: CI-Deploy nicht prüfbar; `window.yotto`-Debug-Handle (Review entscheidet). 6 DECISIONS-Einträge.

### M0 Review · 3a827cd
- Behoben: Sliding-Session-Cookie, CSRF via Sec-Fetch-Site (Proxy-fest), Open-Redirect-Lücken, Migrations-Lock, busy_timeout zuerst, 404 mit Middleware, window.yotto entfernt.
- Bewusst nicht geändert (DECISIONS): Passwort-Lookup nicht timing-safe, Fehlversuchszähler pro IP wird bei Erfolg zurückgesetzt.
- M0 fertig.

