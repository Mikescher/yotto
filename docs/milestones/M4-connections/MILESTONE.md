# M4 – Verbindungen & Benachrichtigungen

**Status:** fertig · **Abhängigkeiten:** M2

## Ziel

Externe Dienste werden einmal zentral konfiguriert und überall referenziert. Fehler und Statuswechsel aller Jobs
landen zuverlässig beim Nutzer. Damit ist das Hauptproblem "ich merke nicht, wenn etwas kaputt ist" gelöst.

## Aufgaben

- [x] Migration: `connections` (+ `status_states` für die Status-Logik) – `0009_connections.sql`
- [x] Typen: WebDAV (URL, Benutzer, App-Passwort), SCN (Key, Default-Kanal, Sendername, Server-URL), Git (Remote, Branch,
      SSH-Key, erzeugbar), YouTube Data API (API-Key, Basis-URL), LLM/OpenAI (API-Key, Modell, Basis-URL) – `services/connections`
- [x] Verwaltung → Verbindungen: anlegen/bearbeiten/löschen (gesperrt, solange verwendet), "Speichern & testen" (PROPFIND /
      Testnachricht / `git ls-remote` / 1 API-Call / Mini-Prompt) mit verständlichen Fehlermeldungen, Anzeige "verwendet von …";
      Secrets werden nie angezeigt (leeres Feld = unverändert) und nie in Events geschrieben
- [x] `services/webdav`: PROPFIND (Depth 0/1), GET (stream), PUT (stream, mit MKCOL für fehlende Ordner), DELETE, MOVE, Retry mit
      Backoff, Dry-Run (Schreiboperationen nur protokolliert)
- [x] `services/notify` auf `goext/scn` (Request-Format und Fehlertypen; Versand über `services/scnapi` mit konfigurierbarer
      Server-URL): Kanäle (`YT-DL`, `YT-TVC`, `YOTTO`), deterministische `MessageID` für Retries, Versand als Job `notify.send`
      (Retry ~5 min, überlebt kurze Ausfälle), Dry-Run beachten
- [x] Status-Logik: SCN bei ok→fehler und fehler→ok je Modul/Task, nicht bei jedem Fehlschlag (`status_states`, überlebt Neustarts;
      Job-Typen mit `ReportStatus`, sonst `notify.Report`)
- [x] "Überfällig"-Erkennung pro Schedule (kein Erfolg seit N Intervallen, N in den Einstellungen) → Status rot + einmalige SCN,
      Entwarnung beim nächsten Erfolg
- [x] Übersicht: Gesundheitsmatrix Playlists × Module (überfällige Modul-Zeitpläne rot), Problemliste mit Ursache
      (überfällige Zeitpläne, fehlerhafte Status, fehlende SCN-Verbindung); Zeitpläne in den Einstellungen mit "überfällig"
- [x] Order-Push (M3) auf Git-Verbindung umstellen (Einstellung "Git-Verbindung"; die M3-Einstellungen werden beim Start in
      eine Verbindung "Order-Repo" übernommen)
- [x] Clients für M5/M7: `services/youtube` (`playlistItems.list`, `videos.list`, Paginierung, Quota-Zähler) und
      `services/llm` (Chat Completions mit JSON-Schema-Antwort)

## Akzeptanzkriterien

- Alle Verbindungen lassen sich im UI testen; ein falsches Passwort ergibt eine verständliche Fehlermeldung.
  → verifiziert: Tests je Typ gegen httptest-Fakes bzw. lokales Bare-Repo inkl. falscher Zugangsdaten
  (`services/connections`, `api/connections_test.go`); im Browser WebDAV ("Benutzername oder Passwort falsch." → nach
  Korrektur "Verbunden: 2 Einträge") und SCN gegen einen lokalen Fake geprüft.
- Ein absichtlich kaputter Job erzeugt genau eine Fehler-SCN und nach Reparatur genau eine Recovery-SCN.
  → verifiziert: `services/notify` `TestFailureAndRecoveryNotifyOnce` (SCN-Fake zählt Nachrichten, auch über einen Neustart),
  `TestOverdue` für überfällige Zeitpläne.
