.PHONY: build test vet check run clean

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

clean:
	rm -rf bin
