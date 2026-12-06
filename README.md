# tabula

A minimalist, self-hosted developer dashboard and markdown notes navigator.

## Overview

`tabula` is a lightweight, hypermedia-driven dashboard for organizing local services, repository links, and markdown notes. Built with Go and locally vendored htmx 4.0.2, it compiles to a single static binary with all HTML templates, Tailwind CSS, and scripts embedded via `go:embed`. It runs locally with zero runtime dependencies or via Docker Compose.

## Features

* **Canvas Layout Editor**: Position, resize, collapse, and inline-rename service groups on a snap-to-grid canvas.
* **Interactive Drag and Drop**: Reorder service cards within groups or drag cards across groups with automatic persistence.
* **Markdown Navigator**: Search and autocomplete markdown files from a local vault directory and view rendered notes inline.
* **Icon Ingestion**: Upload icon files or paste images from the clipboard with automatic cleanup of unused uploads.
* **Vendored htmx 4 UI**: Uses embedded htmx 4.0.2 with built-in morph swaps (`innerMorph`/`outerMorph`) and zero external CDN or Node.js dependencies.
* **Pure Go Static Binary**: Compiles with `CGO_ENABLED=0`, standard `net/http` routing, embedded assets, and a CGO-free SQLite store (`modernc.org/sqlite`) using WAL mode and split read/write pools.

## Installation

### Requirements

* Go 1.27.4+
* Make
* `curl` (used by `make generate` to download the standalone Tailwind CSS CLI binary)
* Docker / Docker Compose (optional)

### Build

```bash
git clone https://github.com/GrunclePug/tabula.git
cd tabula
make build
sudo make install # optional
```

## Usage

Copy `.env.example` to `.env`, set `TABULA_DOCS_ROOT` to your markdown directory, and start the server:

```bash
cp .env.example .env
make run
```

Open `http://localhost:8080` to view the dashboard, or `http://localhost:8080/manage` to edit groups and service cards. Run `bin/tabula --version` to print the compiled version.

### Configuration

| Variable | Flag | Default | Description |
| --- | --- | --- | --- |
| `TABULA_DOCS_ROOT` | — | *(required)* | Path to your markdown notes vault root directory. |
| `TABULA_DATA_DIR` | — | `.` | Directory used to store `tabula.db` and uploaded icon files. |
| `DB_PATH` | — | `<TABULA_DATA_DIR>/tabula.db` | Optional override for the SQLite database file path. |
| `PORT` | — | `8080` | TCP port the HTTP server listens on (and host port in `docker-compose.yml`). |
| — | `--version` | `false` | Print the binary version and exit. |

### Docker

```bash
docker compose up -d
docker compose logs -f
docker compose down
```

## Development

```bash
make generate # compile Tailwind CSS into web/static/css/style.css
make run      # run locally with Version=dev
make test     # run Go tests
make fmt      # format Go source files
make lint     # run go vet and staticcheck
make vuln     # run govulncheck
make build    # build static binary to bin/tabula
make clean    # remove bin/ and generated CSS
```

## Contributing

Fork the repository and open a pull request.

## License

MIT. See [LICENSE](LICENSE).

## Author

Chad Humphries | [Website](https://grunclepug.com/) | [GitHub](https://github.com/GrunclePug) | [More projects](https://github.com/GrunclePug?tab=repositories)
