# Forge build. `make` builds the web dashboard and embeds it in the binary.
.PHONY: all web forge test check smoke failure demo bench clean

all: web forge

web:
	cd web && npm ci && npm run build

forge:
	CGO_ENABLED=0 go build -o forge ./cmd/forge

test:
	go vet ./...
	go test -race ./...
	cd web && npm run typecheck && npm run lint && npm test

check: test
	@test -z "$$(gofmt -l .)" || (gofmt -l . && echo "gofmt needed" && exit 1)

smoke:
	./scripts/smoke.sh

failure:
	./scripts/failure.sh

demo:
	./scripts/demo.sh

bench:
	go test -run '^$$' -bench . -benchtime 20x ./internal/correlate/ ./internal/collectors/network/ ./internal/collectors/projects/ ./internal/store/
	./scripts/bench-cli.sh 10

clean:
	rm -f forge
	find internal/webui/dist -mindepth 1 ! -name .keep -delete
