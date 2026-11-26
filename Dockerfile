# syntax=docker/dockerfile:1

FROM golang:1-trixie AS builder

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates make git openssh-client && \
    rm -rf /var/lib/apt/lists/*

ENV GOPRIVATE="git.blackforestbytes.com/*"
RUN git config --global url."ssh://git@git.blackforestbytes.com/".insteadOf "https://git.blackforestbytes.com/"

WORKDIR /build

COPY go.mod go.sum ./
COPY _data/known_hosts ./_data/known_hosts

# The goext deploy key is only mounted for this step (BuildKit secret) and never stored in a layer.
RUN --mount=type=secret,id=deps_key,required=true \
    GIT_SSH_COMMAND="ssh -i /run/secrets/deps_key -o IdentitiesOnly=yes -o UserKnownHostsFile=/build/_data/known_hosts" \
    go mod download

COPY . /build

# DOCKER_GIT_INFO comes from the build context (make docker runs make dgi), .git is not part of the context
RUN make generate build-only

FROM denoland/deno:bin-2.9.8 AS deno

FROM debian:trixie-slim

RUN apt-get update && \
    apt-get install -y --no-install-recommends ffmpeg python3 git openssh-client ca-certificates tzdata && \
    rm -rf /var/lib/apt/lists/*

COPY --from=deno /deno /usr/local/bin/deno
COPY --from=builder /build/_build/yotto /usr/local/bin/yotto

ENV CONF_NS=production
# cron times, TVC file names and the order file stamps are local time, like the legacy scripts
ENV TZ=Europe/Berlin

WORKDIR /app

VOLUME ["/app", "/cache"]

EXPOSE 80

ENTRYPOINT ["/usr/local/bin/yotto"]
CMD ["serve"]
