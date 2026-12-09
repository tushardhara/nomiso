.PHONY: build test vet check run clean backup-test

build:
	go build -o bin/nomisod ./cmd/nomisod
	go build -o bin/nomiso ./cmd/nomiso

test:
	go test ./...

vet:
	go vet ./...

check: vet test build

run: build
	./bin/nomisod -listen :8080

# Litestream replicate-and-restore round trip on a local file replica
# (docs/BACKUP.md). Needs litestream and sqlite3; not part of check.
backup-test:
	./scripts/backup-roundtrip.sh

clean:
	rm -rf bin
