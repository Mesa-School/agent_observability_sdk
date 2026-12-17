# Short names for what you do most in this folder. Run make to list them.

# The tests write here. Each test uses a database of its own.
export LLMTRACE_TEST_MONGO_URL ?= mongodb://127.0.0.1:27017
export APP_ENV ?= local

# Where make chat listens. Change it with make chat PORT=8001.
PORT ?= 8000

# A load test's plan: rise to 100 questions a second over a minute, then to 500
# over three minutes. Change it with make load PLAN=1m:200,5m:2000.
PLAN ?= 1m:100,3m:500

.DEFAULT_GOAL := help
.PHONY: help chat logs sim load aws-programs test check cover bench mongo

help: ## List the commands
	@awk -F ':.*## ' '/^[a-z-]+:.*## / { printf "  make %-10s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

# The chatbot reads its model and MongoDB from the repository's .env.
chat logs: export CHATBOT_ENV_DIR = ../..

chat: ## Chat with the agent on http://localhost:8000, or another PORT=8001
	@go run ./examples/chatbot llmtrace:migrate
	@go run ./examples/chatbot serve --port $(PORT)

logs: ## Show the last 5 questions: input, output, and the time of each step
	@go run ./examples/chatbot chatbot:logs

# Load tests ask a simulated model and write to a database of their own on this
# machine, never to the MongoDB in .env, so that a million questions cost nothing.
SIM_ENV = LLMTRACE_MONGO_URL=mongodb://127.0.0.1:27017 LLMTRACE_DATABASE=llmtrace_load \
	OPENROUTER_API_KEY=simulated OPENROUTER_BASE_URL=http://127.0.0.1:9100/v1 OPENROUTER_MODEL=simulated/flash \
	APP_ENV=production APP_URL=http://localhost:$(PORT) TRUSTED_HOSTS=127.0.0.1,localhost SERVER_MAX_CONNECTIONS=0

sim: mongo ## Run the chatbot with a simulated model, ready for make load
	@go build -o bin/ ./examples/chatbot ./examples/loadtest/mockllm
	@ulimit -n 65536 2>/dev/null; bin/mockllm -addr 127.0.0.1:9100 & model=$$!; trap 'kill $$model' EXIT; \
	env $(SIM_ENV) bin/chatbot llmtrace:migrate && env $(SIM_ENV) bin/chatbot serve --port $(PORT)

load: ## Ask the chatbot of make sim many questions: make load PLAN=1m:100,3m:500
	@go build -o bin/ ./examples/loadtest/loadgen
	@ulimit -n 65536 2>/dev/null; bin/loadgen -plan $(PLAN) -target http://127.0.0.1:$(PORT) \
		-mongo mongodb://127.0.0.1:27017 -database llmtrace_load $(if $(NAME),-name "$(NAME)")

aws-programs: ## Build the programs of the AWS load test, for Linux on arm64
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/linux-arm64/ \
		./examples/chatbot ./examples/loadtest/mockllm ./examples/loadtest/loadgen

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
