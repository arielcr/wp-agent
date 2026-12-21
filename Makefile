.PHONY: build test lint integration demo-up demo-ssh-up demo-down capture-fixtures

build:
	go build -o bin/wp-agent ./cmd/wp-agent

test:
	go test -race ./...

lint:
	golangci-lint run

integration:
	go test -race -tags integration ./...

demo-up:
	docker compose -f demo/docker-compose.yml up -d --build --wait
	demo/seed.sh

demo-ssh-up:
	demo/ssh-keys.sh
	docker compose -f demo/docker-compose.yml --profile ssh up -d --build --wait sshd

demo-down:
	docker compose -f demo/docker-compose.yml --profile ssh down -v

capture-fixtures:
	scripts/capture-fixtures.sh
