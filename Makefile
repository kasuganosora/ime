SHELL := /bin/bash

BUILD_DIR := build
INCLUDE_DIR := include
CPP_WRAPPER_DIR := wrappers/cpp
VERSION := 1.0.0

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
    SHARED_EXT := dylib
    RUN_RPATH_FLAG := -Wl,-rpath,$(abspath $(BUILD_DIR))
else ifeq ($(OS),Windows_NT)
    SHARED_EXT := dll
    RUN_RPATH_FLAG :=
else
    SHARED_EXT := so
    RUN_RPATH_FLAG := -Wl,-rpath,$(abspath $(BUILD_DIR))
endif

SHARED_LIB := $(BUILD_DIR)/libimecore.$(SHARED_EXT)
STATIC_LIB := $(BUILD_DIR)/libimecore.a
PKGCONFIG_FILE := $(BUILD_DIR)/imecore.pc
CLI_BIN := $(BUILD_DIR)/imecore-cli
C_TEST_BIN := $(BUILD_DIR)/smoke_test
CPP_TEST_BIN := $(BUILD_DIR)/wrapper_test

CC ?= gcc
CXX ?= g++

.PHONY: all shared static cli test test-go test-c test-cpp fcitx5 ibus linux test-ibus clean

all: shared cli

$(BUILD_DIR):
	@mkdir -p $(BUILD_DIR)

shared: $(BUILD_DIR)
	CGO_ENABLED=1 go build -buildmode=c-shared -o $(SHARED_LIB) ./capi
	@rm -f $(BUILD_DIR)/libimecore.h
	@printf 'prefix=%s\nexec_prefix=$${prefix}\nlibdir=$${prefix}/build\nincludedir=$${prefix}/include\n\nName: imecore\nDescription: Cross-platform Pinyin IME core dynamic library\nVersion: %s\nLibs: -L$${libdir} -limecore\nCflags: -I$${includedir}\n' \
		"$(abspath .)" "$(VERSION)" > $(PKGCONFIG_FILE)
	@echo "Built $(SHARED_LIB) and $(PKGCONFIG_FILE)"

static: $(BUILD_DIR)
	CGO_ENABLED=1 go build -buildmode=c-archive -o $(STATIC_LIB) ./capi
	@rm -f $(BUILD_DIR)/libimecore.h
	@echo "Built $(STATIC_LIB)"

cli: $(BUILD_DIR)
	go build -o $(CLI_BIN) ./cmd/imecore-cli
	@echo "Built $(CLI_BIN)"

test-go:
	go vet ./core/... ./cmd/... ./capi/...
	go test -race -count=1 ./core/...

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

fcitx5: shared
	cmake -S wrappers/linux -B $(BUILD_DIR)/fcitx5
	cmake --build $(BUILD_DIR)/fcitx5
	@echo "Built $(BUILD_DIR)/fcitx5/libimecore-fcitx5.so"

ibus: shared
	cmake -S wrappers/ibus -B $(BUILD_DIR)/ibus
	cmake --build $(BUILD_DIR)/ibus
	@echo "Built $(BUILD_DIR)/ibus/ibus-engine-imecore"

linux: fcitx5 ibus

test-ibus: ibus
	wrappers/ibus/verify_ibus.sh

clean:
	rm -rf $(BUILD_DIR)
