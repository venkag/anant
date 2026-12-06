BINARY  := anant
PKG     := github.com/venkag/anant
BIN_DIR := bin
PREFIX  ?= $(HOME)/.local
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GOFLAGS ?=
DIST_DIR  := dist
# Pinned analysis tools (run with `go run`, nothing is installed).
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.10.0
STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOSEC       := github.com/securego/gosec/v2/cmd/gosec@v2.30.0
GOSEC_FLAGS ?=
PLATFORMS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64

.DEFAULT_GOAL := build
.PHONY: build run install uninstall test e2e vet fmt tidy check audit vulncheck staticcheck gosec cross dist demo-gif clean help

build: ## Build bin/anant
	go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/$(BINARY) .

run: build ## Build and run (pass ARGS="-c anant.yaml")
	./$(BIN_DIR)/$(BINARY) $(ARGS)

install: build ## Install to $(PREFIX)/bin
	install -d $(DESTDIR)$(PREFIX)/bin
	install -m 0755 $(BIN_DIR)/$(BINARY) $(DESTDIR)$(PREFIX)/bin/$(BINARY)

uninstall: ## Remove from $(PREFIX)/bin
	rm -f $(DESTDIR)$(PREFIX)/bin/$(BINARY)

test: ## Unit tests
	go test ./...

e2e: ## End-to-end tests (drives the binary in a pty)
	go test -tags e2e -count=1 -timeout 180s -run TestE2E .

vet: ## go vet, including e2e sources
	go vet ./...
	go vet -tags e2e .

fmt: ## Format sources
	gofmt -w .

tidy: ## Tidy go.mod
	go mod tidy

check: vet test e2e ## vet + unit + e2e

audit: vulncheck staticcheck gosec ## All security / static analysis checks

vulncheck: ## Known vulnerabilities in code anant actually calls (govulncheck)
	go run $(GOVULNCHECK) ./...

staticcheck: ## Static analysis (staticcheck)
	go run $(STATICCHECK) ./...

gosec: ## Security linter (gosec); findings are for review
	go run $(GOSEC) $(GOSEC_FLAGS) ./...

cross: ## Build darwin/linux for amd64 and arm64 into bin/
	@for os in darwin linux; do for arch in amd64 arm64; do \
		echo "building $$os/$$arch"; \
		GOOS=$$os GOARCH=$$arch go build -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/$(BINARY)-$$os-$$arch . || exit 1; \
	done; done

dist: ## Release archives + checksums.txt in dist/ (VERSION=v1.2.3)
	rm -rf $(DIST_DIR) && mkdir -p $(DIST_DIR)
	@for p in $(PLATFORMS); do os=$${p%/*}; arch=$${p#*/}; \
		name=$(BINARY)_$(VERSION)_$${os}_$${arch}; \
		echo "building $$name"; \
		mkdir -p $(DIST_DIR)/$$name && \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o $(DIST_DIR)/$$name/$(BINARY) . && \
		cp LICENSE README.md $(DIST_DIR)/$$name/ && \
		tar -C $(DIST_DIR) -czf $(DIST_DIR)/$$name.tar.gz $$name && \
		rm -rf $(DIST_DIR)/$$name || exit 1; \
	done
	cd $(DIST_DIR) && { shasum -a 256 *.tar.gz 2>/dev/null || sha256sum *.tar.gz; } > checksums.txt
	cp install.sh $(DIST_DIR)/

demo-gif: ## Re-record docs/demo.gif (macOS: needs its system fonts)
	go run -tags demogif ./tools/demogif -out docs/demo.gif

clean: ## Remove build output
	rm -rf $(BIN_DIR) $(DIST_DIR) $(BINARY)

help: ## List targets
	@grep -E '^[a-zA-Z0-9_-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-12s %s\n", $$1, $$2}'
