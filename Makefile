DATABASE_URL ?= postgres://clearledger:clearledger@localhost:5433/clearledger?sslmode=disable

.PHONY: up down clean-infra ps logs migrate-up migrate-down psql run-api build vet fmt test

# Start local backing infrastructure (PostgreSQL 16, Redis 7, Kafka KRaft)
up:
	docker compose up -d --wait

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

# Apply / roll back SQL schema migrations using golang-migrate
migrate-up:
	migrate -path migrations -database "$(DATABASE_URL)" up

migrate-down:
	migrate -path migrations -database "$(DATABASE_URL)" down 1

# Open an interactive psql shell inside the Postgres container
psql:
	docker exec -it clearledger-postgres psql -U clearledger -d clearledger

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
