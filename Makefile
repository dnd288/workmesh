.PHONY: all ui build test test-race vet doctor validate clean

BINARY := workmesh

all: build

ui:
	cd web && bun install && bun run build

build: ui
	go build -o $(BINARY) ./cmd/workmesh

build-go:
	go build -o $(BINARY) ./cmd/workmesh

test:
	go test ./...

test-race:
	go test -race -count=1 ./...

vet:
	go vet ./...

validate: build-go
	./$(BINARY) validate

doctor: build-go
	./$(BINARY) doctor

clean:
	rm -f $(BINARY)
	rm -rf web/dist/*
