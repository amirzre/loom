.PHONY: build dashboard dashboard-check test docs docs-build lint run vet

dashboard:
	npm --prefix web ci
	npm --prefix web run build

dashboard-check:
	npm --prefix web run lint
	npm --prefix web run format:check
	npm --prefix web run check
	npm --prefix web test

build:
	go build -o bin/loom ./cmd/loom

test:
	go test -race ./...

docs:
	npm --prefix site run docs:dev

docs-build:
	npm --prefix site run docs:build

test-integration:
	go test -tags=integration -race -count=1 ./test/integration/...

lint:
	golangci-lint run ./...

run:
	go run ./cmd/loom run -config config.example.yml

vet:
	go vet ./...
