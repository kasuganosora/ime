SHELL := /bin/bash

BUILD_DIR ?= build
SORA_JA_PACK_DIR ?= $(BUILD_DIR)/ja-pack
INCLUDE_DIR := include
CPP_WRAPPER_DIR := wrappers/cpp
VERSION ?= 1.5.1
SONAME_MAJOR := 0
GO_BUILDFLAGS ?=
GO_EXTRA_LDFLAGS ?=
GO_LDFLAGS = -ldflags "$(strip $(GO_EXTRA_LDFLAGS) -X github.com/kasuganosora/ime/core.Version=$(VERSION))"

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
    SHARED_EXT := dylib
    RUN_RPATH_FLAG := -Wl,-rpath,$(abspath $(BUILD_DIR))
    SONAME_LDFLAGS :=
else ifeq ($(OS),Windows_NT)
    SHARED_EXT := dll
    RUN_RPATH_FLAG :=
    SONAME_LDFLAGS :=
else
    SHARED_EXT := so
    RUN_RPATH_FLAG := -Wl,-rpath,$(abspath $(BUILD_DIR))
    SONAME_LDFLAGS := -Wl,-soname,libimecore.so.$(SONAME_MAJOR)
endif

SHARED_LIB := $(BUILD_DIR)/libimecore.$(SHARED_EXT)
STATIC_LIB := $(BUILD_DIR)/libimecore.a
PKGCONFIG_FILE := $(BUILD_DIR)/imecore.pc
CLI_BIN := $(BUILD_DIR)/imecore-cli
C_TEST_BIN := $(BUILD_DIR)/smoke_test
CPP_TEST_BIN := $(BUILD_DIR)/wrapper_test

# GNU make sets CC=cc by default; only keep a caller override.
ifeq ($(origin CC),default)
    CC := gcc
endif
ifeq ($(origin CXX),default)
    CXX := g++
endif
PREFIX ?= /usr
MULTIARCH := $(shell dpkg-architecture -qDEB_HOST_MULTIARCH 2>/dev/null)
ifeq ($(MULTIARCH),)
    MULTIARCH := $(shell gcc -print-multiarch 2>/dev/null)
endif
HAS_LIB64 := $(shell if [ "$$(getconf LONG_BIT 2>/dev/null)" = "64" ] && [ -d /usr/lib64 ] && [ ! -L /usr/lib64 ]; then echo 1; fi)
ifeq ($(PREFIX),/usr)
    ifneq ($(MULTIARCH),)
        LIBDIR ?= $(PREFIX)/lib/$(MULTIARCH)
    else ifeq ($(HAS_LIB64),1)
        LIBDIR ?= $(PREFIX)/lib64
    else
        LIBDIR ?= $(PREFIX)/lib
    endif
else
    LIBDIR ?= $(PREFIX)/lib
endif
LIBEXECDIR ?= $(PREFIX)/libexec
DATADIR ?= $(PREFIX)/share
DESTDIR ?=

.PHONY: all shared static cli preferences test test-go test-c test-cpp test-install fcitx5 ibus linux test-ibus test-fcitx5 deb rpm sdk packages install install-ja uninstall-ja uninstall clean

all: shared cli

$(BUILD_DIR):
	@mkdir -p $(BUILD_DIR)

shared: $(BUILD_DIR)
	CGO_ENABLED=1 CGO_LDFLAGS="$(strip $(CGO_LDFLAGS) $(SONAME_LDFLAGS))" \
		go build $(GO_BUILDFLAGS) $(GO_LDFLAGS) -buildmode=c-shared -o $(SHARED_LIB) ./capi
	@rm -f $(BUILD_DIR)/libimecore.h
ifeq ($(SHARED_EXT),so)
	@ln -sf libimecore.so $(BUILD_DIR)/libimecore.so.$(SONAME_MAJOR)
endif
	@printf 'prefix=%s\nexec_prefix=$${prefix}\nlibdir=$${prefix}/build\nincludedir=$${prefix}/include\n\nName: imecore\nDescription: Cross-platform Pinyin IME core dynamic library\nVersion: %s\nLibs: -L$${libdir} -limecore\nCflags: -I$${includedir}\n' \
		"$(abspath .)" "$(VERSION)" > $(PKGCONFIG_FILE)
	@echo "Built $(SHARED_LIB) and $(PKGCONFIG_FILE)"

static: $(BUILD_DIR)
	CGO_ENABLED=1 go build $(GO_BUILDFLAGS) $(GO_LDFLAGS) -buildmode=c-archive -o $(STATIC_LIB) ./capi
	@rm -f $(BUILD_DIR)/libimecore.h
	@echo "Built $(STATIC_LIB)"

cli: $(BUILD_DIR)
	go build $(GO_BUILDFLAGS) $(GO_LDFLAGS) -o $(CLI_BIN) ./cmd/imecore-cli
	@echo "Built $(CLI_BIN)"

preferences: $(BUILD_DIR)
	cd cmd/sora-preferences && go build $(GO_BUILDFLAGS) $(GO_LDFLAGS) -o "$(abspath $(BUILD_DIR))/sora-preferences" .

test-go:
ifeq ($(UNAME_S),Linux)
	cd cmd/sora-preferences && go test ./...
endif
	go vet ./core/... ./cmd/... ./capi/... ./tools/...
	go test -race -count=1 ./core/... ./cmd/... ./tools/...
	CGO_ENABLED=1 go test -tags capi_jatest -count=1 ./capi

test-c: shared
	$(CC) -std=c11 -Wall -Wextra -Werror -I$(INCLUDE_DIR) capi/tests/smoke_test.c \
		-L$(BUILD_DIR) -limecore $(RUN_RPATH_FLAG) -o $(C_TEST_BIN)
	$(C_TEST_BIN)

test-cpp: shared
	$(CXX) -std=c++17 -Wall -Wextra -Werror -pthread -I$(INCLUDE_DIR) -I$(CPP_WRAPPER_DIR) \
		capi/tests/wrapper_test.cpp -L$(BUILD_DIR) -limecore $(RUN_RPATH_FLAG) -o $(CPP_TEST_BIN)
	$(CPP_TEST_BIN)

test: test-go test-c test-cpp cli
	$(CLI_BIN) nihao zhongguo beijingdaxue rengongzhineng

fcitx5: shared preferences
	cmake -S wrappers/linux -B $(BUILD_DIR)/fcitx5 \
		-DCMAKE_CXX_COMPILER=$(CXX) \
		-DCMAKE_INSTALL_PREFIX=$(PREFIX) \
		-DIMECORE_LIB_DIR=$(abspath $(BUILD_DIR)) \
		-DIMECORE_INSTALL_LIBDIR=$(LIBDIR) \
		-DIMECORE_VERSION=$(VERSION)
	cmake --build $(BUILD_DIR)/fcitx5
	@echo "Built $(BUILD_DIR)/fcitx5/libimecore-fcitx5.so"

ibus: shared preferences
	cmake -S wrappers/ibus -B $(BUILD_DIR)/ibus \
		-DCMAKE_C_COMPILER=$(CC) \
		-DCMAKE_INSTALL_PREFIX=$(PREFIX) \
		-DIMECORE_LIB_DIR=$(abspath $(BUILD_DIR)) \
		-DIMECORE_INSTALL_LIBDIR=$(LIBDIR) \
		-DIMECORE_VERSION=$(VERSION)
	cmake --build $(BUILD_DIR)/ibus
	@echo "Built $(BUILD_DIR)/ibus/ibus-engine-imecore"

linux: fcitx5 ibus

install:
	@test -f "$(BUILD_DIR)/libimecore.so" || { echo "run make linux first" >&2; exit 1; }
	@test -f "$(BUILD_DIR)/fcitx5/libimecore-fcitx5.so" || { echo "run make linux first" >&2; exit 1; }
	@test -x "$(BUILD_DIR)/ibus/ibus-engine-imecore" || { echo "run make linux first" >&2; exit 1; }
	@test -x "$(BUILD_DIR)/sora-preferences" || { echo "run make linux first" >&2; exit 1; }
	install -Dm755 "$(BUILD_DIR)/sora-preferences" "$(DESTDIR)$(PREFIX)/bin/sora-preferences"
	install -Dm644 cmd/sora-preferences/ibus-setup-sora.desktop "$(DESTDIR)$(DATADIR)/applications/ibus-setup-sora.desktop"
	install -d "$(DESTDIR)$(LIBDIR)" "$(DESTDIR)$(DATADIR)/imecore"
	install -m 755 "$(BUILD_DIR)/libimecore.so" "$(DESTDIR)$(LIBDIR)/libimecore.so.$(SONAME_MAJOR).$(VERSION)"
	ln -sf "libimecore.so.$(SONAME_MAJOR).$(VERSION)" "$(DESTDIR)$(LIBDIR)/libimecore.so.$(SONAME_MAJOR)"
	ln -sf "libimecore.so.$(SONAME_MAJOR)" "$(DESTDIR)$(LIBDIR)/libimecore.so"
	install -m 644 dicts/imecore_dict.bin dicts/imecore_bigram.bin dicts/imecore_rerank.bin \
		dicts/imecore_assoc.bin dicts/imecore_assoc_rank.bin dicts/imecore_radical.bin \
		dicts/THIRD_PARTY_NOTICES.md "$(DESTDIR)$(DATADIR)/imecore/"
	DESTDIR="$(DESTDIR)" cmake --install "$(BUILD_DIR)/fcitx5" --prefix "$(PREFIX)"
	DESTDIR="$(DESTDIR)" cmake --install "$(BUILD_DIR)/ibus" --prefix "$(PREFIX)"
	rm -f "$(DESTDIR)$(DATADIR)/fcitx5/inputmethod/imecore.conf"
	rm -f "$(DESTDIR)$(DATADIR)/ibus/component/imecore.xml"
	@echo "Installed Sora Fcitx5 addon and IBus engine under $(DESTDIR)$(PREFIX)"

install-ja:
	@test -s "$(SORA_JA_PACK_DIR)/manifest.json" || { echo "run scripts/build-ja-pack.sh --out $(SORA_JA_PACK_DIR) first" >&2; exit 1; }
	install -d "$(DESTDIR)$(DATADIR)/imecore/ja"
	install -m 644 \
		"$(SORA_JA_PACK_DIR)/manifest.json" \
		"$(SORA_JA_PACK_DIR)/system.jadict" \
		"$(SORA_JA_PACK_DIR)/conn.bin" \
		"$(SORA_JA_PACK_DIR)/LICENSE.azookey.txt" \
		"$(DESTDIR)$(DATADIR)/imecore/ja/"
	@echo "Installed Sora Japanese data pack into $(DESTDIR)$(DATADIR)/imecore/ja"

uninstall-ja:
	rm -f \
		"$(DESTDIR)$(DATADIR)/imecore/ja/manifest.json" \
		"$(DESTDIR)$(DATADIR)/imecore/ja/system.jadict" \
		"$(DESTDIR)$(DATADIR)/imecore/ja/conn.bin" \
		"$(DESTDIR)$(DATADIR)/imecore/ja/LICENSE.azookey.txt"
	-@rmdir "$(DESTDIR)$(DATADIR)/imecore/ja" 2>/dev/null
	-@rmdir "$(DESTDIR)$(DATADIR)/imecore" 2>/dev/null
	@echo "Removed Sora Japanese data pack from $(DESTDIR)$(DATADIR)/imecore/ja"

uninstall:
	rm -f "$(DESTDIR)$(PREFIX)/bin/sora-preferences" "$(DESTDIR)$(DATADIR)/applications/ibus-setup-sora.desktop"
	rm -f "$(DESTDIR)$(LIBDIR)"/libimecore.so* "$(DESTDIR)$(PREFIX)/lib"/libimecore.so* "$(DESTDIR)$(PREFIX)/lib64"/libimecore.so*
	rm -f "$(DESTDIR)$(LIBDIR)/fcitx5/libimecore-fcitx5.so" "$(DESTDIR)$(PREFIX)/lib/fcitx5/libimecore-fcitx5.so" "$(DESTDIR)$(PREFIX)/lib64/fcitx5/libimecore-fcitx5.so"
	rm -f "$(DESTDIR)$(DATADIR)/fcitx5/addon/imecore.conf"
	rm -f "$(DESTDIR)$(DATADIR)/fcitx5/inputmethod/imecore.conf"
	rm -f "$(DESTDIR)$(DATADIR)/fcitx5/inputmethod/sora.conf"
	rm -f "$(DESTDIR)$(DATADIR)/fcitx5/inputmethod/sora-ja.conf"
	rm -f "$(DESTDIR)$(LIBEXECDIR)/ibus-engine-imecore"
	rm -f "$(DESTDIR)$(DATADIR)/ibus/component/imecore.xml"
	rm -f "$(DESTDIR)$(DATADIR)/ibus/component/sora.xml"
	rm -f "$(DESTDIR)$(DATADIR)/icons/hicolor/scalable/apps/ibus-sora.svg"
	rm -f "$(DESTDIR)$(DATADIR)/icons/hicolor/scalable/apps/fcitx-sora.svg"
	rm -f "$(DESTDIR)$(DATADIR)/imecore"/imecore_dict.bin \
		"$(DESTDIR)$(DATADIR)/imecore"/imecore_bigram.bin \
		"$(DESTDIR)$(DATADIR)/imecore"/imecore_rerank.bin \
		"$(DESTDIR)$(DATADIR)/imecore"/imecore_assoc.bin \
		"$(DESTDIR)$(DATADIR)/imecore"/imecore_assoc_rank.bin \
		"$(DESTDIR)$(DATADIR)/imecore"/imecore_radical.bin \
		"$(DESTDIR)$(DATADIR)/imecore"/THIRD_PARTY_NOTICES.md
	-@rmdir "$(DESTDIR)$(DATADIR)/imecore" 2>/dev/null
	@echo "Removed Sora Fcitx5 addon and IBus engine from $(DESTDIR)$(PREFIX)"

test-ibus: ibus
	wrappers/ibus/verify_ibus.sh
	wrappers/ibus/verify_ibus.sh --missing

test-fcitx5: fcitx5
	wrappers/linux/verify_fcitx5.sh
	wrappers/linux/verify_fcitx5_ja.sh
	wrappers/linux/verify_fcitx5_ja.sh --missing

test-install:
	./scripts/test-install-linux.sh

deb:
	./scripts/build-deb.sh

rpm:
	./scripts/build-rpm.sh

sdk:
ifeq ($(OS),Windows_NT)
	pwsh -NoProfile -File ./scripts/build-sdk.ps1
else
	bash ./scripts/build-sdk.sh
endif

packages: deb rpm

clean:
	rm -rf $(BUILD_DIR) dist
