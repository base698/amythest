.PHONY: all assets typecheck build build-amy build-collector build-strand install-amy run test test-short compat compat-beads clean

all: build build-amy build-collector build-strand

node_modules: package.json
	npm install
	@touch node_modules

typecheck: node_modules
	npm run typecheck

assets: node_modules
	node web/build.mjs

build: assets
	go build -o bin/amythest ./cmd/amythest

# The local Work collector is pure Go and needs no web assets.
build-collector:
	go build -o bin/amythest-collector ./cmd/amythest-collector

# amy is the terminal client; pure Go, no web assets needed.
build-amy:
	go build -o bin/amy ./cmd/amy

build-strand:
	go build -o bin/strand ./cmd/strand
	go build -o bin/strand-boards ./cmd/strand-boards
	ln -sf strand bin/st

install-amy: build-amy
	install -m 0755 bin/amy $(HOME)/bin/amy

run: assets
	go run ./cmd/amythest -vault $(HOME)/notes

# Go applies this deadline to the entire package. The real bd integration
# suites run many independent workflows in temporary repositories.
GO_TEST_TIMEOUT ?= 30m

test:
	go test -timeout $(GO_TEST_TIMEOUT) ./...

test-short:
	go test -short ./...

compat: build
	bash scripts/compat.sh

# The same suite against a Beads board store, created from a temporary copy.
compat-beads: build
	COMPAT_BACKEND=beads bash scripts/compat.sh

clean:
	rm -rf bin web/dist
