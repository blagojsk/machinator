# Go needs no build system; this file only names the commands typed most often.

BUILDFLAGS = -trimpath -ldflags "-s -w"
GOBIN    ?= $(shell go env GOBIN)
INSTALLDIR = $(if $(GOBIN),$(GOBIN),$(shell go env GOPATH)/bin)
# Named so a contributor who has not installed the CLI can run
# `make specs-check OPENSPEC='npx -y @fission-ai/openspec@1.13.0'`.
OPENSPEC ?= openspec

.PHONY: check quick heavy release-lookup site-check columns gofmt-check staticcheck test-all ops build linux \
	install test vet fmt clean install-check specs-check compose-local goreleaser-check

TOOLS := $(CURDIR)/.tools

# A test Postgres named and ported from this tree's path, so two trees never share one.
SLOT := $(shell printf '%s' "$(CURDIR)" | cksum | awk '{print $$1 % 900}')
TEST_PG := machinator-gate-pg-$(SLOT)
TEST_PG_PORT := $(shell echo $$((32000 + $(SLOT))))

# Every gate, as GitHub runs only the release build and its own security checks:
# `mkdir -p logs && make check > logs/check.log 2>&1`, in the background.
# The quick checks run first, outside the gate lock.
check: quick
	standards/scripts/gate-lock.sh $(MAKE) heavy

quick: gofmt-check vet staticcheck goreleaser-check specs-check ops release-lookup site-check columns

release-lookup:
	.github/scripts/test-release-tag.sh
	standards/scripts/test-next-version.sh
	.github/scripts/test-check-module-path.sh
	.github/scripts/check-module-path.sh

site-check:
	.github/scripts/test-check-site.sh
	.github/scripts/check-site.sh

columns:
	standards/scripts/check-columns.sh

heavy:
	go build ./...
	GOBIN="$(TOOLS)" go install golang.org/x/vuln/cmd/govulncheck@v1.9.0
	"$(TOOLS)/govulncheck" ./...
	GOOS=linux "$(TOOLS)/govulncheck" ./...
	$(MAKE) install-check test-all
	deploy/compose_role_test.sh

# The release ships linux, so the linux-only files are analysed too.
staticcheck:
	GOBIN="$(TOOLS)" go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
	"$(TOOLS)/staticcheck" ./...
	GOOS=linux "$(TOOLS)/staticcheck" ./...

goreleaser-check:
	GOBIN="$(TOOLS)" go install github.com/goreleaser/goreleaser/v2@v2.20.6
	"$(TOOLS)/goreleaser" check
	.github/scripts/test-check-build-info.sh
	.github/scripts/test-check-goreleaser.sh
	.github/scripts/check-goreleaser.sh

gofmt-check:
	@unformatted="$$("$$(go env GOROOT)/bin/gofmt" -l .)" || exit 1; \
	if [ -n "$$unformatted" ]; then echo "gofmt would rewrite:"; echo "$$unformatted"; exit 1; fi

# Every package, internal/e2e included, against one throwaway Postgres removed with its volume.
test-all:
	docker rm -fv $(TEST_PG) > /dev/null 2>&1 || true
	docker run -d --name $(TEST_PG) --tmpfs /var/lib/postgresql -e POSTGRES_PASSWORD=postgres \
		-p 127.0.0.1:$(TEST_PG_PORT):5432 postgres:19-alpine > /dev/null
	trap 'docker rm -fv $(TEST_PG) > /dev/null' EXIT; \
	for _ in $$(seq 60); do docker exec $(TEST_PG) pg_isready -h 127.0.0.1 -U postgres > /dev/null 2>&1 && break; sleep 0.5; done; \
	MACHINATOR_TEST_DATABASE_URL='postgres://postgres:postgres@127.0.0.1:$(TEST_PG_PORT)/postgres?sslmode=disable' \
		go test -race -count=1 -timeout 25m ./...

# Every tracked shell script, found by its shebang, the workflows and the backup units.
# standards/scripts/*.sh pass shellcheck as they are, so nothing is excluded.
SHELL_SCRIPTS = git ls-files | while IFS= read -r f; do \
	[ -f "$$f" ] && [ ! -L "$$f" ] && head -n 1 "$$f" | grep -aqE '^\#!(/usr/bin/env |/bin/)(ba)?sh' && echo "$$f"; \
	done

ops:
	shellcheck -x -S warning $$($(SHELL_SCRIPTS))
	actionlint -shellcheck="shellcheck -S warning"
	deploy/hub-backup/test-units
	deploy/hub-backup/test-units-broken

# mach is a symlink, not a second binary: internal/cli.Program follows argv[0],
# so one build serves both names.
build:
	go build $(BUILDFLAGS) -o machinator .
	ln -sf machinator mach

# The agent and the hub run on Linux servers; build both common targets.
linux:
	GOOS=linux GOARCH=amd64 go build $(BUILDFLAGS) -o dist/machinator-linux-amd64 .
	GOOS=linux GOARCH=arm64 go build $(BUILDFLAGS) -o dist/machinator-linux-arm64 .

# Builds a linux binary for this host's own architecture and a local image from it, tagged
# "local" rather than pulled from ghcr.io, then brings db and hub up against that image.
compose-local:
	GOOS=linux GOARCH=$$(go env GOARCH) go build $(BUILDFLAGS) -o dist/machinator-linux-$$(go env GOARCH) .
	docker build --build-arg TARGETARCH=$$(go env GOARCH) -t ghcr.io/blagojsk/machinator:local .
	# The example env file carries no password on purpose; "local" is this target's own, on this machine only.
	MACHINATOR_VERSION=local POSTGRES_PASSWORD=local POSTGRES_HUB_PASSWORD=local \
		docker compose -f deploy/compose.yml --env-file deploy/compose.env.example up -d

install:
	go install $(BUILDFLAGS) .
	ln -sf machinator $(INSTALLDIR)/mach

test: vet
	go test -race -count=1 ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

clean:
	rm -rf machinator mach dist

# install.sh writes the agent unit and the hub's compose file from heredocs
# kept byte-for-byte identical to deploy/machinator-agent.service and
# deploy/compose.yml, so the file people read to understand what runs is the
# file that actually runs. This diffs the two, one pair at a time.
install-check:
	@sed -n "/<<'AGENT_UNIT_EOF'/,/^AGENT_UNIT_EOF$$/p" deploy/install.sh | sed '1d;$$d' | diff -u deploy/machinator-agent.service -
	@sed -n "/<<'HUB_COMPOSE_EOF'/,/^HUB_COMPOSE_EOF$$/p" deploy/install.sh | sed '1d;$$d' | diff -u deploy/compose.yml -
	@sed -n "/<<'HUB_BACKUP_SERVICE_EOF'/,/^HUB_BACKUP_SERVICE_EOF$$/p" deploy/install.sh | sed '1d;$$d' | \
		diff -u deploy/hub-backup/machinator-hub-backup.service -
	@sed -n "/<<'HUB_BACKUP_TIMER_EOF'/,/^HUB_BACKUP_TIMER_EOF$$/p" deploy/install.sh | sed '1d;$$d' | \
		diff -u deploy/hub-backup/machinator-hub-backup.timer -
	@sed -n "/<<'HUB_DRILL_SERVICE_EOF'/,/^HUB_DRILL_SERVICE_EOF$$/p" deploy/install.sh | sed '1d;$$d' | \
		diff -u deploy/hub-backup/machinator-hub-restore-drill.service -
	@sed -n "/<<'HUB_DRILL_TIMER_EOF'/,/^HUB_DRILL_TIMER_EOF$$/p" deploy/install.sh | sed '1d;$$d' | \
		diff -u deploy/hub-backup/machinator-hub-restore-drill.timer -
	@sed -n "/<<'HUB_ALERT_UNIT_EOF'/,/^HUB_ALERT_UNIT_EOF$$/p" deploy/install.sh | sed '1d;$$d' | \
		diff -u deploy/hub-backup/machinator-alert@.service -
	@sed -n "/<<'HUB_BACKUP_ENV_EOF'/,/^HUB_BACKUP_ENV_EOF$$/p" deploy/install.sh | sed '1d;$$d' | \
		diff -u deploy/hub-backup/hub-backup.env.example -
	@sh deploy/install_binary_test.sh
	@sh deploy/install_backup_test.sh
	@sh deploy/install_fetch_test.sh
	@sh deploy/install_token_test.sh
	@sh deploy/install_unit_test.sh
	@echo "install-check: deploy/install.sh matches deploy/machinator-agent.service and deploy/compose.yml"

# openspec/ is the record. Validation is what keeps a spec a contract rather
# than prose, and the second check is the 120-column rule, which table rows are
# exempt from because a row cannot be wrapped.
specs-check:
	OPENSPEC_TELEMETRY=0 DO_NOT_TRACK=1 $(OPENSPEC) validate --all --strict --no-interactive
	@awk 'length > 120 && $$0 !~ /^\|/ { print FILENAME ":" FNR ": " length " columns"; over = 1 } END { exit over }' \
		CLAUDE.md README.md $$(find openspec -name '*.md')
	@echo "specs-check: every spec and change validates and no line is over 120 columns"
