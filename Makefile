.PHONY: dev test build

BIN := bin/arcdn

# Memuat .env kalau ada, lalu menjalankan server.
dev:
	@set -a; [ ! -f .env ] || . ./.env; set +a; go run ./cmd/arcdn serve

test:
	go vet ./...
	go test ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BIN) ./cmd/arcdn
