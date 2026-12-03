.PHONY: build test lint run vet

build:
	go build -o bin/loom ./cmd/loom

test:
	go test -race ./...

lint:
	golangci-lint run ./...

run:
	go run ./cmd/loom run -config config.example.yaml

vet:
	go vet ./...
