.PHONY: dev test build panel

BIN := bin/arcdn
WEB_DEPS := web/node_modules/.package-lock.json

# Memuat .env kalau ada, lalu menjalankan server.
dev:
	@set -a; [ ! -f .env ] || . ./.env; set +a; go run ./cmd/arcdn serve

test: $(WEB_DEPS)
	go vet ./...
	go test ./...
	cd web && npx tsc && npm test

# Panel dibangun dulu karena hasilnya ditanam ke binary.
build: panel
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o $(BIN) ./cmd/arcdn

panel: $(WEB_DEPS)
	cd web && npm run build

$(WEB_DEPS): web/package-lock.json
	cd web && npm ci
	@touch $@
