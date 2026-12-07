.PHONY: build test clean gen-protodocs

build:
	go build -o bin/ell ./cmd/ell

test:
	go test -race ./...

gen-protodocs:
	./scripts/gen-protodocs.sh

clean:
	rm -rf bin
