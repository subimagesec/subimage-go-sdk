GO ?= go
GITLEAKS_VERSION ?= v8.30.1

.PHONY: build check check-compatible check-spec fmt generate lint secrets test tidy update-spec

build:
	$(GO) build ./...

fmt:
	@out="$$(gofmt -l .)" && test -z "$$out" || { echo "$$out"; exit 1; }

lint:
	$(GO) vet ./...

test:
	$(GO) test -race ./...

secrets:
	$(GO) run github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION) git --redact --no-banner

# Copies the API's published specification. Run "make generate" after it.
update-spec:
	$(GO) run ./internal/tools/updatespec

# Fails if the API has changed since the last "make update-spec".
check-spec:
	$(GO) run ./internal/tools/updatespec -check

# Lists what breaks programs that use the latest release.
check-compatible:
	@GO="$(GO)" bash internal/tools/check-compatible.sh

generate:
	$(GO) run ./internal/tools/generate

tidy:
	$(GO) mod tidy -diff

check: fmt lint tidy build test
