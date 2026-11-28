.DEFAULT_GOAL := build
.PHONY: help build clean cron-install cron-remove cron-show cross-build e2e e2e-demo e2e-demo-installed e2e-ntlm-installed e2e-installed e2e-agent-workflows-installed e2e-openai-compat e2e-public-sources-installed e2e-transcription-live e2e-transcription-live-installed e2e-web-research-live-installed fixtures-generate fmt fmt-check install leak-check test verify vet

BINARY := bin/cdp
GUIDE := internal/cli/guide.md
PREFIX ?= $(HOME)/.local
VERSION ?= 0.1.0
BUILD_COMMIT := $(shell git rev-parse HEAD 2>/dev/null || printf unknown)
BUILD_DATE := $(shell git show -s --format=%cI HEAD 2>/dev/null || printf unknown)
BUILD_DIRTY := $(shell if test -n "$$(git status --porcelain --untracked-files=normal 2>/dev/null)"; then printf true; else printf false; fi)
BUILD_LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(BUILD_COMMIT) -X main.date=$(BUILD_DATE) -X main.dirty=$(BUILD_DIRTY) -X main.managedBuild=true

help:
	@printf '%s\n' \
	  'make                 Build bin/cdp only.' \
	  'make install         Install the CLI and guide to ~/.local (override PREFIX if needed).' \
	  'cdp version --json   Verify the installed CLI.' \
	  'Background services and scheduled jobs are unchanged by build/install.' \
	  'cdp transcription service install --help   Optional transcription setup.' \
	  'cdp transcription service uninstall --json Stop and remove the user transcription service.'

build:
	mkdir -p bin
	go build -ldflags "$(BUILD_LDFLAGS)" -o $(BINARY) ./cmd/cdp

cross-build:
	mkdir -p bin
	GOOS=darwin GOARCH=arm64 go build -ldflags "$(BUILD_LDFLAGS)" -o bin/cdp-darwin-arm64 ./cmd/cdp

test:
	go test -timeout 15m ./...
	PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts -p 'test_chaos_dependency.py'

vet:
	go vet ./...

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './.git/*')

fmt-check:
	@test -z "$$(gofmt -l $$(find . -name '*.go' -not -path './.git/*'))"

leak-check:
	bash scripts/leak-check.sh

e2e: build
	bash scripts/e2e.sh ./$(BINARY)

e2e-demo: build
	bash scripts/e2e_demo.sh ./$(BINARY)

install: build
	install -d "$(DESTDIR)$(PREFIX)/bin"
	@set -eu; \
	  staged_binary="$$(mktemp "$(DESTDIR)$(PREFIX)/bin/.cdp-install.XXXXXX")"; \
	  trap 'rm -f "$$staged_binary"' EXIT HUP INT TERM; \
	  install -m 0755 "$(BINARY)" "$$staged_binary"; \
	  mv -f "$$staged_binary" "$(DESTDIR)$(PREFIX)/bin/cdp"
	install -d "$(DESTDIR)$(PREFIX)/share/cdp-cli"
	install -m 0644 "$(GUIDE)" "$(DESTDIR)$(PREFIX)/share/cdp-cli/guide.md"
	@printf 'Installed %s\nServices and scheduled jobs are unchanged.\n' "$(DESTDIR)$(PREFIX)/bin/cdp"
	@if [ -z "$(DESTDIR)" ]; then \
	  case ":$$PATH:" in \
	    *":$(PREFIX)/bin:"*) ;; \
	    *) printf 'Add the CLI to this shell: export PATH="%s:$$PATH"\n' "$(PREFIX)/bin" ;; \
	  esac; \
	fi

e2e-installed:
	@cdp_bin="$$(command -v cdp)"; \
	if [ -z "$$cdp_bin" ]; then \
		echo "cdp is not on PATH; run make install or add Go bin to PATH" >&2; \
		exit 2; \
	fi; \
	if [ ! -x "$$cdp_bin" ]; then \
		echo "cdp binary at $$cdp_bin is not executable" >&2; \
		exit 2; \
	fi; \
	bash scripts/e2e.sh "$$cdp_bin"

e2e-ntlm-installed:
	@cdp_bin="$$(command -v cdp)"; \
	if [ -z "$$cdp_bin" ] || [ ! -x "$$cdp_bin" ]; then \
		echo "cdp is not executable on PATH; run make install first" >&2; \
		exit 2; \
	fi; \
	if ! command -v ntlm_auth >/dev/null 2>&1; then \
		echo "e2e-ntlm-installed requires Samba ntlm_auth on PATH; install the Samba winbind helper before this synthetic gate" >&2; \
		exit 2; \
	fi; \
	PYTHONDONTWRITEBYTECODE=1 python3 scripts/e2e_ntlm_live.py "$$cdp_bin"

e2e-agent-workflows-installed:
	go run ./cmd/e2e-installed

e2e-openai-compat: build
	bash scripts/e2e_openai_compat.sh ./$(BINARY)

e2e-transcription-live: build
	bash scripts/e2e_transcription_live.sh ./$(BINARY)

e2e-demo-installed:
	@cdp_bin="$$(command -v cdp)"; \
	if [ -z "$$cdp_bin" ]; then \
		echo "cdp is not on PATH; run make install or add Go bin to PATH" >&2; \
		exit 2; \
	fi; \
	if [ ! -x "$$cdp_bin" ]; then \
		echo "cdp binary at $$cdp_bin is not executable" >&2; \
		exit 2; \
	fi; \
	bash scripts/e2e_demo.sh "$$cdp_bin" && \
	CDP_GROK_COMPOSER_INSTALLED_BINARY="$$cdp_bin" go test ./internal/webagent/grok -run '^TestGrokComposerInstalled$$' -count=1 && \
	CDP_GEMINI_COMPLETION_INSTALLED_BINARY="$$cdp_bin" go test ./internal/webagent/gemini -run '^TestGemini(Completion|ModePicker)Installed$$' -count=1 && \
	CDP_CLAUDE_DRAFT_INSTALLED_BINARY="$$cdp_bin" go test ./internal/webagent/claude -run '^TestClaudeDraftInstalled$$' -count=1

e2e-transcription-live-installed:
	@cdp_bin="$$(command -v cdp)"; \
	if [ -z "$$cdp_bin" ]; then \
		echo "cdp is not on PATH; run make install or add Go bin to PATH" >&2; \
		exit 2; \
	fi; \
	if [ ! -x "$$cdp_bin" ]; then \
		echo "cdp binary at $$cdp_bin is not executable" >&2; \
		exit 2; \
	fi; \
	bash scripts/e2e_transcription_live.sh "$$cdp_bin"

e2e-public-sources-installed:
	go run ./cmd/e2e-public-sources --cdp "$$(command -v cdp)"

e2e-web-research-live-installed:
	@cdp_bin="$$(command -v cdp)"; \
	if [ -z "$$cdp_bin" ]; then \
		echo "cdp is not on PATH; run make install or add Go bin to PATH" >&2; \
		exit 2; \
	fi; \
	if [ ! -x "$$cdp_bin" ]; then \
		echo "cdp binary at $$cdp_bin is not executable" >&2; \
		exit 2; \
	fi; \
	bash scripts/e2e_web_research_live.sh "$$cdp_bin"

fixtures-generate:
	python3 scripts/generate_transcription_fixtures.py

cron-install:
	cdp cron install --profile agent --json

cron-show:
	cdp cron status --json

cron-remove:
	cdp cron remove --json

verify: fmt-check test vet cross-build build e2e leak-check

clean:
	rm -rf bin coverage.out
