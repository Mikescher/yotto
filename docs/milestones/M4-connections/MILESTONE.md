# M4 – Verbindungen & Benachrichtigungen

**Status:** offen · **Abhängigkeiten:** M2

## Ziel

Externe Dienste werden einmal zentral konfiguriert und überall referenziert. Fehler und Statuswechsel aller Jobs
landen zuverlässig beim Nutzer. Damit ist das Hauptproblem "ich merke nicht, wenn etwas kaputt ist" gelöst.

## Aufgaben

- [ ] Migration: `connections`
- [ ] Typen: WebDAV (URL, Benutzer, App-Passwort), SCN (Key, Default-Kanal, Sendername), Git (Remote, Branch, SSH-Key),
      YouTube Data API (API-Key), LLM/OpenAI (API-Key, Modell)
- [ ] Verwaltung → Verbindungen: anlegen/bearbeiten, "Testen" (PROPFIND / Testnachricht / `git ls-remote` / 1 API-Call /
      Mini-Prompt), Anzeige "verwendet von …"
- [ ] `services/webdav`: PROPFIND (Depth 1), GET (stream), PUT (stream, mit MKCOL für fehlende Ordner), Retry mit Backoff
- [ ] `services/notify` auf `goext/scn`: Kanäle (`YT-DL`, `YT-TVC`, `YOTTO`), deterministische `MessageID` für Retries,
      Versand als kleiner Job (überlebt kurze Ausfälle), Dry-Run beachten
- [ ] Status-Logik: SCN bei ok→fehler und fehler→ok je Modul/Task, nicht bei jedem Fehlschlag
- [ ] "Überfällig"-Erkennung pro Schedule (kein Erfolg seit N Intervallen) → Status rot + einmalige SCN
- [ ] Übersicht: Gesundheitsmatrix Playlists × Module, Problemliste mit Ursache
- [ ] Order-Push (M3) auf Git-Verbindung umstellen

## Akzeptanzkriterien

- Alle Verbindungen lassen sich im UI testen; ein falsches Passwort ergibt eine verständliche Fehlermeldung.
- Ein absichtlich kaputter Job erzeugt genau eine Fehler-SCN und nach Reparatur genau eine Recovery-SCN.
