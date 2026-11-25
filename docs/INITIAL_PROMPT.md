
# Yotto

a webapp to manage my downloaded youtube-videos.

## Aktueller Stand

Ich habe aktuell 4 softwares/cronjobs laufen um meine youtube  bibliothek lokal zu backuppen und für mich verfügbar zu machen.


### 1: yt-backup

yt-backup ist ein einfaches script, welches eine reihe von playlists von mir (alle unlisted) mit yt-dlp herunterläd
Je nach playlist werden andere yt-dlp flags benutzt, andere Benamsung, andere Formate.
Am Ende landet alles in meiner Nextcloud, inklusive thumbnails, info.json, description etc
Wird alle 3 tage, nachts, per cronjob ausgeführt, auf meinem server
Bei Änderungen wird per SCN eine notification gesendet

siehe _references ordner für das script


### 2: tvc-youtube-playlists

tvc-youtube-playlists ist ein script welches per youtube API meine playlists durchgeht, die aktuellen videos darin ermittelt und diese in eine json file auf meiner nextcloud schreibt.
Immer eine neue json file wenn sich was ändert
Und außerdem werde ich bei gelöschten Videos per SCN notification darüber informiert
Wird jede nacht, per cronjob ausgeführt, auf meinem server

siehe _references ordner für das script
siehe /home/mike/Nextcloud/Backup/TVC/yt_favorites.json/ für die json files (und auch parallele ordner für die anderen)


### 3: sync-youtube-dl-viewer-data

Absolut minimales script, youtube-dl-viewer erzeugt Dateien welche die reihenfolge der videos in einer playlist definieren.
das hier wirft die in ein git repo und comitted/pushed sie

siehe _references ordner für das script
siehe _references/youtube-dl-viewer_order

### 4: youtube-dl-viewer

Das eigentlich Herzstück.
Programm liest mehrere Ordner mit Videodateien ein, und stellt die in einer Website zur Verfügung.
 - Die Videos können abgespielt werden, mit verschiedenen Modi (direkt, streaming, transcoding, ...)
 - Es gibt verschiedene Ansichten
Der nextcloud ordner ist jeweils direkt (readonly) in den container gemapped - da alles auf dem gleicehn server läuft

siehe ../youtube-dl-viewer/ für den Quellcode
siehe https://youtube-dl-viewer.zeugs.xyz/ für meine Live Instanz
siehe /home/mike/Nextcloud/Videos/ für meine Nextcloud
siehe _references/youtube-dl-viewer.sh für das script was den prod docker container startet, zusammen mit youtube-dl-viewer.runconf


### Zusammenspiel

Am Ende spielen die 3 scripte/cronjobs und youtube-dl-viewer zusammen.
Die Skripte besorgen die Daten, und informieren mich, während youtube-dl-viewerdas frontend bildet.


### Problem

Das ganze ist ein relativ wackeliges Konstrukt.
Ich bekomme nicht sonderlich gut mit wenn die skripte failen. und selbst wenn muss ich auf den server um das richtig zu debuggen.
Ich kann vieles nicht gut konfigurieren, alles ist in verschiedenen Skripten und Orte verteilt
Die UI von youtube-dl-viewer ist auch nicht sonderlich schön und funktioniert auf mobile effektiv gar nicht.
Außerdem sehen da einige debug/info unterseiten komplett anders aus und manche sind _extrem_ unperformant.

## Ziel

Ziel ist es eine Anwendung haben die alles vereint.
Sie kümmert sich um den Download der Videos, läd diese zu nextcloud hoch, informiert nutzer etc.
Sie fetched auch die playlists per API, erzeugt die TVC json's und informiert bei gelöschten videos (und dadurch hat die UI auch endlich die info welche videos gelöscht sind und kann das anzeigen)
Und sie bildet die UI da.
Alles auf einer technischen besseren Basis als die aktuelle Anwendung.
Im Grunde wollen wir alles von scratch neu schreiben, ohne Rücksicht auf die bestehende Architektur. Aber mit Blick auf bestehende Features.

## Features

### Web Ansicht Videos

Wir wollen eine Ansicht über Videos, Playlists wie bisher.
Auch von der UI so aufgebaut wie bisher (nur schöner/moderner, siehe unten).

### Playback

Wie bisher können wir playback über ffmpeg-transcode, seekable-raw-file, download, vlc-protocl-stream, original-webpage machen

### Konfiguration

Im Gegensatz zum bisherigen setup sollte man alles mögliche direkt aufdem Webinterface konfigurieren können.
Die playlists, nextcloud verbindung, yt-dlp config, yt-dlp pairs, etc etc

### Passwort

Die EINstellungen oben sind by default passwort protected.
Das PW wird beim ersten mal starten automatisch generiert, plain in der db gespeichert (dann kann ichs einfach ändern+auslesen) und einmal da geprinted.
Optional kann man im einstellungsseite auch ein allgemeines PW festlegen (oder sogar mehrere, und dann kann man pro account die playlists limitieren, aber nur passwörter man muss beim login kein username eingeben, wenn mehrere acocounts müssen die passwörter disjunkt sein und wir unterscheiden daran...)

### Generated Previews (ffmpeg)

Das preview feature aus youtube-dl-viewer muss enthalten sein.
inklusive dem anzeigen wenn man drüber hovered, und der timeline view.
sollte auch mit dem bestehenden cache files kompatibel sein, bzw gib mir ein kleines migrate script (weil die filenames aktuell relativ crazy sind -.-)

### Generated Thumbnails (ffmpeg)

Siehe previews oben, sollte auch funktionieren und auch mit cache kompaibel (bzw migrateable) sein
Cache infos sollten auch im admin bereich im web sichtbar gemacht werden (besser als in youtube-dl-viewer, da war das überladen und langsam und schlecht organisiert...)

### Live transcode with ffmpeg

Siehe feature aus youtube-dl-viewer, sollte auch gehen.
Für die ganzen backgroundy-jobs sollte es wie in youtube-dl-viewer ein job-managment heben das ich dann auch einsehen kann

### Custom themes

Das war ein feature in youtube-dl-viewer - brauchen wir nciht mehr, kann raus

### Themes

Brauchen wir nicht so stark wie in youtube-dl-viewer, ein light und ein dark theme reicht.

### Lokale vlc bridge (`VLC protocol link (local):`)

Das war ein feature in youtube-dl-viewer - brauchen wir nciht mehr, kann raus. Hat nur funktioniert wenn die video-dateien auch lokal verfügbar waren..

### Cache

Siehe oben, cache müssen wir vermutlich migrieren, aber wir wollen den auf jeden fall cnith von grund auf neu aufbauen - das dauert zu lange

### Downloading new videos

Effektiv wollen wir das yt-backup script integrieren, mit all seinen Features.
Also mit yt-dlp nach neuen videos suchen udn die runterladen, benutzung von archive files.
yt-dlp wird automatisch up-to-date gehalten und im container aktualisiert
SCN ist optional, und scn login daten werden btw auch nur einmal für alles konfiguriert
Das ganze soll mit beiden modi zurechtkommen, dem "normaleren" fall, wo wir ein ordner in den container mappen mit den videos und den updaten wir einfach (local mode).
Und unseren fall, wo wir nextcloud via webdav connecten und da dann die archive files runterladen und videos hochladen 
(oben fürs abspielen auflisten benutzen wir den gemappten nextcloud ordner, den wollen wir heir nciht benutzen, einerseits ist der nicht schreibbar, andererseits woleln wir hier davon unabhängig sein, und nextclodu will es auch nciht dass wir dateien direkt im dateisystem anlegen).

### Fetching playlist via API

Effektiv wolen wir auch tvc-youtube-playlists implementieren.
Also wir holen uns per playlist die video infos und senden SCNs raus
und wir speichern uns auch in unserer datenbank den letzten titel (bzw einfach die volle historie), ob die gelöscht wurden, etc etc

Konfigurations-mäßig stelle ich mir das so vor dass man allgemein eine Liste an "Playlists" hat, die man verwaltet, und darin hat man dann mehrere Module.
Man kann einstellen dass die Videos lokal irgendwo liegen und die dann in der Main UI zum Abspielen auftauchen sollen (mit all den anderen otpionen die dazugehören, wenn man das Modul an hat)
Und man einstellen dass die Videos automatisch heruntergeladen werden, via yt-dlp, mit setting von webdav backend etc (btw webdav backends am besten, wie scn, einmal irgendwo konfigurieren und hier nur referenzieren)
Und man kann das auto-fetching der playlist daten einstellen
Und die den youtube-dl-viewer_order git comitting da auch (repo ist eine einzige zentrale config)

### youtube-dl-viewer_order sync

Wie oben schon gesagt, man kann pro playlist einstellen dass wir unsere order comitten.
effektiv wird die in der DB sein.
Und initial sollte es die gleiche sein wie bei yt-dl-viewer


## Technik

Ziel das ganzen ist es eine go binary haben die sowohl eine REST api zur verfügung stellt, das streaming, und auch das frontend served.
Wir benutzen eine sqlite Datenbank, welche in einem gemappten volume leben wird (ich würde einfach wieder /app im container nach drausen mappen)

Das frontend wird im backend gebaut und mit allen daten geliefert (kein angular oder so das erst noch alles fetchen muss), benutze github.com/a-h/templ ( siehe ähnliches projekt ../ebook-db-webview )
Ich stelle mir vor dass wir den ganzen dom per templ bauen, mit genug javascript dass sich dann trotzdem alles gut anfühlt, aber durch das Backend-bauenn ist halt alle sehr snappy und schnell.
Bin ein fan davon dann an den html elementen die nötigen json daten einfach in ein attribut zus schreiben (`data-object="{...}"` -- aber halt nur wenns nicht zu viele daten sind..., wenn nicht halt andere tricks um da daten rein zu bekommen (e.g. script tags))
Vielleicht auch direkt am anfang überlegen wie wir unser javascript aufbauen sollen, um das ganze clean zu halten und spaghetti zu vermeiden, könenn ja trotzdem so ein mini-framework draus machen. auch nichts dagegen wenn das alles typescript ist (von mir aus auch im `make build` step dann das ts erstmal kompilieren)

Soll am Ende ein Docker container sein der alles enthält, so wie youtube-dl-viewer zuvor

braucht .gitea/workflow zum bauen+deployen (siehe ähnliches projekt ../ebook-db-webview/.gitea/workflows/build_and_deploy.yml)

Benutze https://git.blackforestbytes.com/BlackForestBytes/goext als allgemeine common-stuff bibliothek, 
schau dir besonders langext, cmdext, exerr, mathext, syncext, fsext, enums, dataext, sq, etc an
ist auch gemounted in ../../bfb/goext wenn du was ändern willst (sag mir das dann aber, ich muss das taggen+pushen)
(am besten am anfang einmal go.mod schreiben und mir sagen ich soll das mit go-get fetchen, du solltest da keine rechte haben, oder benutz  den token aus gt)

Benutze https://git.blackforestbytes.com/BlackForestBytes/go-scn für scn nachrichten 
(am besten am anfang einmal go.mod schreiben und mir sagen ich soll das mit go-get fetchen, du solltest da keine rechte haben, oder benutz  den token aus gt)



## UI

An der UI der Hauptansicht lannst du dich - vom Layout - bei youtube-dl-viewer orientieren, die Grid ansicht etc ist schon ok.

ABER: das ganze sollte besser aussehen, moderner.
Kein Tailwind!
Handgeschriebenes css
Obwohl ich oben modern geschrieben habe sollte es eine kompakte UI sein, kein unnötiger schnickschnack und schon gar keine großern paddings, whitespaces etc. Das ganze hat funktionalität im vordergrund und soll eher informations-dicht sein

Die ganze Admin/konfigurations-Seiten sind dir komplett überlassen, die sind schreklich im bestehenden Projekt und da musst du dir kein vorbild daran nehmen

## Mobile

Ein ganz grausiger punkt ist die aktuelle mobile ansicht (oder das fehlen dieser).
Am Ende soll yotto auch mobil funktionieren, gut aussehen, bedienbar sein etc.
Gilt aber primär für die Video ansicht - einstellungen etc müssen nicht extrem optimiert werden (könenn gerne "usable" sein, aber halt nicht zu viel aufwan reinstecken dass es auch schön ist)


## Logo of yotto

looks like youtube logo, the "Y" and first "T" are upppercase, the rest lowercase "YoTto", like in youtube logo.
teh yt badge is also in front, but teh arrow is pointing down and has a line below it, so it looks kinda like a download icon


-------------------------------------------------------------------


Womit mir anfangen:
Erstmal noch nichts implementieren.
Nimm dir die Zeit alle Referenzprojekte und Dependencies anzusehen.
Ist alle sklar wie wir es implementieren wollen, habe ich Dinge übersehen die es da drin gibt und die auch hier rein müssen, oder gibt es offensichtliche Dinge die wir in yotto direkt einplanen sollten?
Fang an in ./docs/ das ganez zu planen leg eine PLAN.md an und splitte alles in meilensteine (mit ihren eigenen MILESTONE.md)
leg auch eine intiale CLAUDE:md an und falls es sschon was gibt skills
Und zuletzt auch eine INITIIAL_OVERVIEW.md welche mir eine _kurze_ (!) Übersicht über deinen implementierungsplan gibt, technologien, schritte, seiten und features.
Und damit wir über die UI reden können, mach da gerne ein artifact/prototype für mich um da sganze mal grob zu bewerten

Du kannst deine Zwischenschritte gerne comitten