include config.mk

.PHONY: all generate build run test fmt lint vuln clean install uninstall

all: build

$(TAILWIND):
	mkdir -p $(dir $(TAILWIND))
	curl -fsSL -o $(TAILWIND) https://github.com/tailwindlabs/tailwindcss/releases/download/$(TAILWIND_VERSION)/$(TAILWIND_ASSET)
	chmod 755 $(TAILWIND)

generate: $(TAILWIND)
	$(TAILWIND) -i web/static/css/input.css -o web/static/css/style.css --minify

build: generate
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(APP) ./cmd/$(APP)

run: generate
	$(GO) run ./cmd/$(APP)

test: generate
	$(GO) test -v ./...

fmt:
	$(GO) fmt ./...

lint: generate
	$(GO) vet ./...
	$(GO) tool staticcheck ./...

vuln: generate
	$(GO) tool govulncheck ./...

clean:
	rm -rf bin/ web/static/css/style.css

# install only copies; it does not build, so `sudo make install` never leaves
# root-owned build output behind. Run `make build` first.
install:
	@test -f bin/$(APP) || { echo "bin/$(APP) not found; run 'make build' first" >&2; exit 1; }
	mkdir -p $(DESTDIR)$(PREFIX)/bin
	cp -f bin/$(APP) $(DESTDIR)$(PREFIX)/bin/$(APP)
	chmod 755 $(DESTDIR)$(PREFIX)/bin/$(APP)

uninstall:
	rm -f $(DESTDIR)$(PREFIX)/bin/$(APP)
