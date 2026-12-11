GO ?= go
TARGET ?= linux/amd64
EDITION ?= system

.PHONY: build build-windows build-all run clean release package-release macos-app windows-installer

# Make only builds and packages Jeyvo; all tests and static checks run in CI.
build:
	./scripts/build_target.sh $(shell $(GO) env GOOS) $(shell $(GO) env GOARCH)

build-windows:
	./scripts/build_target.sh windows amd64

build-all:
	./scripts/build_all.sh

run:
	$(GO) run -ldflags "-X main.version=$$(python3 scripts/version.py --build)" ./cmd/jeyvo

clean:
	rm -rf dist

release:
	python3 scripts/version.py --release
	./scripts/build_target.sh $(word 1,$(subst /, ,$(TARGET))) $(word 2,$(subst /, ,$(TARGET)))
	$(MAKE) package-release

package-release:
	python3 scripts/version.py --release
	python3 scripts/package_release.py --target $(TARGET) --edition $(EDITION) $(if $(FFMPEG_DIR),--ffmpeg-dir "$(FFMPEG_DIR)") $(if $(FFMPEG_LICENSE),--ffmpeg-license "$(FFMPEG_LICENSE)") $(if $(FFMPEG_SOURCE_URL),--ffmpeg-source-url "$(FFMPEG_SOURCE_URL)")

macos-app:
	python3 scripts/version.py --release
	./scripts/build_target.sh darwin amd64
	./scripts/build_target.sh darwin arm64
	EDITION=$(EDITION) ./scripts/build_macos_app.sh
	EDITION=$(EDITION) ./scripts/package_macos_app.sh

windows-installer:
	python3 scripts/version.py --release
	./scripts/build_target.sh windows amd64
	$(MAKE) package-release TARGET=windows/amd64 EDITION=$(EDITION)
	pwsh -NoProfile -File packaging/windows/build_installer.ps1 -Edition $(EDITION)
