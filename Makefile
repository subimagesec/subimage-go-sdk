GO ?= go
GITLEAKS_VERSION ?= v8.30.1

.PHONY: build check fmt lint secrets test tidy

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

tidy:
	$(GO) mod tidy -diff

check: fmt lint tidy build test
