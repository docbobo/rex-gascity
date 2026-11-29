BIN_DIR ?= bin
BIN := $(BIN_DIR)/gc-runtime-rex
CITY_DIR ?= testdata/city
GC_REX_CITY ?= rex-verify

# Resolve a user-supplied path against this checkout as one quoted shell word.
# GNU make's $(abspath) splits its argument on whitespace, so a BIN_DIR such as
# "build output" became two absolute prefixes: the build wrote outside the
# requested directory and still exited zero. An absolute override is kept.
abs_path=$(shell out="$(1)"; printf '%s' "$$out" | grep -q '^/' || out="$(CURDIR)/$$out"; printf '%s' "$$out")
ABS_BIN := $(call abs_path,$(BIN))
ABS_BIN_DIR := $(call abs_path,$(BIN_DIR))

# The version the pack declares, stamped into the binary so the rex-gascity-runtime:rex-binary
# doctor check can compare the installed provider against pack.toml. A build
# without this stamp reports its module pseudo-version, which will not match.
PACK_VERSION ?= $(shell awk -F'"' '/^\[pack\]/{p=1;next} /^\[/{p=0} p && /^version[[:space:]]*=/{print $$2; exit}' pack/pack.toml)
LDFLAGS ?= -X main.buildVersion=$(PACK_VERSION)

.PHONY: help build catalogue install hooks adr vet test bench test-e2e verify check conformance timings clean

help: ## List available targets
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z0-9_-]+:.*##/ {printf "  %-14s %s\n", $$1, $$2}' Makefile

build: ## Build bin/gc-runtime-rex
	go -C provider build -ldflags "$(LDFLAGS)" -o "$(ABS_BIN)" ./cmd/gc-runtime-rex

install: ## Install gc-runtime-rex with go install
	go -C provider install -ldflags "$(LDFLAGS)" ./cmd/gc-runtime-rex

catalogue: ## Regenerate ui/lua/gascity/catalogue.lua from the backend catalogue
	go -C provider test ./cmd/gc-runtime-rex -run '^TestCatalogueMatchesLuaSnapshot$$' -update -count=1

hooks: ## Enable the versioned git hooks in .githooks
	git config core.hooksPath .githooks

adr: ## Write the next docs/adr/NNNN-<slug>.md from the template (TITLE="...")
	@sh scripts/new-adr.sh "$(TITLE)"

vet: ## Run go vet across all packages
	go -C provider vet ./...

test: ## Run unit tests across all packages
	go -C provider test ./...

bench: ## Run Go micro benchmarks (no tests); compare runs with benchstat
	go -C provider test -run '^$$' -bench . -benchmem ./internal/...

test-e2e: ## Run the fake-backed e2e suites (no rex on PATH needed)
	REX_E2E=fake go -C provider test ./internal/provider ./cmd/gc-runtime-rex -run TestE2E -v
	sh pack/tests/check-import.sh

verify: ## Run the pack check scripts (pack/tests/verify.sh)
	bash pack/tests/verify.sh

check: build ## Build and run gc runtime check against testdata/city
	PATH="$(ABS_BIN_DIR):$$PATH" GC_REX_CITY="$(GC_REX_CITY)" gc runtime check rex --city "$(CITY_DIR)"

conformance: build ## Build and run gc runtime conformance in a scratch city
	./pack/tests/conformance.sh --binary "$(ABS_BIN)"

timings: ## Report p50 and p90 CI job wall time for the last 30 days
	sh scripts/ci-timings.sh

clean: ## Remove build artifacts
	rm -rf "$(BIN_DIR)"
