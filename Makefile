.PHONY: build test lint integration demo-up demo-ssh-up demo-down demo-gif capture-fixtures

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

# Records docs/demo.gif from docs/demo.tape with VHS. The tape builds the
# binary itself, and audits the running demo without a model.
demo-gif:
	@docker exec wp-agent-demo-cli true 2>/dev/null || { echo "The demo isn't running. Start it with: make demo-up" >&2; exit 1; }
	vhs docs/demo.tape

capture-fixtures:
	scripts/capture-fixtures.sh
