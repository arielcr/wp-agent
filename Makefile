.PHONY: build test lint integration demo-up demo-ssh-up demo-down demo-gif capture-fixtures release-check snapshot ask-gif approval-gif

# Keep in step with the version in .github/workflows/. GoReleaser is installed
# into bin/ and run from there, so a snapshot builds wp-agent with the Go on
# your PATH, as the release workflow does, and not with the Go that GoReleaser
# itself needs.
GORELEASER_VERSION = v2.20.7
GORELEASER = bin/goreleaser

bin/goreleaser: Makefile
	GOBIN=$(CURDIR)/bin go install github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)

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

# Records docs/ask.gif and docs/approval.gif from their tapes. Each is one real
# run of the model, so it needs ANTHROPIC_API_KEY and costs a few cents.
# approval-gif updates the demo's akismet, then restores the demo.
ask-gif:
	@docker exec wp-agent-demo-cli true 2>/dev/null || { echo "The demo isn't running. Start it with: make demo-up" >&2; exit 1; }
	@test -n "$$ANTHROPIC_API_KEY" || { echo "Set ANTHROPIC_API_KEY first: each recording is one real run of the model." >&2; exit 1; }
	vhs docs/ask.tape

approval-gif:
	@docker exec wp-agent-demo-cli true 2>/dev/null || { echo "The demo isn't running. Start it with: make demo-up" >&2; exit 1; }
	@test -n "$$ANTHROPIC_API_KEY" || { echo "Set ANTHROPIC_API_KEY first: each recording is one real run of the model." >&2; exit 1; }
	vhs docs/approval.tape; demo/seed.sh

capture-fixtures:
	scripts/capture-fixtures.sh

# Checks .goreleaser.yaml.
release-check: bin/goreleaser
	$(GORELEASER) check

# Builds a release into dist/ without publishing anything.
snapshot: bin/goreleaser
	$(GORELEASER) release --snapshot --clean
