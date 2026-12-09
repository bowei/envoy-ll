.PHONY: build test clean gen-protodocs gen-envoy gen-envoy-offline gen-examples envoy-upgrade-report test-envoy-oracle verify-gen

GIT_COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS    := -X github.com/envoy-little-lang/ell/internal/cli.Commit=$(GIT_COMMIT)

build:
	go build -ldflags "$(LDFLAGS)" -o bin/ell ./cmd/ell

test:
	go test -race ./...

gen-protodocs:
	./scripts/gen-protodocs.sh

gen-envoy:
	go run ./cmd/gen-envoy-pins --lang-ref docs/language-reference.html
	go run ./cmd/gen-envoyv3init
	./scripts/gen-protodocs.sh
	$(MAKE) gen-examples

gen-envoy-offline:
	go run ./cmd/gen-envoy-pins --lang-ref docs/language-reference.html
	go run ./cmd/gen-envoyv3init
	./scripts/gen-protodocs.sh --no-fetch
	$(MAKE) gen-examples

gen-examples: build
	@./bin/ell diff --html -o examples/diff/diff.html examples/diff/before.ell examples/diff/after.ell; \
		rc=$$?; \
		if [ $$rc -ne 0 ] && [ $$rc -ne 3 ]; then exit $$rc; fi

envoy-upgrade-report:
	./scripts/envoy-upgrade-report.sh

test-envoy-oracle:
	./scripts/run-envoy-oracle.sh

verify-gen: build
	go run ./cmd/gen-envoy-pins --lang-ref docs/language-reference.html --check
	go run ./cmd/gen-envoyv3init --check
	@tmp_gz=$$(mktemp); tmp_html=$$(mktemp); \
		trap 'rm -f "$$tmp_gz" "$$tmp_html"' EXIT; \
		OUT_GZ="$$tmp_gz" ./scripts/gen-protodocs.sh --no-fetch; \
		cmp -s "$$tmp_gz" internal/protodocs/envoy_v3_docs.json.gz || \
			(echo "internal/protodocs/envoy_v3_docs.json.gz is not reproducible or is out of date; run 'make gen-envoy'" >&2; exit 1); \
		./bin/ell diff --html -o "$$tmp_html" examples/diff/before.ell examples/diff/after.ell; \
		rc=$$?; if [ $$rc -ne 0 ] && [ $$rc -ne 3 ]; then exit $$rc; fi; \
		cmp -s "$$tmp_html" examples/diff/diff.html || \
			(echo "examples/diff/diff.html is out of date; run 'make gen-examples'" >&2; exit 1); \
		echo "All generated Envoy pin, protodocs, and example artifacts are up to date and byte-identical."

clean:
	rm -rf bin
