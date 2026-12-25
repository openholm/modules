# Docker-only toolchain: the host needs only Docker and git.
GO_IMAGE := golang:1.26.11-alpine3.23
REPO := $(notdir $(CURDIR))
ARGS ?=

# The repo alone, without a Go workspace. A workspace of several repos sets GO_MOUNTS, GO_DIR and GO_WORK in
# ../local.mk, which is not part of any repo (CONTRIBUTING.md).
GO_MOUNTS = -v $(CURDIR):/w/$(REPO)
GO_DIR = /w/$(REPO)
GO_WORK = off
-include ../local.mk

# nodynamic: the core's WebP codec never loads a system libwebp.
DOCKER_GO_FLAGS = --rm \
	$(GO_MOUNTS) \
	-v openholm-gomod:/go/pkg/mod \
	-v openholm-gocache:/root/.cache/go-build \
	-w $(GO_DIR) \
	-e CGO_ENABLED=0 \
	-e GOFLAGS=-tags=nodynamic \
	-e GOWORK=$(GO_WORK)
DOCKER_GO = docker run $(DOCKER_GO_FLAGS) $(GO_IMAGE)
# Postgres for make test-pg, as in the core's make test-pg.
PG_IMAGE := postgres:17-alpine

# The modules' admin extensions build with the toolchain of the core checkout beside this repo (../core), in the
# core's Node image and its admin node_modules volume, at the paths the core's own runs use.
NODE_IMAGE := node:24.22.3-alpine3.24
DOCKER_NODE = docker run --rm \
	-v $(abspath $(CURDIR)/..):/w/openholm \
	-v openholm-admin-nm:/w/openholm/core/admin/node_modules \
	-v openholm-pnpm:/pnpm-store \
	-w /w/openholm/$(REPO) \
	-e CI=true \
	-e COREPACK_HOME=/pnpm-store/corepack \
	-e COREPACK_ENABLE_DOWNLOAD_PROMPT=0 \
	-e pnpm_config_store_dir=/pnpm-store/store \
	$(NODE_IMAGE)
# The core's admin toolchain and its API types (git-ignored in the core: generated from its OpenAPI document, which
# make openapi in the core writes first).
CORE_TOOLS = (cd ../core/admin && corepack enable && pnpm install --frozen-lockfile --silent && pnpm --silent gen)

.PHONY: test test-go test-admin test-pg admin
# make test runs the Go tests and the admin extensions' checks; make test ARGS="-run TestX ./forms/" narrows the go
# test run and leaves the admin out.
test: test-go
	$(if $(ARGS),,$(MAKE) test-admin)

test-go:
	$(DOCKER_GO) sh -c 'go vet ./... && go test $(if $(ARGS),$(ARGS),./...)'

# Type check, Vitest and the stale-build check of every <module>/admin (scripts/admin.sh).
test-admin:
	@docker volume create openholm-admin-nm >/dev/null
	@docker volume create openholm-pnpm >/dev/null
	$(MAKE) -C ../core openapi
	$(DOCKER_NODE) sh -c '$(CORE_TOOLS) && sh scripts/admin.sh test'

# make admin builds every <module>/admin into its dist, which the module embeds: commit it with the sources.
admin:
	@docker volume create openholm-admin-nm >/dev/null
	@docker volume create openholm-pnpm >/dev/null
	$(MAKE) -C ../core openapi
	$(DOCKER_NODE) sh -c '$(CORE_TOOLS) && sh scripts/admin.sh build'

# The Go tests on Postgres, as the core's make test-pg: a throwaway postgres container on a private network, and
# OPENHOLM_TEST_POSTGRES_URL, with which every test database is a fresh schema. Names are unique per run; the container and
# the network are removed afterwards, also when the tests fail or the run is interrupted. make test-pg ARGS="./forms/"
# narrows the run.
test-pg:
	@pg=openholm-pg-$(REPO)-$$$$; \
	trap 'docker rm -f $$pg >/dev/null 2>&1; docker network rm $$pg >/dev/null 2>&1' EXIT; trap 'exit 130' INT TERM HUP; \
	docker network create $$pg >/dev/null || exit 1; \
	docker run -d --rm --name $$pg --network $$pg --tmpfs /var/lib/postgresql/data \
		-e POSTGRES_USER=openholm -e POSTGRES_PASSWORD=openholm -e POSTGRES_DB=openholm $(PG_IMAGE) \
		-c max_connections=400 -c fsync=off -c synchronous_commit=off -c full_page_writes=off >/dev/null || exit 1; \
	i=0; until docker exec $$pg pg_isready -q -h 127.0.0.1 -U openholm -d openholm; do \
		i=$$((i+1)); [ $$i -gt 120 ] && { echo "postgres did not start" >&2; exit 1; }; sleep 0.5; done; \
	docker run $(DOCKER_GO_FLAGS) --network $$pg -e OPENHOLM_TEST_POSTGRES_URL="postgres://openholm:openholm@$$pg:5432/openholm?sslmode=disable" \
		$(GO_IMAGE) go test $(if $(ARGS),$(ARGS),./...)
