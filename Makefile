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

.PHONY: test test-pg
# make test ARGS="-run TestX ./forms/" narrows the go test run.
test:
	$(DOCKER_GO) sh -c 'go vet ./... && go test $(if $(ARGS),$(ARGS),./...)'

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
