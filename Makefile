.PHONY: build test vet check run clean backup-test benchmark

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

# The M2 retrieval benchmark and placement check on the seeded dataset,
# printed (docs/M2-benchmark.md). Both run in check too, silently.
benchmark:
	go test ./internal/bench -run TestRetrievalBenchmark -count=1 -v
	go test ./internal/jobs -run TestPlaceSeededDataset -count=1 -v

clean:
	rm -rf bin
