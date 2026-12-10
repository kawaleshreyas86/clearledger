.PHONY: up down ps logs run-api build vet fmt test

# Start local backing infrastructure (PostgreSQL 16, Redis 7, Kafka KRaft)
up:
	docker compose up -d

# Stop and remove containers (preserves volumes)
down:
	docker compose down

# Stop and wipe volumes for a completely clean slate
clean-infra:
	docker compose down -v

ps:
	docker compose ps

logs:
	docker compose logs -f

# Run the Ledger HTTP API locally
run-api:
	go run ./cmd/api

# Compile all packages
build:
	go build ./...

# Static analysis & formatting
vet:
	go vet ./...

fmt:
	gofmt -s -w .

# Run unit tests with Go's race detector enabled
test:
	go test -race -v ./...
