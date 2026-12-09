GO ?= go
BIN := bin/stacktop
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build test lint bench vet clean
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o $(BIN) ./cmd/stacktop
test:
	$(GO) test ./...
vet:
	$(GO) vet ./...
lint:
	golangci-lint run ./...
bench:
	$(GO) test -run '^$$' -bench . -benchmem ./...
clean:
	rm -rf bin dist
