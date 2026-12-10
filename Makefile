# Local entry points for the file manager. CI runs `lint`, `unit`, `coverage`
# and `integration`, one step per target; `package` builds the installable
# artifact.
#
# Nothing here pushes or publishes: the repository is the delivery.
SHELL := /bin/sh
GO ?= go
JS ?= node
ENVTEST_K8S_VERSION ?= 1.37.0
ENVTEST_ASSETS ?= $(CURDIR)/bin/envtest
# The release publishes one sha512 sidecar per archive; hosts without coreutils
# can pass SHA512SUM="shasum -a 512".
SHA512SUM ?= sha512sum
PLATFORM := $(shell $(GO) env GOOS)-$(shell $(GO) env GOARCH)
ENVTEST_ARCHIVE := envtest-v$(ENVTEST_K8S_VERSION)-$(PLATFORM).tar.gz
ENVTEST_URL := https://github.com/kubernetes-sigs/controller-tools/releases/download/envtest-v$(ENVTEST_K8S_VERSION)/$(ENVTEST_ARCHIVE)
ENVTEST_STAMP := $(ENVTEST_ASSETS)/.version
# Binaries a usable asset directory must provide; the re-download decision and
# the post-unpack check read this same list, so a partial unpack stays unusable.
ENVTEST_BINARIES := kube-apiserver etcd

.PHONY: all fmt-check vet js-check lint unit integration coverage test envtest-version envtest-assets package clean

all: lint test

fmt-check:
	@unformatted=$$(gofmt -l $$(git ls-files '*.go')); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt required for:"; echo "$$unformatted"; exit 1; \
	fi

vet:
	$(GO) vet ./...

# js-check parses the window module before a browser ever loads it: the asset is
# shipped as it is, so a syntax error would otherwise surface only at runtime.
js-check:
	@for file in $$(git ls-files '*.js'); do $(JS) --check "$$file" || exit 1; done

# unit runs the migrated unit tests: the Go packages that ship production code
# and the window's browser-side cases. No API server, no cluster: the cases under
# pkg/ and tests/unit stand their own facts up.
unit:
	$(GO) test ./pkg/... ./cmd/... -count=1
	@files=$$(git ls-files --cached --others --exclude-standard -- ':(glob)tests/unit/**/*.test.js'); \
	$(JS) --test $$files

# integration keeps the contract evidence that needs a real API server, the
# install path and the console's asset service; it is deliberately not part of
# the coverage denominator.
integration: envtest-assets
	KUBEBUILDER_ASSETS="$(ENVTEST_ASSETS)" $(GO) test ./tests/integration/... -count=1 -p 1 -v

# coverage is the one gate: raw Go statement counts and Node line counts, with
# the Node source-completeness guard. GO_RUN and NODE_NAME_PATTERN select a real
# subset of tests without changing the denominator.
coverage:
	@status=0; \
	COVERAGE_MIN=$(COVERAGE_MIN) GO_RUN='$(GO_RUN)' GO=$(GO) bash hack/coverage.sh go || status=1; \
	COVERAGE_MIN=$(COVERAGE_MIN) NODE_NAME_PATTERN='$(NODE_NAME_PATTERN)' JS=$(JS) bash hack/coverage.sh node || status=1; \
	exit $$status

lint: fmt-check vet js-check

test: unit

# package writes the SDK-packed artifact and the digest an install request names
# (KOSD-C-17, SDK-C-4).
package:
	$(GO) run ./cmd/kos-filemanager-pack -out dist

envtest-version:
	@echo $(ENVTEST_K8S_VERSION)

envtest-assets:
	@set -e; \
	has_binaries() { \
		for b in $(ENVTEST_BINARIES); do [ -x "$(ENVTEST_ASSETS)/$$b" ] || return 1; done; \
	}; \
	if [ "$$(cat "$(ENVTEST_STAMP)" 2>/dev/null)" = "$(ENVTEST_K8S_VERSION)" ] && has_binaries; then \
		exit 0; \
	fi; \
	echo "downloading $(ENVTEST_URL)"; \
	tmp=$$(mktemp -d); \
	trap 'rm -rf "$$tmp"' EXIT; \
	curl -fsSL "$(ENVTEST_URL)" -o "$$tmp/$(ENVTEST_ARCHIVE)"; \
	curl -fsSL "$(ENVTEST_URL).sha512" -o "$$tmp/$(ENVTEST_ARCHIVE).sha512"; \
	want=$$(cut -d' ' -f1 "$$tmp/$(ENVTEST_ARCHIVE).sha512"); \
	got=$$($(SHA512SUM) "$$tmp/$(ENVTEST_ARCHIVE)" | cut -d' ' -f1); \
	if [ -z "$$want" ] || [ "$$want" != "$$got" ]; then \
		echo "sha512 mismatch for $(ENVTEST_ARCHIVE)" >&2; \
		exit 1; \
	fi; \
	rm -rf "$(ENVTEST_ASSETS)"; \
	mkdir -p "$(ENVTEST_ASSETS)"; \
	tar -xzf "$$tmp/$(ENVTEST_ARCHIVE)" -C "$(ENVTEST_ASSETS)" --strip-components=2 "controller-tools/envtest"; \
	if ! has_binaries; then \
		echo "envtest assets incomplete: $(ENVTEST_BINARIES) must be executable under $(ENVTEST_ASSETS)" >&2; \
		exit 1; \
	fi; \
	printf '%s\n' "$(ENVTEST_K8S_VERSION)" > "$(ENVTEST_STAMP)"

COVERAGE_MIN ?= 80
GO_RUN ?= .
NODE_NAME_PATTERN ?=

clean:
	$(GO) clean -testcache
	rm -rf bin dist
