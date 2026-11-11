GO ?= go
GOPATH ?= $(shell $(GO) env GOPATH)
DETECTED_LIBNBD_VERSION = $(shell dpkg-query --showformat='$${Version}' -W libnbd-dev || echo "0.0.0-libnbd-not-found")
SPHINXENV=doc/.sphinx/venv/bin/activate
SPHINXPIPPATH=doc/.sphinx/venv/bin/pip
OPERATIONS_CENTER_E2E_TEST_TMP_DIR=$(shell pwd)/tmp-e2e.out
GOCOVERDIR=$(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)/coverage_$(EXECUTION_DATETIME)
EXECUTION_DATETIME=$(shell date +%F-%H-%M-%S)
SHELL=/bin/bash -o pipefail
HASH := \#
TAG_SQLITE3=$(shell printf "$(HASH)include <cowsql.h>\nvoid main(){cowsql_node_id n = 1;}" | $(CC) ${CGO_CFLAGS} -o /dev/null -xc - >/dev/null 2>&1 && echo "libsqlite3")
CGO_LDFLAGS_ALLOW ?= (-Wl,-wrap,pthread_create)|(-Wl,-z,now)
COWSQL_ENV=CGO_ENABLED=1 CC="$(CC)" CGO_LDFLAGS_ALLOW="$(CGO_LDFLAGS_ALLOW)"

ifneq "$(wildcard vendor)" ""
  RAFT_PATH=$(CURDIR)/vendor/raft
  COWSQL_PATH=$(CURDIR)/vendor/cowsql
else
  RAFT_PATH=$(GOPATH)/deps/raft
  COWSQL_PATH=$(GOPATH)/deps/cowsql
endif

RAFT_LIB=$(RAFT_PATH)/.libs/libraft.so
COWSQL_LIB=$(COWSQL_PATH)/.libs/libcowsql.so

# Use the libraries of "make deps", unless the environment points elsewhere.
# Without them, the compiler and the linker fall back to the system libraries.
CGO_CFLAGS ?= -I$(RAFT_PATH)/include/ -I$(COWSQL_PATH)/include/
CGO_LDFLAGS ?= -L$(RAFT_PATH)/.libs -L$(COWSQL_PATH)/.libs/
LD_LIBRARY_PATH ?= $(RAFT_PATH)/.libs/:$(COWSQL_PATH)/.libs/
export CGO_CFLAGS CGO_LDFLAGS CGO_LDFLAGS_ALLOW LD_LIBRARY_PATH

# UI=0 disables building the web UI and embedding it into ./bin/operations-centerd.
# The daemon then serves the web UI from /usr/share/operations-center/ui, as
# release builds do. Use it on machines without node/yarn available.
UI ?= 1

ifeq ($(UI),1)
  BLD_UI_DEP := build-ui-fast
  BLD_TAGS := uiembed
else
  BLD_UI_DEP :=
  BLD_TAGS :=
endif

default: build

.PHONY: build
build: check-cowsql operations-center
	$(COWSQL_ENV) $(GO) build -tags "$(TAG_SQLITE3)" -o ./bin/operations-centerd ./cmd/operations-centerd

.PHONY: operations-center
operations-center:
	mkdir -p ./bin/
	CGO_ENABLED=0 GOARCH=amd64 $(GO) build -o ./bin/operations-center.linux.amd64 ./cmd/operations-center
	CGO_ENABLED=0 GOARCH=arm64 $(GO) build -o ./bin/operations-center.linux.arm64 ./cmd/operations-center
	GOOS=darwin GOARCH=amd64 $(GO) build -o ./bin/operations-center.macos.amd64 ./cmd/operations-center
	GOOS=darwin GOARCH=arm64 $(GO) build -o ./bin/operations-center.macos.arm64 ./cmd/operations-center
	GOOS=windows GOARCH=amd64 $(GO) build -o ./bin/operations-center.windows.amd64.exe ./cmd/operations-center
	GOOS=windows GOARCH=arm64 $(GO) build -o ./bin/operations-center.windows.arm64.exe ./cmd/operations-center

# bld (build linux development)
# Build only the Linux AMD64 version, used for development and testing.
# The freshly built web UI is embedded into operations-centerd, so a daemon
# injected into IncusOS never pairs with the stale web UI of the target system.
.PHONY: bld
bld: check-cowsql $(BLD_UI_DEP)
	mkdir -p ./bin/
	$(COWSQL_ENV) $(GO) build -tags "$(TAG_SQLITE3) $(BLD_TAGS)" -o ./bin/operations-centerd ./cmd/operations-centerd
	CGO_ENABLED=0 GOARCH=amd64 $(GO) build -o ./bin/operations-center.linux.amd64 ./cmd/operations-center

# bld (build linux development) with coverage instrumentation enabled
# Build only the Linux AMD64 version, used for development and testing incl. coverage.
.PHONY: bld-cover
bld-cover: check-cowsql $(BLD_UI_DEP)
	mkdir -p ./bin/
	$(COWSQL_ENV) $(GO) build -cover -tags "$(TAG_SQLITE3) $(BLD_TAGS)" -o ./bin/operations-centerd ./cmd/operations-centerd
	CGO_ENABLED=0 GOARCH=amd64 $(GO) build -cover -o ./bin/operations-center.linux.amd64 ./cmd/operations-center

# Fails if neither the system nor the environment provides cowsql.
# With COWSQL_AUTO_DEPS=1, it builds raft and cowsql instead.
.PHONY: check-cowsql
check-cowsql:
	@if [ -z "$(TAG_SQLITE3)" ] && [ "$(COWSQL_AUTO_DEPS)" = "1" ]; then \
		echo "Missing cowsql, building it in $(COWSQL_PATH) and raft in $(RAFT_PATH)."; \
		$(MAKE) --no-print-directory "$(COWSQL_LIB)"; \
	elif [ -z "$(TAG_SQLITE3)" ]; then \
		echo "Missing cowsql, run \"make deps\" to setup."; \
		exit 1; \
	fi

$(RAFT_LIB):
	@if [ ! -e "$(RAFT_PATH)" ]; then \
		git clone --depth=1 "https://github.com/cowsql/raft" "$(RAFT_PATH)"; \
	fi

	cd "$(RAFT_PATH)" && \
		autoreconf -i && \
		./configure && \
		make

$(COWSQL_LIB): $(RAFT_LIB)
	@if [ ! -e "$(COWSQL_PATH)" ]; then \
		git clone --depth=1 "https://github.com/cowsql/cowsql" "$(COWSQL_PATH)"; \
	fi

	cd "$(COWSQL_PATH)" && \
		autoreconf -i && \
		PKG_CONFIG_PATH="$(RAFT_PATH)" ./configure && \
		make CFLAGS="-I$(RAFT_PATH)/include/" LDFLAGS="-L$(RAFT_PATH)/.libs/"

# Updates and rebuilds the raft and cowsql libraries required by operations-centerd.
.PHONY: deps
deps: deps-download deps-build

# Clones or updates the sources of raft and cowsql. CI retries this target on network errors.
.PHONY: deps-download
deps-download:
	@if [ -e "$(RAFT_PATH)/.git" ]; then git -C "$(RAFT_PATH)" pull; elif [ ! -e "$(RAFT_PATH)" ]; then git clone --depth=1 "https://github.com/cowsql/raft" "$(RAFT_PATH)"; fi
	@if [ -e "$(COWSQL_PATH)/.git" ]; then git -C "$(COWSQL_PATH)" pull; elif [ ! -e "$(COWSQL_PATH)" ]; then git clone --depth=1 "https://github.com/cowsql/cowsql" "$(COWSQL_PATH)"; fi

.PHONY: deps-build
deps-build:
	$(MAKE) --no-print-directory --always-make "$(RAFT_LIB)" "$(COWSQL_LIB)"

	@echo ""
	@echo "The make targets use these libraries. To build or run operations-centerd"
	@echo "without make, set the following in your environment (possibly ~/.bashrc)"
	@echo "export CGO_CFLAGS=\"-I$(RAFT_PATH)/include/ -I$(COWSQL_PATH)/include/\""
	@echo "export CGO_LDFLAGS=\"-L$(RAFT_PATH)/.libs -L$(COWSQL_PATH)/.libs/\""
	@echo "export LD_LIBRARY_PATH=\"$(RAFT_PATH)/.libs/:$(COWSQL_PATH)/.libs/\""
	@echo "export CGO_LDFLAGS_ALLOW=\"(-Wl,-wrap,pthread_create)|(-Wl,-z,now)\""

.PHONY: build-ui
build-ui:
	$(MAKE) -C ui

# Build the web UI without running eslint, prettier and tsc, which keeps the
# development build loop fast. Linting is covered by "make lint" and CI.
.PHONY: build-ui-fast
build-ui-fast:
	$(MAKE) -C ui UI_BUILD_SCRIPT=build-nolint

.PHONY: clean-ui
clean-ui:
	$(MAKE) -C ui clean

.PHONY: build-all-packages
build-all-packages: check-cowsql
	$(GO) mod tidy
	$(GO) build ./...
	$(COWSQL_ENV) $(GO) test -tags "$(TAG_SQLITE3)" -c -o /dev/null ./...

.PHONY: test
test: check-cowsql
	OPERATIONS_CENTER_E2E_TEST=0 $(COWSQL_ENV) $(GO) test -tags "$(TAG_SQLITE3)" ./... -v

.PHONY: test-coverage
test-coverage: check-cowsql
	@rm -rf coverage.out covdata-coverage.out
	@mkdir -p coverage.out
	@echo "================= Running Tests with Coverage ================="
	@OPERATIONS_CENTER_E2E_TEST=0 $(COWSQL_ENV) $(GO) test -tags "$(TAG_SQLITE3)" -cover ./... -coverpkg=github.com/FuturFusion/operations-center/cmd/...,github.com/FuturFusion/operations-center/internal/...,github.com/FuturFusion/operations-center/shared/... -args -test.gocoverdir="$$PWD/coverage.out"
	@echo "================= Coverage Report ================="
	@$(GO) tool covdata percent -pkg $$($(GO) tool covdata pkglist -i ./coverage.out | grep -vE '(middleware|mock|version)$$' | paste -sd,) -i=./coverage.out -o covdata-coverage.out | sed 's/%//' | sort -k3,3nr -k1,1 | column -t
	@cat covdata-coverage.out | awk 'BEGIN {cov=0; stat=0;} $$3!="" { cov+=($$3==1?$$2:0); stat+=$$2; } END {printf("Total coverage: %.2f%% of statements\n", (cov/stat)*100);}'

.PHONY: test-coverage-func
test-coverage-func: check-cowsql
	@rm -rf coverage.out covdata-coverage-func.out covdata-coverage-func-filtered.out
	@mkdir -p coverage.out
	@echo "================= Running Tests with Coverage ================="
	@OPERATIONS_CENTER_E2E_TEST=0 $(COWSQL_ENV) $(GO) test -tags "$(TAG_SQLITE3)" -cover ./... -coverpkg=github.com/FuturFusion/operations-center/cmd/...,github.com/FuturFusion/operations-center/internal/...,github.com/FuturFusion/operations-center/shared/... -args -test.gocoverdir="$$PWD/coverage.out"
	@echo "================= Coverage Report ================="
	@$(GO) tool covdata textfmt -pkg $$($(GO) tool covdata pkglist -i ./coverage.out | grep -vE '(middleware|mock|version)$$' | paste -sd,) -i=./coverage.out -o covdata-coverage-func.out
	@grep -vE '_gen(_test)?\.go' covdata-coverage-func.out > covdata-coverage-func-filtered.out
	@$(GO) tool cover -func covdata-coverage-func-filtered.out | grep -vE '^total' | sed 's/%//' | sort -k3,3nr -k1,1 | column -t
	@cat covdata-coverage-func-filtered.out | awk 'BEGIN {cov=0; stat=0;} $$3!="" { cov+=($$3==1?$$2:0); stat+=$$2; } END {printf("Total coverage: %.2f%% of statements\n", (cov/stat)*100);}'

.PHONY: static-analysis
static-analysis: license-check lint tofu-fmt-check

.PHONY: license-check
license-check:
ifeq ($(shell command -v go-licenses),)
	(cd / ; $(GO) install -v -x github.com/google/go-licenses@latest)
endif
	$(GO) tool go-licenses check --disallowed_types=forbidden,unknown,restricted --ignore libguestfs.org/libnbd --ignore github.com/rootless-containers/proto/go-proto ./...

.PHONY: lint
lint: check-cowsql
ifeq ($(shell command -v golangci-lint),)
	curl -sSfL https://golangci-lint.run/install.sh | sh -s -- -b $$($(GO) env GOPATH)/bin
endif
	golangci-lint run ./...
	run-parts $(shell run-parts -V >/dev/null 2>&1 && echo -n "--verbose --exit-on-error --regex '\.sh$$'") scripts/lint

.PHONY: tofu-fmt-check
tofu-fmt-check:
ifeq ($(shell command -v tofu),)
	curl --proto '=https' --tlsv1.2 -fsSL https://get.opentofu.org/install-opentofu.sh | sh -s -- --install-method standalone
endif
	tofu fmt -recursive -check .

.PHONY: vulncheck
vulncheck:
ifeq ($(shell command -v govulncheck),)
	$(GO) install golang.org/x/vuln/cmd/govulncheck@latest
endif
	$(GO) run golang.org/x/vuln/cmd/govulncheck ./...

# Filter a Claude Security scan report against .claude-security-baseline.yaml.
# REPORT defaults to the newest CLAUDE-SECURITY-<timestamp> directory.
REPORT ?= $(lastword $(sort $(wildcard CLAUDE-SECURITY-*/)))

.PHONY: claude-security-filter
claude-security-filter:
ifeq ($(REPORT),)
	$(error No CLAUDE-SECURITY-<timestamp> directory found. Set REPORT=<report dir>)
endif
	$(GO) run ./cmd/tools/claude-security-baseline filter $(REPORT)

.PHONY: clean
clean:
	rm -rf coverage.out covdata-coverage.out covdata-coverage-func.out covdata-coverage-func-filtered.out
	rm -rf dist/ bin/

.PHONY: release-snapshot
release-snapshot:
ifeq ($(shell command -v goreleaser),)
	echo "Please install goreleaser"
	exit 1
endif
	goreleaser release --snapshot --clean

.PHONY: build-dev-container
build-dev-container:
	docker build -t operations-center-dev ./.devcontainer/

DOCKER_RUN := docker run -i -v .:/home/vscode/src --mount source=operations_center_devcontainer_goroot,target=/go,type=volume --mount source=operations_center_devcontainer_cache,target=/home/vscode/.cache,type=volume -w /home/vscode/src -u 1000:1000 operations-center-dev

.PHONY: docker-build
docker-build: build-dev-container
	${DOCKER_RUN} make build

.PHONY: docker-build-ui
docker-build-ui: build-dev-container
	${DOCKER_RUN} make build-ui

.PHONY: docker-build-all-packages
docker-build-all-packages: build-dev-container
	${DOCKER_RUN} make build-all-packages

.PHONY: docker-test
docker-test: build-dev-container
	${DOCKER_RUN} make test

.PHONY: docker-static-analysis
docker-static-analysis: build-dev-container
	${DOCKER_RUN} make static-analysis

.PHONY: docker-release-snapshot
docker-release-snapshot: build-dev-container
	${DOCKER_RUN} make release-snapshot

.PHONY: enter-dev-container
enter-dev-container:
	@docker exec -it -w /workspaces/operations-center ${USER}_operations_center_devcontainer /bin/bash

# OpenFGA Syntax Transformer: https://github.com/openfga/syntax-transformer
.PHONY: update-openfga
update-openfga:
	@printf 'package openfga\n\n// Code generated by Makefile; DO NOT EDIT.\n\nvar authModel = `%s`\n' '$(shell $(GO) run github.com/openfga/cli/cmd/fga model transform --file=./internal/security/authz/openfga/operations-center_model.openfga | jq -c)' > ./internal/security/authz/openfga/operations-center_model.go

.PHONY: update-gomod
update-gomod:
	$(GO) get -t -v -u ./...
	$(GO) get github.com/spf13/pflag@v1.0.10
	$(GO) mod tidy --go=1.26.10
	$(GO) get toolchain@none

.PHONY: update-api
update-api:
	$(GO) tool swagger generate spec -o doc/rest-api.yaml -w ./internal/api -m -c github.com/FuturFusion/operations-center --allow-desc-with-ref

.PHONY: doc-setup
doc-setup:
	@echo "Setting up documentation build environment"
	python3 -m venv doc/.sphinx/venv
	. $(SPHINXENV) ; pip install --require-virtualenv --upgrade -r doc/.sphinx/requirements.txt --log doc/.sphinx/venv/pip_install.log
	@test ! -f doc/.sphinx/venv/pip_list.txt || \
        mv doc/.sphinx/venv/pip_list.txt doc/.sphinx/venv/pip_list.txt.bak
	$(SPHINXPIPPATH) list --local --format=freeze > doc/.sphinx/venv/pip_list.txt
	rm -Rf doc/html
	rm -Rf doc/.sphinx/.doctrees

.PHONY: doc
doc: doc-setup doc-incremental

.PHONY: doc-incremental
doc-incremental:
	@echo "Build the documentation"
	. $(SPHINXENV) ; sphinx-build -c doc/ -b dirhtml doc/ doc/html/ -d doc/.sphinx/.doctrees -w doc/.sphinx/warnings.txt
	cp doc/rest-api.yaml doc/html/

.PHONY: doc-serve
doc-serve:
	cd doc/html; python3 -m http.server 8001

.PHONY: doc-spellcheck
doc-spellcheck: doc doc-spellcheck-incremental

.PHONY: doc-spellcheck-incremental
doc-spellcheck-incremental:
	. $(SPHINXENV) ; python3 doc/.sphinx/rest_api_text.py doc/rest-api.yaml doc/.sphinx/rest-api.txt
	. $(SPHINXENV) ; python3 -m pyspelling -c doc/.sphinx/spellingcheck.yaml

.PHONY: doc-linkcheck
doc-linkcheck: doc-setup doc-linkcheck-incremental

.PHONY: doc-linkcheck-incremental
doc-linkcheck-incremental:
	. $(SPHINXENV) ; LOCAL_SPHINX_BUILD=True sphinx-build -c doc/ -b linkcheck doc/ doc/html/ -d doc/.sphinx/.doctrees

.PHONY: doc-lint
doc-lint:
	doc/.sphinx/.markdownlint/doc-lint.sh

# GO_TEST_RUN is used with $(value ...), so the "$" anchors of a regex like
# '^TestE2E_Suite$/^scenario$' reach "go test" unchanged.
GO_TEST_RUN ?= "^TestE2E"

GO_TEST_TIMEOUT ?= 240m

# E2E_LOG_PREFIX is the prefix of the log file of an e2e test run.
E2E_LOG_PREFIX ?= e2e_tests
GO_TEST_COVER_TIMEOUT ?= 360m

# The e2e tests build raft and cowsql if they are missing, so they run without "make deps".
e2e-test e2e-test-cover: COWSQL_AUTO_DEPS=1

# TODO: Temporary fix until 2 working releases of IncusOS are available, the ISO of 202612182214 does not boot.
# https://github.com/lxc/incus-os/issues/1588
e2e-test: export OPERATIONS_CENTER_E2E_TEST_SELF_UPDATE_FROM_VERSION ?= 202612151427

.PHONY: e2e-test
e2e-test: bld
	@echo "go test flags: $(value GO_TEST_RUN) (change by running 'make e2e-test GO_TEST_RUN=TestMyTest')"
	mkdir -p $(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)
	OPERATIONS_CENTER_E2E_TEST=1 OPERATIONS_CENTER_E2E_TEST_NO_CLEANUP_ON_ERROR=1 OPERATIONS_CENTER_E2E_TEST_TMP_DIR=$(OPERATIONS_CENTER_E2E_TEST_TMP_DIR) $(GO) test ./e2e_tests/ -v -timeout $(GO_TEST_TIMEOUT) -count 1 -failfast -run "$(value GO_TEST_RUN)" | tee $(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)/$(E2E_LOG_PREFIX)_$(EXECUTION_DATETIME).log

# Runs the e2e tests against a cluster of three Operations Center VMs.
.PHONY: e2e-cluster-test
e2e-cluster-test: export OPERATIONS_CENTER_E2E_TEST_OC_CLUSTER=1
e2e-cluster-test: E2E_LOG_PREFIX=e2e_cluster_tests
e2e-cluster-test: e2e-test

.PHONY: e2e-test-cover
e2e-test-cover: bld-cover
	@echo "go test flags: $(value GO_TEST_RUN) (change by running 'make e2e-test-cover GO_TEST_RUN=TestMyTest')"
	mkdir -p $(GOCOVERDIR)
	OPERATIONS_CENTER_E2E_TEST=0 $(COWSQL_ENV) $(GO) test -tags "$(TAG_SQLITE3)" ./... -cover -covermode atomic -coverpkg=./... -v -count 1 -args -test.gocoverdir="$(GOCOVERDIR)" | tee $(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)/unit_tests_$(EXECUTION_DATETIME).log
	OPERATIONS_CENTER_E2E_GOCOVERDIR=$(GOCOVERDIR) OPERATIONS_CENTER_E2E_TEST=1 OPERATIONS_CENTER_E2E_TEST_TMP_DIR=$(OPERATIONS_CENTER_E2E_TEST_TMP_DIR) $(GO) test ./e2e_tests/ -cover -covermode atomic -coverpkg=./... -v -timeout $(GO_TEST_COVER_TIMEOUT) -count 1 -run "$(value GO_TEST_RUN)" -args -test.gocoverdir="$(GOCOVERDIR)" | tee $(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)/e2e_tests_$(EXECUTION_DATETIME).log
	@echo ""
	@echo "================= Coverage Report ================="
	@$(GO) tool covdata percent -pkg $$($(GO) tool covdata pkglist -i $(GOCOVERDIR) | grep -vE '(middleware|mock|version|lifecycle)$$' | paste -sd,) -i=$(GOCOVERDIR) -o covdata-coverage.out | sed 's/%//' | sort -k3,3nr -k1,1 | column -t
	@cat covdata-coverage.out | awk 'BEGIN {cov=0; stat=0;} $$3!="" { cov+=($$3>0?$$2:0); stat+=$$2; } END {printf("Total coverage: %.2f%% of statements\n", (cov/stat)*100);}'

.PHONY: e2e-test-list
e2e-test-list:
	@GO=$(GO) scripts/e2e/select.sh list
	@echo ""
	@echo "Run a single test case by running 'make e2e-test GO_TEST_RUN=\"^TestMyTest$$\"'"
	@echo "Run a single scenario of a suite by running 'make e2e-test GO_TEST_RUN=\"^TestMySuite$$/^my_scenario$$\"'"
	@echo "Select test cases interactively by running 'make e2e-test-select' or 'make e2e-test-select-multi'"
	@echo "Run against a cluster of three Operations Center VMs by using 'make e2e-cluster-test', 'make e2e-cluster-test-select' or 'make e2e-cluster-test-select-multi'"

# E2E_TARGET is the make target that runs the selected e2e tests.
E2E_TARGET ?= e2e-test

.PHONY: e2e-test-select
e2e-test-select:
	@sel=$$(GO=$(GO) scripts/e2e/select.sh single) && $(MAKE) $(E2E_TARGET) GO_TEST_RUN="$$sel"

.PHONY: e2e-test-select-multi
e2e-test-select-multi:
	@sel=$$(GO=$(GO) scripts/e2e/select.sh multi) && $(MAKE) $(E2E_TARGET) GO_TEST_RUN="$$sel"

.PHONY: e2e-cluster-test-select
e2e-cluster-test-select:
	@$(MAKE) e2e-test-select E2E_TARGET=e2e-cluster-test

.PHONY: e2e-cluster-test-select-multi
e2e-cluster-test-select-multi:
	@$(MAKE) e2e-test-select-multi E2E_TARGET=e2e-cluster-test

.PHONY: clean-e2e-test
clean-e2e-test:
	@OPERATIONS_CENTER_E2E_TEST_TMP_DIR=$(OPERATIONS_CENTER_E2E_TEST_TMP_DIR) scripts/e2e/clean.sh full

# Keeps Operations Center but cleans up all the test artifacts, useful if test have been executed with OPERATIONS_CENTER_E2E_TEST_NO_CLEANUP.
.PHONY: clean-e2e-test-soft
clean-e2e-test-soft:
	@OPERATIONS_CENTER_E2E_TEST_TMP_DIR=$(OPERATIONS_CENTER_E2E_TEST_TMP_DIR) scripts/e2e/clean.sh soft

# Removes the accumulated log files of previous test runs.
.PHONY: clean-e2e-test-logs
clean-e2e-test-logs:
	rm -f $(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)/e2e_tests_*.log
	rm -f $(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)/e2e_cluster_tests_*.log
	rm -f $(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)/unit_tests_*.log
	rm -f $(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)/debug_output_*.log
	rm -f $(OPERATIONS_CENTER_E2E_TEST_TMP_DIR)/*_journal_*.log

# The upgrade test of the cluster tests starts the daemon of a release, the latest tag unless given.
CLUSTER_TEST_LEGACY_VERSION ?= $(shell git describe --tags --abbrev=0 2>/dev/null)
CLUSTER_TEST_LEGACY_BINARY = $(CURDIR)/bin/legacy-$(CLUSTER_TEST_LEGACY_VERSION)/operations-centerd
CLUSTER_TEST_RUN ?= .
CLUSTER_TEST_TIMEOUT ?= 30m

.PHONY: cluster-test
cluster-test: bld $(CLUSTER_TEST_LEGACY_BINARY)
	OPERATIONS_CENTER_CLUSTER_TEST=1 OPERATIONS_CENTER_CLUSTER_TEST_LEGACY_BINARY=$(CLUSTER_TEST_LEGACY_BINARY) $(GO) test ./cluster_tests/ -v -count 1 -timeout $(CLUSTER_TEST_TIMEOUT) -run "$(CLUSTER_TEST_RUN)"

$(CLUSTER_TEST_LEGACY_BINARY):
	@if [ -z "$(CLUSTER_TEST_LEGACY_VERSION)" ]; then \
		echo "No release tag found, set CLUSTER_TEST_LEGACY_VERSION."; \
		exit 1; \
	fi
	GOBIN=$(dir $@) GOFLAGS= $(GO) install github.com/FuturFusion/operations-center/cmd/operations-centerd@$(CLUSTER_TEST_LEGACY_VERSION)
