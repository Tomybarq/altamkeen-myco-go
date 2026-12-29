# Developer shortcuts (Linux/macOS/CI). On Windows run the same go commands in PowerShell.
TEMPL   := go run github.com/a-h/templ/cmd/templ@v0.3.1118
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
PG_DSN  ?= postgres://app_rw:rw@127.0.0.1:15432/altamkeen?sslmode=disable

.PHONY: generate fmt vet lint test test-race integration build image ci

generate:
	$(TEMPL) generate -path resources/views

fmt:
	gofmt -w app cmd database internal resources tests

vet:
	go vet ./...

lint:
	golangci-lint run ./...

test:
	go test -count=1 ./...

test-race:
	CGO_ENABLED=1 go test -race -count=1 ./...

integration:
	PG_DSN='$(PG_DSN)' go test -count=1 -tags integration ./app/repositories/postgres/

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/server ./cmd/server
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/goisan ./cmd/goisan

image:
	docker build --build-arg VERSION=$(VERSION) -t altamkeen/myco:$(VERSION) .

ci: generate fmt vet test-race
	git diff --exit-code
