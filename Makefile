# Forge build. `make` builds the web dashboard and embeds it in the binary.
.PHONY: all web forge install test check smoke failure demo bench clean menubar menubar-install

all: web forge

web:
	cd web && npm ci && npm run build

forge:
	CGO_ENABLED=0 go build -o forge ./cmd/forge

# install copies forge to ~/bin by writing a new file and renaming it over
# the old one. Overwriting a binary in place makes macOS kill it on next run
# (its cached code signature no longer matches), including the agent's runs.
install: all
	mkdir -p $(HOME)/bin
	cp forge $(HOME)/bin/forge.new
	mv -f $(HOME)/bin/forge.new $(HOME)/bin/forge
	@echo "Installed $(HOME)/bin/forge"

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

# ForgeBar: the menu bar companion (needs Xcode command line tools).
menubar:
	mkdir -p build/ForgeBar.app/Contents/MacOS
	cp macos/ForgeBar/Info.plist build/ForgeBar.app/Contents/
	swiftc -O -swift-version 5 -o build/ForgeBar.app/Contents/MacOS/ForgeBar macos/ForgeBar/main.swift

menubar-install: menubar
	mkdir -p $(HOME)/Applications
	rm -rf $(HOME)/Applications/ForgeBar.app
	cp -R build/ForgeBar.app $(HOME)/Applications/
	open $(HOME)/Applications/ForgeBar.app

clean:
	rm -rf forge build
	find internal/webui/dist -mindepth 1 ! -name .keep -delete
