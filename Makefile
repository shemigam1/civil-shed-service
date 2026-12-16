# Load local settings from .env (see .env.example) and pass them to commands.
-include .env
export

# ==================================================================================== #
# HELPERS
# ==================================================================================== #

## help: print this help message
.PHONY: help
help:
	@echo 'Usage:'
	@sed -n 's/^##//p' ${MAKEFILE_LIST} | column -t -s ':' |  sed -e 's/^/ /'


# ==================================================================================== #
# QUALITY CONTROL
# ==================================================================================== #

# Pinned so CI only changes when we choose to upgrade.
STATICCHECK_VERSION = v0.8.2
GOVULNCHECK_VERSION = v1.11.0

## audit: run quality control checks
.PHONY: audit
audit: test sqlc/check
	go mod tidy -diff
	go mod verify
	test -z "$(shell gofmt -l .)" 
	go vet ./...
	go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) -checks=all,-ST1000,-U1000 ./...
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

## test: run all tests
.PHONY: test
test:
	go test -race -buildvcs ./...

## test/cover: run all tests and display coverage
.PHONY: test/cover
test/cover:
	go test -v -race -buildvcs -coverprofile=/tmp/coverage.out ./...
	go tool cover -html=/tmp/coverage.out


# ==================================================================================== #
# DEVELOPMENT
# ==================================================================================== #

## tidy: tidy modfiles and format .go files
.PHONY: tidy
tidy:
	go mod tidy -v
	go fix ./...
	go fmt ./...

## certs: create local HTTPS certificates with mkcert (run `mkcert -install` once first)
.PHONY: certs
certs:
	@command -v mkcert >/dev/null || { echo "mkcert not installed: brew install mkcert"; exit 1; }
	@mkdir -p .certs
	mkcert -cert-file .certs/dev.pem -key-file .certs/dev-key.pem \
		localhost 127.0.0.1 ::1 \
		"$$(scutil --get LocalHostName 2>/dev/null || hostname -s).local" \
		$$(ipconfig getifaddr en0 2>/dev/null)
	@echo "Phone testing: copy \"$$(mkcert -CAROOT)/rootCA.pem\" to the phone and trust it."

## build: build the cmd/api application
.PHONY: build
build:
	go build -o=/tmp/bin/api ./cmd/api
	
## run: run the cmd/api application
.PHONY: run
run: build
	/tmp/bin/api

AIR_VERSION = v1.67.5

## run/live: run the application with reloading on file changes (settings in .air.toml)
.PHONY: run/live
run/live:
	go run github.com/air-verse/air@$(AIR_VERSION)


# ==================================================================================== #
# DATABASE
# ==================================================================================== #

GOOSE_VERSION = v3.30.2
GOOSE = go run github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION) -dir=./internal/migrations postgres "$${DB_DSN}"

## db/up: start the local Postgres container
.PHONY: db/up
db/up:
	docker compose up -d --wait postgres

## db/down: stop the local Postgres container (data is kept)
.PHONY: db/down
db/down:
	docker compose down

## db/psql: open a psql shell on the local database
.PHONY: db/psql
db/psql:
	docker compose exec postgres psql -U civilshed -d civilshed


# ==================================================================================== #
# SQL MIGRATIONS (goose)
# ==================================================================================== #

## migrations/new name=$1: create a new SQL migration
# goose's placeholder (SELECT 'up SQL query') is valid SQL, so a server running
# under air would apply it the moment the file appears and the real migration
# would never run. Replace it with a call that fails until the file is edited.
.PHONY: migrations/new
migrations/new:
	@test -n "${name}" || { echo "usage: make migrations/new name=create_things"; exit 1; }
	go run github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION) -dir=./internal/migrations -s create ${name} sql
	@f=$$(ls -t internal/migrations/*.sql | head -1); \
	  perl -pi -e "s/^SELECT 'up SQL query';/SELECT write_this_migration_before_applying_it();/; s/^SELECT 'down SQL query';/SELECT write_this_migration_before_applying_it();/" "$$f"; \
	  echo "Created $$f (it won't apply until you replace the placeholder)"

## migrations/up: apply all pending migrations
.PHONY: migrations/up
migrations/up:
	$(GOOSE) up

## migrations/down: roll back the most recent migration
.PHONY: migrations/down
migrations/down:
	$(GOOSE) down

## migrations/goto version=$1: migrate up or down to a specific version
.PHONY: migrations/goto
migrations/goto:
	$(GOOSE) goto ${version}

## migrations/status: show which migrations are applied
.PHONY: migrations/status
migrations/status:
	$(GOOSE) status


# ==================================================================================== #
# SQLC (per-module query code, see sqlc.yaml)
# ==================================================================================== #

SQLC_VERSION = v1.31.1
SQLC = go run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION)

# sqlc errors out when no module is configured, so skip until the first one is.
SQLC_HAS_MODULES = grep -qE '^[[:space:]]*-[[:space:]]+name:' sqlc.yaml

## sqlc: generate Go code from each module's queries
.PHONY: sqlc
sqlc:
	@if $(SQLC_HAS_MODULES); then $(SQLC) generate; else echo "sqlc: no modules in sqlc.yaml yet, nothing to generate"; fi

## sqlc/check: fail if generated code is out of date with the queries or migrations
.PHONY: sqlc/check
sqlc/check:
	@if $(SQLC_HAS_MODULES); then $(SQLC) diff; else echo "sqlc: no modules in sqlc.yaml yet, nothing to check"; fi
