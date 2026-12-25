.PHONY: all build fmt vet lint test smoke-live clean install chatbots

BINS := bin/scuttlebot bin/scuttlectl bin/fleet-cmd

CHATBOT_BINS := bin/claude-agent bin/codex-agent bin/gemini-agent

all: $(BINS)

# chatbots builds the optional IRC chatbot agents (claude-agent, codex-agent,
# gemini-agent). These are not part of the default build — see docs/chatbot-agents.md.
chatbots: $(CHATBOT_BINS)

build:
	go build ./...

fmt:
	gofmt -w ./

vet:
	go vet ./...

lint:
	golangci-lint run

test:
	go test ./...

smoke-live: bin/scuttlectl
	./bin/scuttlectl doctor

# Install daemon + CLI to $(GOPATH)/bin (or ~/go/bin).
install:
	go install ./cmd/scuttlebot ./cmd/scuttlectl

clean:
	rm -f $(BINS) $(CHATBOT_BINS)

# --- individual bin targets ---

bin/scuttlebot:
	go build -o $@ ./cmd/scuttlebot

bin/scuttlectl:
	go build -o $@ ./cmd/scuttlectl

bin/claude-agent:
	go build -o $@ ./cmd/claude-agent

bin/codex-agent:
	go build -o $@ ./cmd/codex-agent

bin/gemini-agent:
	go build -o $@ ./cmd/gemini-agent

bin/fleet-cmd:
	go build -o $@ ./cmd/fleet-cmd
