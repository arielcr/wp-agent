.PHONY: build test lint integration demo-up demo-down

build:
	go build -o bin/wp-agent ./cmd/wp-agent

test:
	go test -race ./...

lint:
	golangci-lint run

integration:
	go test -race -tags integration ./...

demo-up:
	docker compose -f demo/docker-compose.yml up -d --build

demo-down:
	docker compose -f demo/docker-compose.yml down -v
