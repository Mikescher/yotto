#!/bin/bash
# Host start script, deployed as /var/docker/__run/yotto.sh (called by the CI deploy step).
# Library folders are mounted read-only; yotto only writes to /app and /cache.

set -o nounset

name="yotto_dckr"

image="registry.blackforestbytes.com/mikescher/yotto:latest"

docker pull "$image" || exit 1

docker stop "$name"

docker rm "$name"

docker run \
       --detach \
       --init \
       --publish "127.0.0.1:9322:80" \
       --name "$name" \
       --restart unless-stopped \
       --network main_bridge \
       --env "CONF_NS=production" \
       --env "TZ=Europe/Berlin" \
       --volume "/var/docker/yotto:/app:rw" \
       --volume "/media/youtube-dl-viewer-cache:/cache:rw" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Favorites:/data/Youtube/Favorites:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Shorts:/data/Youtube/Shorts:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/VBT:/data/Youtube/VBT:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Demos:/data/Youtube/Demos:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Talks:/data/Youtube/Talks:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/SRL:/data/Youtube/SRL:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Anime:/data/Youtube/Anime:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Musik:/data/Youtube/Musik:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Kids:/data/Youtube/Kids:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/DrachenDoku:/data/Youtube/DrachenDoku:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Coldmirror/HP:/data/Youtube/Coldmirror/HP:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Coldmirror/StarStarSpace:/data/Youtube/Coldmirror/StarStarSpace:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Coldmirror/Japanoschlampen:/data/Youtube/Coldmirror/Japanoschlampen:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Coldmirror/HarryPodcast:/data/Youtube/Coldmirror/HarryPodcast:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/AvA/Main:/data/Youtube/AvA/Main:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/AvA/Minecraft:/data/Youtube/AvA/Minecraft:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/AvA/Shorts:/data/Youtube/AvA/Shorts:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Playlists/Code MENT:/data/Youtube/Playlists/Code MENT:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Playlists/Hellsing Ultimate Abridged:/data/Youtube/Playlists/Hellsing Ultimate Abridged:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Playlists/Kill la Kill Parody Shorts:/data/Youtube/Playlists/Kill la Kill Parody Shorts:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Playlists/SAO Abridged:/data/Youtube/Playlists/SAO Abridged:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Playlists/Yu-Gi-Oh The Abridged Series:/data/Youtube/Playlists/Yu-Gi-Oh The Abridged Series:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/Manhunt:/data/Youtube/Manhunt:ro" \
       --volume "/media/filecloud/data/Mikescher/files/Videos/Youtube/IT-Praxis Dr. Bauer:/data/Youtube/IT-Praxis Dr. Bauer:ro" \
       "$image"
