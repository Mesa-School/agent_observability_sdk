# Short names for what you do most in this folder. Run make to list them.

# The tests write here. Each test uses a database of its own.
export LLMTRACE_TEST_MONGO_URL ?= mongodb://127.0.0.1:27017
export APP_ENV ?= local

.DEFAULT_GOAL := help
.PHONY: help demo demo-live serve logs test check cover bench mongo

help: ## List the commands
	@awk -F ':.*## ' '/^[a-z-]+:.*## / { printf "  make %-10s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

demo: mongo ## Ask the demo agent something and print its trace (no API key needed)
	@go run ./examples/demo llmtrace:migrate
	@go run ./examples/demo demo:ask

demo-live: mongo ## The same with a real model, which costs a little (uses OPENROUTER_* from the repository's .env)
	@DEMO_LIVE=true DEMO_ENV_DIR=../.. go run ./examples/demo demo:ask

serve: mongo ## Open the demo in a browser, on http://localhost:8000
	@go run ./examples/demo serve

logs: mongo ## Show the last 20 spans in the local MongoDB, newest first
	@mongosh llmtrace --quiet examples/demo/logs.js

test: mongo ## Run all tests
	go test ./...

check: mongo ## Everything CI checks: formatting, go.mod, vet, and the tests with the race detector
	@unformatted="$$(gofmt -l .)"; if [ -n "$$unformatted" ]; then echo "Run gofmt -w on: $$unformatted"; exit 1; fi
	go mod tidy -diff
	go vet ./...
	go test -race -count=1 ./...

cover: mongo ## Show how much of the SDK the tests run
	@go test -count=1 -coverpkg=.,./internal/... -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | tail -1

bench: ## Measure how much time recording adds to a request
	go test -run '^$$' -bench . -benchmem ./tests

# Waits for a local MongoDB that was only just started, and says so when there is none.
mongo:
	@case "$(LLMTRACE_TEST_MONGO_URL)" in \
	*127.0.0.1:27017*|*localhost:27017*) \
		for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do \
			if bash -c 'echo > /dev/tcp/127.0.0.1/27017' 2> /dev/null; then exit 0; fi; sleep 1; \
		done; \
		echo "MongoDB isn't running. Start it with: sudo systemctl start mongod"; exit 1 ;; \
	esac
