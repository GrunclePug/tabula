APP              = tabula
VERSION         ?= 0.2.0
PREFIX          ?= /usr/local

GO               = go
TAILWIND_VERSION = v4.3.5
TAILWIND_ASSET  ?= tailwindcss-linux-x64
TAILWIND        ?= bin/$(TAILWIND_ASSET)-$(TAILWIND_VERSION)

LDFLAGS          = -s -w -X main.Version=$(VERSION)
