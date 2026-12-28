# Docker Hub
DOCKER_NAME=mikescher/yotto

NAMESPACE=$(shell git rev-parse --abbrev-ref HEAD)
HASH=$(shell git rev-parse HEAD)

# private key with read access to the goext repository, passed to docker build as BuildKit secret
DEPS_KEY ?= .secrets/deps-key

GOLANGCI_LINT_VERSION=v2.15.0
LINTER_BIN=./_build/tools/golangci-lint_$(GOLANGCI_LINT_VERSION)

TEMPL_VERSION=v0.3.1001
TEMPL_BIN=./_build/tools/templ_$(TEMPL_VERSION)

export GOPRIVATE=git.blackforestbytes.com/*

.PHONY: run build build-only generate enums ids templ templ-setup assets fmt dgi test test-output \
        lint lint-setup tscheck docker push run-docker-local

run: build
	mkdir -p _run-data
	CONF_NS=local-host _build/yotto serve

build: dgi generate fmt build-only

build-only:
	mkdir -p _build
	rm -f ./_build/yotto
	go build -buildvcs=false -o _build/yotto ./cmd/yotto

generate: enums ids templ assets

enums:
	@for d in ./*/ ; do if [ -f "$$d/enums.go" ]; then (cd "$$d" && go generate enums.go); fi; done

ids:
	@for d in ./*/ ; do if [ -f "$$d/ids.go" ]; then (cd "$$d" && go generate ids.go); fi; done

templ-setup:
	@mkdir -p "_build/tools"
	@[ -f $(TEMPL_BIN) ] || { GOBIN="$(CURDIR)/_build/tools/.templ" go install github.com/a-h/templ/cmd/templ@$(TEMPL_VERSION) && mv "_build/tools/.templ/templ" $(TEMPL_BIN) && rm -rf "_build/tools/.templ"; }

templ: templ-setup
	$(TEMPL_BIN) generate -path ./views

assets:
	go run ./_gen/assets

fmt: templ-setup
	go fmt ./...
	$(TEMPL_BIN) fmt ./views

dgi:
	@_data/dgi.sh

test: dgi generate
	go test ./...

test-output: build
	_data/test-output.sh

lint-setup:
	@mkdir -p "_build/tools"
	@[ -f $(LINTER_BIN) ] || { curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/HEAD/install.sh | sh -s -- -b "_build/tools/.golangci" $(GOLANGCI_LINT_VERSION) && mv "_build/tools/.golangci/golangci-lint" $(LINTER_BIN) && rm -rf "_build/tools/.golangci"; }

lint: dgi generate lint-setup
	$(LINTER_BIN) run ./... --timeout 180s

tscheck:
	npx --yes -p typescript@5 tsc --noEmit -p tsconfig.json

docker: dgi
	@[ -f "$(DEPS_KEY)" ] || { echo "missing deploy key for goext at $(DEPS_KEY) (set DEPS_KEY=...)" >&2; exit 1; }
	DOCKER_BUILDKIT=1 docker build \
		--secret id=deps_key,src="$(DEPS_KEY)" \
		-t "$(DOCKER_NAME):$(HASH)" \
		-t "$(DOCKER_NAME):$(NAMESPACE)-latest" \
		-t "$(DOCKER_NAME):latest" \
		.

push:
	docker image push "$(DOCKER_NAME):$(HASH)"
	docker image push "$(DOCKER_NAME):$(NAMESPACE)-latest"
	docker image push "$(DOCKER_NAME):latest"

run-docker-local: docker
	mkdir -p _run-data/docker/app _run-data/docker/cache
	docker run --rm --init \
		--env "CONF_NS=local-docker" \
		--volume "$(CURDIR)/_run-data/docker/app:/app" \
		--volume "$(CURDIR)/_run-data/docker/cache:/cache" \
		--publish "127.0.0.1:8080:80" \
		$(DOCKER_NAME):latest

download-prod-db:
	ssh mscom -t 'sudo docker stop yotto_dckr ; [ -f /home/janitor/yotto_cp.db ] && sudo rm -v /home/janitor/yotto_cp.db ; ls /var/docker/yotto/ ; sudo cp -v /var/docker/yotto/yotto.db /home/janitor/yotto_cp.db ; sudo chown 1000:1000 /home/janitor/yotto_cp.db ; sudo docker start yotto_dckr ; echo done'
	scp mscom:/home/janitor/yotto_cp.db "./_copy-live/yotto_cp_$(shell date +%Y%m%d_%H%M%S ).db"
	ssh mscom -t 'rm /home/janitor/yotto_cp.db'
