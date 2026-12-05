GO ?= $(shell command -v go 2>/dev/null || echo /opt/homebrew/bin/go)
SWIFTC ?= swiftc
APP_NAME := GameTranslator
APP_DIR := build/$(APP_NAME).app
MACOS_DIR := $(APP_DIR)/Contents/MacOS
COMMIT_SHA ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
VERSION_TAG ?= dev
VERSION_LDFLAGS := -X game-translator/internal/version.Commit=$(COMMIT_SHA) -X game-translator/internal/version.Tag=$(VERSION_TAG)

.PHONY: all build build-macos build-windows build-all test run clean

all: build

test:
	$(GO) test -v ./internal/core/... ./internal/config/... ./internal/translate/... ./internal/updater/...

build: build-macos

build-macos: $(MACOS_DIR)/translator-helper $(MACOS_DIR)/game-translator
	cp packaging/macos/Info.plist $(APP_DIR)/Contents/Info.plist
	codesign --force --deep --sign - $(APP_DIR)
	@echo "✅ macOS 版編譯完成：$(APP_DIR)"

build-windows:
	mkdir -p build
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build -ldflags="-H windowsgui -s -w $(VERSION_LDFLAGS)" -o build/$(APP_NAME).exe ./cmd/app
	@echo "✅ Windows 版交叉編譯完成：build/$(APP_NAME).exe"

build-all: build-macos build-windows

$(MACOS_DIR)/translator-helper: internal/translate/apple_helper/main.swift
	mkdir -p $(MACOS_DIR)
	$(SWIFTC) -O -parse-as-library \
		-framework Foundation \
		-framework Translation \
		-framework NaturalLanguage \
		-o $(MACOS_DIR)/translator-helper \
		internal/translate/apple_helper/main.swift

$(MACOS_DIR)/game-translator: $(shell find cmd internal -name '*.go' -o -name '*.m' -o -name '*.h')
	mkdir -p $(MACOS_DIR)
	CGO_ENABLED=1 $(GO) build -ldflags="$(VERSION_LDFLAGS)" -o $(MACOS_DIR)/game-translator ./cmd/app

run: build
	open $(APP_DIR)

clean:
	rm -rf build
