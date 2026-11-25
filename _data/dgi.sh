#!/bin/bash

{
    printf 'VCSTYPE=%s\n'    'git'
    printf 'BRANCH=%s\n'     "$(git rev-parse --abbrev-ref HEAD 2>/dev/null || true)"
    printf 'HASH=%s\n'       "$(git rev-parse HEAD 2>/dev/null || true)"
    printf 'VERSION=%s\n'    "$(git describe --tags --always --dirty 2>/dev/null || true)"
    printf 'COMMITTIME=%s\n' "$(git log -1 --format=%cd --date=iso 2>/dev/null || true)"
    printf 'REMOTE=%s\n'     "$(git config --get remote.origin.url 2>/dev/null || true)"
} > DOCKER_GIT_INFO.tmp

mv DOCKER_GIT_INFO.tmp DOCKER_GIT_INFO
