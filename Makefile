BIN_DIR ?= bin
BIN := $(BIN_DIR)/gc-runtime-rex
CITY_DIR ?= testdata/city
GC_REX_CITY ?= rex-verify

# The memory guard every test target runs under (gcrex-xmcy5tf). A test loop
# that cannot stop polled Rex through the fake tens of millions of times and took
# the provider suite to 9.5 GB RSS on a 16 GB host, within 0.5 GB of an OOM that
# would have taken the supervisor and every agent with it. A capped run dies as a
# failed test instead of an outage.
MEMLIMIT ?= 4GiB
VSIZE_KB ?= 6000000
TEST_TIMEOUT ?= 10m
MEMGUARD = ulimit -v $(VSIZE_KB) 2>/dev/null || echo 'make: ulimit -v unsupported here; running with GOMEMLIMIT=$(MEMLIMIT) only'; export GOMEMLIMIT=$(MEMLIMIT)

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

.PHONY: help build install hooks adr vet test bench test-e2e verify check conformance timings clean

help: ## List available targets
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z0-9_-]+:.*##/ {printf "  %-14s %s\n", $$1, $$2}' Makefile

build: ## Build bin/gc-runtime-rex
	go -C provider build -ldflags "$(LDFLAGS)" -o "$(ABS_BIN)" ./cmd/gc-runtime-rex

install: ## Install gc-runtime-rex with go install
	go -C provider install -ldflags "$(LDFLAGS)" ./cmd/gc-runtime-rex

hooks: ## Enable the versioned git hooks in .githooks
	git config core.hooksPath .githooks

adr: ## Write the next docs/adr/NNNN-<slug>.md from the template (TITLE="...")
	@sh scripts/new-adr.sh "$(TITLE)"

vet: ## Run go vet across all packages
	go -C provider vet ./...

test: ## Run unit tests across all packages under the memory guard
	@$(MEMGUARD); go -C provider test -timeout $(TEST_TIMEOUT) ./...

bench: ## Run Go micro benchmarks (no tests); compare runs with benchstat
	go -C provider test -run '^$$' -bench . -benchmem ./internal/...

test-e2e: ## Run the fake-backed e2e suites (no rex on PATH needed)
	@$(MEMGUARD); REX_E2E=fake go -C provider test -timeout $(TEST_TIMEOUT) ./internal/provider ./cmd/gc-runtime-rex -run TestE2E -v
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
