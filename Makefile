GO      ?= go
PREFIX  := build/usr
KAS     ?= $(firstword $(wildcard $(HOME)/.local/kas-venv/bin/kas-container) $(shell command -v kas-container 2>/dev/null) $(HOME)/.local/kas-venv/bin/kas-container)
KAS_CONTAINER_ENGINE ?= $(if $(shell command -v podman 2>/dev/null),podman,docker)
CONTAINER_ENGINE ?= $(if $(shell command -v podman 2>/dev/null),podman,docker)
YOCTO   ?= $(HOME)/yocto
# The Yocto build directory, its sources and the update keys (ota-keys/).
WORK    ?= $(YOCTO)/kario-work
# How many bitbake tasks run at once, and make jobs in each: one per
# processor, at most one per 2 GiB of memory, a control group's limit
# counted (scripts/yocto-jobs.py); YOCTO_JOBS= sets both. kas passes the
# two to bitbake, and the kas files leave them alone.
YOCTO_JOBS ?= $(shell python3 scripts/yocto-jobs.py)
BB_NUMBER_THREADS ?= $(YOCTO_JOBS)
PARALLEL_MAKE ?= -j $(YOCTO_JOBS)
KASENV   = KAS_CONTAINER_ENGINE=$(KAS_CONTAINER_ENGINE) KAS_WORK_DIR=$(WORK) \
           DL_DIR=$(YOCTO)/cache/downloads SSTATE_DIR=$(YOCTO)/cache/sstate \
           BB_NUMBER_THREADS=$(BB_NUMBER_THREADS) PARALLEL_MAKE='$(PARALLEL_MAKE)'
# What kas builds, and where this tree is inside kas-container: /repo when
# the configuration is this tree's; the internal workspace (kario-internal)
# passes its own configuration, mounts this tree at /kario (KASRUNTIME) and
# leaves SKUYML to its configuration's includes. By default the SKU's
# board's (tools/sku.py kasfile): QEMU's, the 6T's, the QCM6490 phones'.
KASFILE ?= $(or $(shell python3 tools/sku.py kasfile $(SKU) 2>/dev/null),yocto/kas/phone-qemuarm64.yml)
KAS_KARIO ?= /repo
# This tree also at /kario, read-only: the git source of SRC=git builds, the
# same path in both workspaces, so they share bitbake's git mirror of it.
KASRUNTIME ?= -v $(CURDIR):/kario:ro
# kario-bsp, the public BSP layers (24-sku-framework.md §8.7.6): builds take
# them at the commit yocto/kas/phone-fajita.yml pins (repos.kario-bsp's tag
# and commit). make test and CI fetch that commit into build/kario-bsp for
# tools/sku.py's machine checks and the tests reading its recipes, and fail
# when they cannot; so does a build's sku-gen for a SKU whose machine is
# there (tools/sku.py bsp), first. KARIO_BSP=../kario-bsp: a checkout of
# one's own instead, taken as it is; builds take it with
# KASEXTRA=yocto/kas/local-bsp.yml, mounted at /kario-bsp in kas-container.
KARIO_BSP ?=
BSP_DIR   = $(if $(KARIO_BSP),$(abspath $(KARIO_BSP)),$(CURDIR)/build/kario-bsp)
BSPENV    = KARIO_BSP_LAYERS=$$(python3 $(CURDIR)/scripts/kario-bsp.py layers $(BSP_DIR))
KASMOUNTS = $(KASRUNTIME)$(if $(KARIO_BSP), -v $(BSP_DIR):/kario-bsp:ro)
KASCMD   = $(KASENV) $(KAS) $(if $(strip $(KASMOUNTS)),--runtime-args "$(strip $(KASMOUNTS))")
# The hardware variant built and booted (sku/skus, 24-sku-framework.md):
# sku-gen writes its files into $(WORK)/build (tools/sku.py gen --work),
# where yocto/kas/sku.yml (SKUYML) takes its sku.conf; before it, the
# SKU's other kas files (SKUEXTRA, tools/sku.py kasextra: the web view's
# for a web SKU). Both follow every configuration below, unless SKUYML is
# empty (the internal workspace's).
SKU ?= qemu-t9
SKUYML ?= yocto/kas/sku.yml
SKUEXTRA ?= $(shell python3 tools/sku.py kasextra $(SKU) 2>/dev/null)
SKUCONF = $(if $(SKUYML),$(if $(SKUEXTRA),:$(SKUEXTRA)):$(SKUYML))
# SRC=git: the recipes build one commit (REV, default HEAD) instead of the
# working tree's tarballs, the way releases build (phone-src.bbclass).
# GIT=local fetches it from this checkout (/kario in kas-container), GIT=github from
# github.com/kario-os/kario (the commit must be there). The internal workspace
# writes its own overlay (SRCGEN=).
SRC ?= tarball
REV ?= HEAD
GIT ?= local
SRCYML ?= yocto/kas/generated/src.yml
SRCGEN ?= 1
SRCCONF = $(if $(filter git,$(SRC)),:$(SRCYML))
# VERSION=0.6.0 on the command line (not from the environment): make
# yocto-build and make product check it, then build a release's version
# (tools/version-conf.py's overlay, after the others). Only for this tree's
# configuration: the internal workspace's make release writes its own
# overlay, and its VERSION reaches this make too.
VERSIONYML ?= yocto/kas/generated/version.yml
VERSIONCONF = $(if $(and $(filter command,$(origin VERSION)),$(VERSION),$(filter /repo,$(KAS_KARIO))),:$(VERSIONYML))
VERSIONQ = '$(subst ','\'',$(VERSION))'
# KASEXTRA: overlays after these, e.g. yocto/kas/phone-gui.yml (phone-gui
# in the slot, to compare) or yocto/kas/web.yml.
KASEXTRA ?=
KASCONF  = $(KASFILE)$(SKUCONF)$(SRCCONF)$(if $(KASEXTRA),:$(KASEXTRA))
KAS_WEB ?= yocto/kas/web.yml
# The pixel renderer of the host targets: phone-paint, the device's;
# RENDERER=gui/target/release/phone-gui (make gui) to compare with phone-gui.
PAINT    := paint/target/release/phone-paint
GUI      := gui/target/release/phone-gui
RENDERER ?= $(PAINT)
SRC_TAR := yocto/meta-phone/recipes-phone/phone-fw/files/phone-fw-src.tar.gz
GUI_TAR := yocto/meta-phone/recipes-phone/phone-gui/files/phone-gui-src.tar.gz
PAINT_TAR := yocto/meta-phone/recipes-phone/phone-paint/files/phone-paint-src.tar.gz
TEL_TAR := yocto/meta-phone/recipes-phone/phone-telephonyd/files/phone-telephonyd-src.tar.gz
CAPI_TAR := yocto/meta-phone/recipes-phone/phone-capi/files/phone-capi-src.tar.gz
HAL_TAR := yocto/meta-phone/recipes-phone/phone-halhost/files/phone-halhost-src.tar.gz
TEE_TAR := yocto/meta-phone/dynamic-layers/meta-arm/recipes-security/phone-tee/files/phone-tee-src.tar.gz

.PHONY: all build telephonyd capi halhost radio-selftest lsp run preview selftest selftest-baselines pixel-baselines test license-check vendor doctor gomods src-conf paint gui gui-selftest skins renderer cts pixel-selftest webview-dev web-selftest web-sandbox-test yocto-src yocto-build testmedia yocto-selftest yocto-gki-test yocto-gui yocto-gui-gpu yocto-web-test yocto-web-build yocto-bench yocto-stress yocto-run yocto-vnc sku-check bsp-fetch kernel-fetch sku-gen sku ota-keys yocto-bundle yocto-ota-test yocto-ota-cut-test yocto-ota-stall-test yocto-userdata-test yocto-fwparts-test yocto-setupwizard-test yocto-super-test yocto-uboot-test yocto-tee-test yocto-teepin-test yocto-teepin-step yocto-radio-test yocto-fajita-uboot yocto-charger-test yocto-lastboot-test yocto-statecut-test yocto-fulldata-test yocto-cryptmove-test yocto-cryptmove-step yocto-statepart-test yocto-wiperepair-test yocto-rescueerase-test yocto-shellwatchdog-test yocto-stoptimeout-test yocto-reboot-test yocto-servicepaths-test yocto-rescue-test yocto-datalocked-test yocto-ota-base yocto-ota-delta yocto-ota-release yocto-cloud-test mm-selftest publish clean

all: build

# telephonyd is C++23: GCC 14 (gcc-toolset-14 on RHEL-family hosts) or newer.
CXX23 ?= $(firstword $(wildcard /opt/rh/gcc-toolset-14/root/usr/bin/g++) $(shell command -v g++-14 2>/dev/null) g++)
CC14 ?= $(firstword $(wildcard /opt/rh/gcc-toolset-14/root/usr/bin/gcc) gcc)

build: telephonyd capi $(if $(wildcard vendor),vendor/modules.txt)
	$(GO) build -o build/bin/ ./cmd/... ./apps/... ./cts/... ./examples/...
	sh scripts/stage.sh build/bin $(PREFIX)
	python3 yocto/meta-phone/files/phone-licenses.py dev . $(PREFIX)/share/phone/licenses.zip >/dev/null

# CMake writes the compile commands of every C and C++ file; the link next
# to the sources is where clangd looks for them (make lsp).
CMAKE_DB = -DCMAKE_EXPORT_COMPILE_COMMANDS=ON
# cmake -S $(1) -B $(2). CMake refuses a cache another tree made (this tree
# copied or moved with its build/): by CMake's own two checks, the cache's
# directory and its source, such a build directory is removed first and
# configured afresh; one of this tree's own stays as it is.
cmake_conf = $(if $(filter build/%,$(2)),,$(error cmake_conf: $(2) is not below build/))$(if $(shell c=$(2)/CMakeCache.txt; \
    [ ! -f $$c ] || { [ "$$(sed -n 's/^CMAKE_CACHEFILE_DIR:INTERNAL=//p' $$c)/CMakeCache.txt" -ef $$c ] && \
    [ "$$(sed -n 's/^CMAKE_HOME_DIRECTORY:INTERNAL=//p' $$c)/CMakeLists.txt" -ef $(1)/CMakeLists.txt ]; } || echo other),rm -rf $(2) && )cmake -S $(1) -B $(2)

telephonyd:
	$(call cmake_conf,telephonyd,build/telephonyd) -G Ninja -DCMAKE_CXX_COMPILER=$(CXX23) $(CMAKE_DB) >/dev/null
	ln -sfn ../build/telephonyd/compile_commands.json telephonyd/compile_commands.json
	ninja -C build/telephonyd
	build/telephonyd/telephonyd_test

# The C ABI SDK (sdk/c) and its C++ sample app.
capi:
	$(call cmake_conf,sdk/c,build/capi) -G Ninja -DCMAKE_C_COMPILER=$(CC14) -DCMAKE_CXX_COMPILER=$(CXX23) $(CMAKE_DB) >/dev/null
	ln -sfn ../../build/capi/compile_commands.json sdk/c/compile_commands.json
	ninja -C build/capi
	build/capi/phoneui_test

# telephonyd's android-radio backend over its socket against a fake of the
# HAL host's radio relay with a vendor's radio HAL behind it
# (telephonyd/test/radio_test.py).
radio-selftest:
	$(call cmake_conf,telephonyd,build/telephonyd) -G Ninja -DCMAKE_CXX_COMPILER=$(CXX23) $(CMAKE_DB) >/dev/null
	ninja -C build/telephonyd phone-telephonyd
	python3 telephonyd/test/radio_test.py build/telephonyd/phone-telephonyd

# The HAL host (halhost/, docs/24 §8.10.4): its servicemanager and the tests
# of its parts that need no binder device; the parts on libgbinder too
# where libgbinder is installed (the image builds them all).
halhost:
	$(call cmake_conf,halhost,build/halhost) -G Ninja -DCMAKE_C_COMPILER=$(CC14) $(CMAKE_DB) >/dev/null
	ln -sfn ../build/halhost/compile_commands.json halhost/compile_commands.json
	ninja -C build/halhost
	build/halhost/halhost_test
	build/halhost/audiohal_test
	build/halhost/radio_test

# kario-jsrt (jsrt/), the runtime of TypeScript apps, on QuickJS-ng (MIT):
# a pinned release, fetched into build/ (its sources are not committed) and
# checked against its digest; QJS_CACHE keeps a copy for builds offline.
QJS_VERSION := 0.18.0
QJS_SHA256  := 28bcd89aa3683fd2a946537e5ce3f11cc46b5cbf3383c7561aaef3df5ff9f1dd
QJS_URL     := https://github.com/quickjs-ng/quickjs/archive/refs/tags/v$(QJS_VERSION).tar.gz
QJS_TAR     := build/dl/quickjs-$(QJS_VERSION).tar.gz
QJS_SRC     := build/quickjs-$(QJS_VERSION)
QJS_CACHE   ?= $(HOME)/.cache/kario
# A passing server error or dropped connection is tried again; a 404 still
# fails once the tries are spent.
FETCH       := curl -fsSL --retry 5 --retry-all-errors --retry-delay 2 --connect-timeout 30
# Kario's patch to it (MIT, as QuickJS-ng): the debugger's hooks; Yocto's
# quickjs recipe applies the same file.
QJS_PATCH   := yocto/meta-phone/recipes-phone/quickjs/files/kario-debugger.patch
# kario.db's SQLite (public domain), compiled into kario-jsrt from the
# release's amalgamation, fetched and checked the same way (sqlite.org
# publishes the SHA3-256; this is the SHA-256 of the same file). Yocto
# links oe-core's sqlite3 instead.
SQLITE_VERSION := 3540100
SQLITE_SHA256  := 926ef8d3eab93fbf6e06011901273eec076b25594a4e1cdadd50c987f4f6d64e
SQLITE_URL     := https://www.sqlite.org/2026/sqlite-autoconf-$(SQLITE_VERSION).tar.gz
SQLITE_TAR     := build/dl/sqlite-autoconf-$(SQLITE_VERSION).tar.gz
SQLITE_SRC     := build/sqlite-autoconf-$(SQLITE_VERSION)
.PHONY: jsrt tsgen

jsrt: $(QJS_SRC)/quickjs.h $(SQLITE_SRC)/sqlite3.c
	$(call cmake_conf,jsrt,build/jsrt) -G Ninja -DCMAKE_C_COMPILER=$(CC14) -DQJS_SRC=$(CURDIR)/$(QJS_SRC) -DSQLITE_SRC=$(CURDIR)/$(SQLITE_SRC) $(CMAKE_DB) >/dev/null
	ninja -C build/jsrt

# The copy in QJS_CACHE is renamed into place: a build ended while it
# copied (a killed test's, docs/40-testing.md) would leave a cut tarball
# that fails the build of every tree.
$(QJS_TAR):
	mkdir -p $(dir $@)
	if [ -f $(QJS_CACHE)/$(notdir $@) ]; then cp $(QJS_CACHE)/$(notdir $@) $@.part; else $(FETCH) -o $@.part $(QJS_URL); fi
	echo "$(QJS_SHA256)  $@.part" | sha256sum -c --quiet
	mv $@.part $@
	mkdir -p $(QJS_CACHE) && { [ -f $(QJS_CACHE)/$(notdir $@) ] || { cp $@ $(QJS_CACHE)/$(notdir $@).$$$$ && mv $(QJS_CACHE)/$(notdir $@).$$$$ $(QJS_CACHE)/$(notdir $@); }; }

$(QJS_SRC)/quickjs.h: $(QJS_TAR) $(QJS_PATCH)
	rm -rf $(QJS_SRC)
	tar -xzf $(QJS_TAR) -C build
	patch -s -d $(QJS_SRC) -p1 < $(QJS_PATCH)
	touch $@

$(SQLITE_TAR):
	mkdir -p $(dir $@)
	if [ -f $(QJS_CACHE)/$(notdir $@) ]; then cp $(QJS_CACHE)/$(notdir $@) $@.part; else $(FETCH) -o $@.part $(SQLITE_URL); fi
	echo "$(SQLITE_SHA256)  $@.part" | sha256sum -c --quiet
	mv $@.part $@
	mkdir -p $(QJS_CACHE) && { [ -f $(QJS_CACHE)/$(notdir $@) ] || { cp $@ $(QJS_CACHE)/$(notdir $@).$$$$ && mv $(QJS_CACHE)/$(notdir $@).$$$$ $(QJS_CACHE)/$(notdir $@); }; }

$(SQLITE_SRC)/sqlite3.c: $(SQLITE_TAR)
	rm -rf $(SQLITE_SRC)
	tar -xzf $(SQLITE_TAR) -C build
	touch $@

# kario-jsrt and QuickJS-ng built with AddressSanitizer and UBSan, or with
# ThreadSanitizer, each into build/jsrt-<sanitizer>, then every runtime test
# against it (docs/40-testing.md §8). The harness gives each process a
# report file of its own under reports/ there and fails the test whose
# process wrote one, printing it; GCC's runtime symbolizes in the process,
# as the runtime's seccomp filter lets no symbolizer program start. The
# compiler is the first GCC that has the sanitizer's runtime (gcc-toolset-14
# comes without ThreadSanitizer's).
JSRT_SAN_asan := -fsanitize=address,undefined
JSRT_SAN_tsan := -fsanitize=thread
jsrt_san_cc = $(firstword $(foreach c,$(CC14) $(wildcard /opt/rh/gcc-toolset-*/root/usr/bin/gcc) gcc,$(if $(filter /%,$(shell $(c) -print-file-name=lib$(1).so 2>/dev/null)),$(c))) $(CC14))
.PHONY: jsrt-asan jsrt-tsan
jsrt-asan jsrt-tsan: jsrt-%: $(QJS_SRC)/quickjs.h $(SQLITE_SRC)/sqlite3.c $(if $(wildcard vendor),vendor/modules.txt)
	$(call cmake_conf,jsrt,build/jsrt-$*) -G Ninja -DCMAKE_C_COMPILER=$(call jsrt_san_cc,$*) -DQJS_SRC=$(CURDIR)/$(QJS_SRC) -DSQLITE_SRC=$(CURDIR)/$(SQLITE_SRC) -DCMAKE_BUILD_TYPE=RelWithDebInfo \
	    -DCMAKE_C_FLAGS='$(JSRT_SAN_$*) -fno-omit-frame-pointer' -DCMAKE_EXE_LINKER_FLAGS='$(JSRT_SAN_$*)' >/dev/null
	ninja -C build/jsrt-$*
	rm -rf build/jsrt-$*/reports && mkdir -p build/jsrt-$*/reports
	KARIO_JSRT=$(CURDIR)/build/jsrt-$*/kario-jsrt KARIO_JSRT_REQUIRED=1 KARIO_JSRT_SANITIZER=$(CURDIR)/build/jsrt-$*/reports \
	    $(GO) test -count=1 -timeout 30m ./jsrt

# make build and make test build kario-jsrt, fetching the release if it is
# in neither build/dl nor QJS_CACHE: the calculator, a system app, is
# TypeScript and does not start without it.
build: jsrt
test: jsrt

# The native module of the sample examples/imgproc (22-developer-api.md
# §9.3), built for this machine into build/native/<arch>/: stage.sh puts it
# into the sample's package source, which the selftest installs; kario run
# -native build/native examples/imgproc runs the sample here.
NATIVE_ARCH := $(patsubst aarch64,arm64,$(filter x86_64 aarch64,$(shell uname -m)))
.PHONY: native-example
native-example:
	$(if $(NATIVE_ARCH),mkdir -p build/native/$(NATIVE_ARCH) && $(CC14) -shared -fPIC -O2 -Wall -Wextra -Wno-unused-parameter -Isdk/c/include \
	    -o build/native/$(NATIVE_ARCH)/imgproc.so examples/imgproc/native/imgproc.c,@echo "native-example: no native modules on $$(uname -m)")
build: native-example
test: native-example

# The Go tests that run phone-paint or make build's prefix skip when it is
# missing or older than its sources (tools/prebuilt): make test builds both
# first, and those tests fail instead (KARIO_PREBUILT_REQUIRED).
test: paint build

# The files generated from the Go sources: @kario/sdk's types (sdk/ts/ui.d.ts)
# and kario-jsrt's languages (jsrt/src/languages.h); make test fails when
# they are stale.
tsgen:
	$(GO) run ./tools/tsgen

# The one list of advertising and tracking SDKs and servers (adscan/list.json,
# docs/33-app-guidelines.md §4): adlist writes the browser's content blocking
# from it (web/blocklist.json; make test fails when it is stale);
# adlist-refresh fetches the sources the list names and prints what to
# review, changing nothing.
.PHONY: adlist adlist-refresh
adlist:
	$(GO) run ./tools/adlist
adlist-refresh:
	$(GO) run ./tools/adlist -refresh

# Language servers without a build: clangd gets the compile commands (in
# telephonyd/, sdk/c/ and, merged, at the root); gopls reads go.mod and
# rust-analyzer the Cargo.toml of paint/ and gui/, so they need nothing.
lsp:
	$(call cmake_conf,telephonyd,build/telephonyd) -G Ninja -DCMAKE_CXX_COMPILER=$(CXX23) $(CMAKE_DB) >/dev/null
	$(call cmake_conf,sdk/c,build/capi) -G Ninja -DCMAKE_C_COMPILER=$(CC14) -DCMAKE_CXX_COMPILER=$(CXX23) $(CMAKE_DB) >/dev/null
	ln -sfn ../build/telephonyd/compile_commands.json telephonyd/compile_commands.json
	ln -sfn ../../build/capi/compile_commands.json sdk/c/compile_commands.json
	python3 scripts/compile-db.py build/telephonyd build/capi > build/compile_commands.json
	ln -sfn build/compile_commands.json compile_commands.json
	@echo "lsp: compile_commands.json for $$(grep -c '"file"' build/compile_commands.json) C/C++ files; Go and Rust need nothing"

# kario on PATH for writing apps (docs/35-quickstart.md): a link to this
# tree's build/bin/kario, which finds the Shell and phone-paint from where it
# really is (a copy would not). BINDIR has to be on PATH.
BINDIR ?= $(HOME)/.local/bin
.PHONY: install-kario
install-kario: build paint
	mkdir -p $(BINDIR)
	ln -sfn $(CURDIR)/build/bin/kario $(BINDIR)/kario
	@case ":$$PATH:" in *":$(BINDIR):"*) echo "install-kario: $(BINDIR)/kario -> $(CURDIR)/build/bin/kario";; \
	    *) echo "install-kario: $(BINDIR)/kario -> $(CURDIR)/build/bin/kario; $(BINDIR) is not on PATH: export PATH=$(BINDIR):\$$PATH";; esac

run: build
	$(PREFIX)/bin/phone-shell

# The pixel UI in a browser: http://127.0.0.1:$(PREVIEW_PORT) (over SSH:
# ssh -L $(PREVIEW_PORT):127.0.0.1:$(PREVIEW_PORT) <this machine>). The
# keyboard is the keypad; DEVICE picks the form factor.
PREVIEW_PORT ?= 8790
DEVICE ?= bar-t9
preview: build renderer
	$(PREFIX)/bin/phone-shell --gui $(RENDERER) --device $(DEVICE) --preview 127.0.0.1:$(PREVIEW_PORT)

# ONLY='regexp': only the cases whose name matches (a case may need what an
# earlier one left behind). The JUnit report is for CI's test view. The
# snapshots are compared with BASELINES (docs/40-testing.md §2); UPDATE=1
# (make selftest-baselines, make pixel-baselines) records them instead.
# On a machine of 16 processors or more the scenario's parts run at once,
# each in a phone-shell of its own from the boot (phone-shell --parallel,
# as make cts runs them; ONLY: the parts with a case it names). A part's
# snapshots show what its own cases did only, so they are the same as in
# the whole script in one Shell, in order, which SELFTEST_PARTS=0 runs.
# UPDATE=1 records them the way the run compares them: in parts, each
# part into a copy of the baselines of its own, put together at the end;
# with SELFTEST_PARTS=0 in one Shell, where a failed case ends the run,
# and the last lines name the snapshots it did not record
# (PHONE-SNAPSHOTS-NOT-RECORDED: their baselines are as they were).
BASELINES := shell/testdata/snapshots
SELFTEST_PARTS ?= $(shell [ "$$(nproc)" -ge 16 ] && echo 1 || echo 0)
selftest: build
	$(PREFIX)/bin/phone-shell --selftest $(if $(filter 1,$(SELFTEST_PARTS)),--parallel) \
	    --snap-dir build/snapshots --baselines $(BASELINES) $(if $(UPDATE),--update-baselines) \
	    --junit build/selftest-junit.xml $(if $(ONLY),--only '$(ONLY)')

selftest-baselines:
	$(MAKE) selftest UPDATE=1

# boot/policy, the bootloader's rules (docs/43-phone-partitions.md §8.8.4):
# its tests, then the same tests against an all-permissive stub, where each
# rule must have a failing case. With the sanitizers where the compiler has
# their runtimes (CI's Ubuntu; gcc-toolset on Rocky comes without them).
bootpolicy_san = $(if $(and $(filter /%,$(shell $(CC14) -print-file-name=libasan.so 2>/dev/null)),$(filter /%,$(shell $(CC14) -print-file-name=libubsan.so 2>/dev/null))),-fsanitize=address -fsanitize=undefined -fno-sanitize-recover=all)
BOOTPOLICY_CFLAGS = -std=c99 -Wall -Wextra -Werror -pedantic -g -O1 $(bootpolicy_san)
.PHONY: bootpolicy-test
bootpolicy-test:
	mkdir -p build/bootpolicy
	@echo "bootpolicy-test: $(if $(bootpolicy_san),with,without) the address and undefined behaviour sanitizers"
	$(CC14) $(BOOTPOLICY_CFLAGS) -o build/bootpolicy/test boot/policy/kario_bootpolicy.c boot/policy/bootpolicy_test.c
	$(CC14) $(BOOTPOLICY_CFLAGS) -o build/bootpolicy/stub boot/policy/permissive_test.c boot/policy/bootpolicy_test.c
	build/bootpolicy/test
	build/bootpolicy/stub --stub

# phone-tts-pico, phone-audiod's voice (audio/tts/pico; the phone-tts-pico
# recipe builds the phone's), against the system's libttspico
# (libttspico-dev) or, with PICO_ROOT, the one unpacked there (usr/include,
# usr/lib). audio/tts's tests run it with libttspico-data's voices
# (PHONE_TTS_PICO_HELPER, PHONE_TTS_PICO_VOICES name others).
PICO_ROOT ?=
pico_lib = $(dir $(firstword $(wildcard $(PICO_ROOT)/usr/lib/*/libttspico.so* $(PICO_ROOT)/usr/lib/libttspico.so*)))
pico_flags = -I$(PICO_ROOT)/usr/include -L$(pico_lib) -Wl,-rpath,$(pico_lib)
.PHONY: tts-pico
tts-pico:
	mkdir -p build/tts-pico
	$(CC14) -std=c11 -O2 -g -Wall -Wextra -Werror $(if $(PICO_ROOT),$(pico_flags)) -o build/tts-pico/phone-tts-pico audio/tts/pico/phone-tts-pico.c -lttspico

# phone-amrenc, the AMR-NB encoder of MMS voice notes (audio/amr; the
# phone-amrenc recipe builds the phone's), against the system's
# opencore-amr (libopencore-amrnb-dev). audio/amr's and audio/hifi's tests
# run it from here (PHONE_AMRENC names another).
.PHONY: amrenc
amrenc:
	mkdir -p build/amrenc
	$(CC14) -std=c11 -O2 -g -Wall -Wextra -Werror -o build/amrenc/phone-amrenc audio/amr/amrenc/phone-amrenc.c -lopencore-amrnb

# phone-midi, the MIDI synthesizer of phone-audiod's music and ringtones
# (audio/midi; the phone-midi recipe builds the phone's), on Sonivox EAS
# (Apache-2.0, its General MIDI wave table built in): the release the
# sonivox recipe builds, fetched and checked as QuickJS-ng is, with the
# recipe's patches (the RTTTL, iMelody and OTA parsers; a file's read
# position), a static library with the recipe's options (zlib for packed
# Mobile XMF: the system's zlib1g-dev). audio/hifi's tests run
# build/midi/phone-midi (PHONE_MIDI names another).
SONIVOX_VERSION := 4.0.2
SONIVOX_SHA256  := 5c513d7a6fa0ebf61afd3b96da881e3014edf53acfb8d08a63dd853fca37c1fa
SONIVOX_URL     := https://github.com/EmbeddedSynth/sonivox/archive/refs/tags/v$(SONIVOX_VERSION).tar.gz
SONIVOX_TAR     := build/dl/sonivox-$(SONIVOX_VERSION).tar.gz
SONIVOX_SRC     := build/sonivox-$(SONIVOX_VERSION)
SONIVOX_PATCHES := $(addprefix yocto/meta-phone/recipes-multimedia/sonivox/files/,ringtone-parsers.patch file-pos.patch)
SONIVOX_OPTS    := -DBUILD_TESTING=OFF -DBUILD_APPLICATION=OFF -DMP3_SUPPORT=OFF -DEAS_FM_SYNTH=OFF -DZLIB_SUPPORT=ON
.PHONY: midi
midi: build/midi/phone-midi

build/midi/phone-midi: audio/midi/phone-midi.c $(SONIVOX_SRC)/CMakeLists.txt
	$(call cmake_conf,$(SONIVOX_SRC),build/sonivox) -G Ninja -DCMAKE_C_COMPILER=$(CC14) -DCMAKE_BUILD_TYPE=Release \
	    -DBUILD_SHARED_LIBS=OFF $(SONIVOX_OPTS) -DCMAKE_INSTALL_PREFIX=$(CURDIR)/build/sonivox/root -DCMAKE_INSTALL_LIBDIR=lib >/dev/null
	ninja -C build/sonivox install >/dev/null
	mkdir -p build/midi
	$(CC14) -std=c11 -O2 -g -Wall -Wextra -Werror -DSONIVOX_STATIC_DEFINE -Ibuild/sonivox/root/include/sonivox \
	    -o $@ audio/midi/phone-midi.c build/sonivox/root/lib/libsonivox.a -lz -lm

$(SONIVOX_TAR):
	mkdir -p $(dir $@)
	if [ -f $(QJS_CACHE)/$(notdir $@) ]; then cp $(QJS_CACHE)/$(notdir $@) $@.part; else $(FETCH) -o $@.part $(SONIVOX_URL); fi
	echo "$(SONIVOX_SHA256)  $@.part" | sha256sum -c --quiet
	mv $@.part $@
	mkdir -p $(QJS_CACHE) && { [ -f $(QJS_CACHE)/$(notdir $@) ] || { cp $@ $(QJS_CACHE)/$(notdir $@).$$$$ && mv $(QJS_CACHE)/$(notdir $@).$$$$ $(QJS_CACHE)/$(notdir $@); }; }

$(SONIVOX_SRC)/CMakeLists.txt: $(SONIVOX_TAR) $(SONIVOX_PATCHES)
	rm -rf $(SONIVOX_SRC)
	tar -xzf $(SONIVOX_TAR) -C build
	for p in $(SONIVOX_PATCHES); do patch -s -d $(SONIVOX_SRC) -p1 < $$p || exit 1; done
	touch $@

# capi: the end-to-end test runs the C++ sample app. The shell's scenario
# runs its parts at once, each a stack of processes, so it runs after the
# other packages: beside it their timed tests starve on a few cores. The
# store review's tests (appreview) run on their own, in a delegated cgroup
# where a systemd user scope can be made (scripts/review-cgroup.sh), which
# TestReviewCgroup and the cgroup half of TestReviewApps need.
test: telephonyd capi sku-check bootpolicy-test vendor/modules.txt
	cd paint && cargo test --profile checked && cargo fetch --locked
	python3 scripts/license-check.py
	python3 scripts/const-check.py
	python3 scripts/docs-en-check.py
	python3 scripts/docs-links.py docs
	python3 scripts/docs-busybox-check.py
	python3 scripts/no-chinese.py
	python3 scripts/i18n-check.py --strict zh-Hant --strict es
	python3 scripts/binary-check.py
	python3 scripts/statefile-check.py
	python3 scripts/statedir-check.py
	cd scripts && python3 -m unittest -q ci_plan_test ai_review_test yocto_check_test yocto_jobs_test doctor_test coverage_test binary_check_test docs_links_test docs_en_check_test docs_busybox_check_test kario_bsp_test i18n_check_test statefile_check_test statedir_check_test fuzz_go_test fuzz_weekly_test review_cgroup_test release_test fetch_test cmake_copy_test
	python3 yocto/bringup-awake-test.py
	$(BSPENV) python3 yocto/charger-generator-test.py
	$(BSPENV) python3 yocto/boot-console-test.py
	python3 yocto/fajita-flash-test.py
	python3 yocto/modsig-test.py
	$(BSPENV) python3 yocto/svcusers-test.py
	$(BSPENV) python3 yocto/gpu-check-test.py
	python3 yocto/fw-check-test.py
	python3 yocto/licenses-test.py
	python3 yocto/cpu-check-test.py
	$(BSPENV) python3 yocto/initramfs-firmware-test.py
	python3 yocto/verity-pad-test.py
	python3 yocto/super-test.py
	python3 yocto/avb-test.py
	python3 yocto/ota-keys-test.py
	python3 yocto/qemu-ota-delta-test.py
	python3 yocto/qemu-ota-test.py
	python3 yocto/qemu-boot-test.py
	python3 -m unittest -q tools/gomodinc_test.py
	python3 -m unittest -q tools/cratelicenses_test.py
	python3 -m unittest -q tools/kernel_contract_test.py
	python3 -m unittest -q tools/ucm_from_mixer_test.py
	python3 yocto/gui-compare-test.py
	python3 yocto/qemu-gui-drive-test.py
	python3 yocto/qemu-setupwizard-test.py
	python3 yocto/qemu-web-drive-test.py
	python3 yocto/selftest-plan-test.py
	python3 yocto/qemu-selftest-test.py
	python3 yocto/qemu-buttons-test.py
	python3 yocto/qemu-console-test.py
	python3 yocto/qemu-rescue-test.py
	python3 yocto/qemu-datalocked-test.py
	python3 yocto/qemu-wiperepair-test.py
	python3 yocto/qemu-uboot-test.py
	$(BSPENV) python3 yocto/fajita-uboot-test.py
	python3 yocto/soak-boot-test.py
	python3 yocto/stress-boot-test.py
	python3 tools/gomodinc.py --check $(FW_RECIPE) phone-fw
	python3 tools/cratelicenses.py --check paint $(PAINT_RECIPE) phone-paint
	python3 tools/cratelicenses.py --check $(GUI_CRATE_FEATURES) gui $(GUI_RECIPE) phone-gui
	$(GO) vet -composites=false ./...
	KARIO_PREBUILT_REQUIRED=1 $(GO) test -timeout 30m $$($(GO) list ./... | grep -vx -e 'github.com/kario-os/kario/shell' -e 'github.com/kario-os/kario/appreview')
	KARIO_PREBUILT_REQUIRED=1 sh scripts/review-cgroup.sh $(GO) test -timeout 30m ./appreview
	KARIO_PREBUILT_REQUIRED=1 $(GO) test -timeout 30m ./shell

# docs/35, docs/34 and docs/22 §10 and §9.2 followed as a reader would, from
# an empty home directory, and docs/22 §12's Go code built against pkg
# (cmd/kario/tutorial_test.go): make test runs them too.
.PHONY: tutorials
tutorials: build paint
	KARIO_PREBUILT_REQUIRED=1 $(GO) test -count=1 -timeout 30m -run '^(TestQuickstart|TestTutorial|TestDevAppScript|TestDocs22Commands|TestDocs22Code)$$' ./cmd/kario

# Every package's tests under the race detector, the shell's after the
# others as in make test, the second run even when the first failed
# (docs/40-testing.md §7). -race turns on checkptr in every package; opus-go
# (libopus translated to Go) keeps each C pointer in a uintptr, which
# checkptr refuses at the first access of any encoder or decoder whether
# the memory is live or not, so checkptr is off for opus-go alone (CI's
# race jobs pass the same, scripts/ci-plan.py's RACE_GCFLAGS).
RACE_GCFLAGS ?= github.com/kazzmir/opus-go/...=-d=checkptr=0
.PHONY: race
race: telephonyd capi jsrt native-example $(if $(wildcard vendor),vendor/modules.txt)
	status=0; \
	$(GO) test -race -gcflags='$(RACE_GCFLAGS)' -count=1 -timeout 60m $$($(GO) list ./... | grep -vx 'github.com/kario-os/kario/shell') || status=1; \
	$(GO) test -race -gcflags='$(RACE_GCFLAGS)' -count=1 -timeout 60m ./shell || status=1; \
	exit $$status

# Code coverage (docs/40-testing.md §7, scripts/coverage.py): the Go unit
# tests and the text selftest on the system built with -cover, merged;
# phone-paint's tests; telephonyd's and the C SDK's; the JavaScript run
# under Node.js. A part whose tools are missing is skipped, saying why.
# PARTS='go-e2e rust': only those, the report keeping the others' last
# results; ONLY='regexp': only those selftest cases. It runs the selftest
# and go test ./shell: under /tmp/kario-selftest.lock as they are (§5).
# The report: COVERAGE_OUT/summary.txt and report/index.html.
COVERAGE_OUT ?= build/coverage
.PHONY: coverage
coverage: telephonyd capi jsrt native-example $(if $(wildcard vendor),vendor/modules.txt)
	GO='$(GO)' CXX23='$(CXX23)' python3 scripts/coverage.py --out $(COVERAGE_OUT) \
	    $(if $(PARTS),--parts '$(PARTS)') $(if $(ONLY),--only '$(ONLY)')

# Fuzzing of the parsers of untrusted input (17-app-sandbox.md §9): each
# target for FUZZTIME with FUZZPAR workers, one after the other; ONLY='regexp'
# runs the targets whose package:name matches. make test runs their seeds and
# the inputs that failed once (testdata/fuzz). The C and C++ harnesses are
# built with the address and undefined behaviour sanitizers into FUZZBIN.
# A run Go 1.25 ends with only its own deadline error, no input written,
# runs once more (scripts/fuzz-go.sh, golang/go#75804).
FUZZTIME ?= 30s
FUZZPAR ?= 8
FUZZBIN ?= /tmp/fuzz/bin
FUZZ_SAN := -g -O1 -fsanitize=address,undefined -fno-sanitize-recover=all -fno-omit-frame-pointer
# Each C and C++ harness's sources (FUZZ_SRC_<its libfuzzer: name>), the one
# list make fuzz-harnesses, fuzz-libfuzzer-harnesses and fuzz-link-check
# build it from; tools/prebuilt's harnessSources must match them.
FUZZ_SRC_phoneui-lines := sdk/c/phoneui.c sdk/c/fuzz_lines.c
FUZZ_SRC_telephonyd-json := telephonyd/src/json.cpp telephonyd/test/json_lines.cpp
FUZZ_SRC_ws-frames := jsrt/src/wsframe.c jsrt/src/fuzz_ws.c
FUZZ_SRC_ws-answer := jsrt/src/wsframe.c jsrt/src/fuzz_ws_answer.c
FUZZ_SRC_fetch-head := jsrt/src/fetchhead.c jsrt/src/fuzz_fetch_head.c
FUZZ_SRC_utf8-decode := jsrt/src/utf8dec.c jsrt/src/fuzz_utf8.c
FUZZ_SRC_audio-ring := jsrt/src/audioring.c jsrt/src/fuzz_ring.c
FUZZ_SRC_telephonyd-rpc := $(addprefix telephonyd/src/,json.cpp loop.cpp apn.cpp emergency.cpp ims.cpp modem.cpp service.cpp server.cpp statefile.cpp uicc.cpp) telephonyd/test/rpc_lines.cpp
FUZZ_SRC_telephonyd-state := $(addprefix telephonyd/src/,json.cpp loop.cpp apn.cpp ims.cpp modem.cpp emergency.cpp service.cpp statefile.cpp uicc.cpp) telephonyd/test/state_files.cpp
FUZZ_SRC_telephonyd-mm := $(addprefix telephonyd/src/,json.cpp loop.cpp ims.cpp modem.cpp mm_state.cpp statefile.cpp uicc.cpp) telephonyd/test/mm_text.cpp
FUZZ_TARGETS := \
	./usbshare/mtp:FuzzResponder ./usbshare/mtp:FuzzControl ./usbshare/mtp:FuzzObjectInfo \
	./usbshare/mtp:FuzzPropList ./usbshare/mtp:FuzzPlaylist \
	./usbshare:FuzzServer ./usbshare:FuzzHelper ./usbshare:FuzzCheckName \
	./obex:FuzzServe ./obex:FuzzClient ./obex:FuzzDecode ./obex:FuzzParams ./obex:FuzzOldPhone ./obex:FuzzParsers ./obex:FuzzAuth ./contacts:FuzzParse \
	./contacts:FuzzPatchCard ./carddav:FuzzMultistatus ./smsbackup:FuzzParse \
	./hal/nfc:FuzzNCI ./hal/nfc:FuzzPacket ./hal/nfc:FuzzActivation ./hal/nfc:FuzzCard \
	./programs/smsd:FuzzFindCode ./mms:FuzzPush ./mms:FuzzPDU ./phonenum:FuzzParse ./ui:FuzzWAC ./location:FuzzDecode ./vpn:FuzzParse \
	./wire:FuzzRecv ./shell:FuzzScreen ./shell:FuzzDoc ./shell:FuzzCanvas ./shell:FuzzMermaid \
	./appstore:FuzzManifest ./licence:FuzzParseLicence ./licence:FuzzParseReceipt ./licence:FuzzParseStatement ./licence:FuzzParseAssertion ./adscan:FuzzScan ./apps/miniapp:FuzzProgram ./apps/calendar:FuzzICS ./tools/cfuzz:FuzzPhoneUI \
	./pkg:FuzzOpen ./pkg:FuzzSignedLists ./pkg:FuzzIDs \
	./ota:FuzzHolidays ./ota/verity:FuzzDescriptor ./ota/delta:FuzzManifest ./ota/delta:FuzzSlot \
	./ota/delta/bsdiff:FuzzApply ./ota/delta/bsdiff:FuzzApplyPiece ./ota/delta/bsdiff:FuzzMake ./ota/delta/xz:FuzzDecode ./ota/delta/ext4:FuzzImage \
	./ota/delta/squashfs:FuzzImage \
	./keystore:FuzzRoots ./keystore:FuzzVerify ./gm:FuzzSM2 ./push:FuzzSealed ./push:FuzzToken ./switchrecv:FuzzEnvelope ./backup:FuzzOpen \
	./tools/cfuzz:FuzzTelephonydJSON ./tools/cfuzz:FuzzWebSocketFrames \
	./audio/musicfile:FuzzProbe ./audio/tags:FuzzID3v2 ./audio/tags:FuzzVorbisComment ./audio/tags:FuzzTail \
	./audio/flac:FuzzDecoder ./audio/cue:FuzzParse ./audio/dsd:FuzzFile ./audio:FuzzPlay \
	./audio/voice:FuzzDecode ./audio/internal/textenc:FuzzDecode ./media/qrscan:FuzzDecode ./media/jpegscale:FuzzDecode \
	./media/imgfmt:FuzzParseHEIF ./media/imgfmt:FuzzHeaders \
	./programs/smsd:FuzzRPC ./programs/smsd:FuzzTelEvents ./programs/imed:FuzzRPC ./programs/displayd:FuzzRPC ./programs/pushd:FuzzRPC \
	./programs/nfcd:FuzzRPC ./programs/keystored:FuzzRPC ./programs/audiod:FuzzRPC ./programs/mediad:FuzzRPC \
	./tools/cfuzz:FuzzTelephonydRPC ./shell:FuzzAppMsg ./tools/cfuzz:FuzzWebSocketAnswer ./tools/cfuzz:FuzzFetchHead \
	./tools/cfuzz:FuzzTextDecoder ./tools/cfuzz:FuzzTelephonydState ./shell:FuzzDevLink ./tools/cfuzz:FuzzAudioRing \
	./shell:FuzzWebMsg ./tools/cfuzz:FuzzTelephonydMM ./shell:FuzzSvcMsg
.PHONY: fuzz fuzz-harnesses
fuzz-harnesses:
	mkdir -p $(FUZZBIN)
	$(CC14) -std=c11 $(FUZZ_SAN) -Isdk/c -o $(FUZZBIN)/phoneui-lines $(FUZZ_SRC_phoneui-lines)
	$(CXX23) -std=c++23 $(FUZZ_SAN) -Itelephonyd/src -o $(FUZZBIN)/telephonyd-json $(FUZZ_SRC_telephonyd-json)
	$(CC14) -std=c11 $(FUZZ_SAN) -o $(FUZZBIN)/ws-frames $(FUZZ_SRC_ws-frames)
	$(CC14) -std=c11 $(FUZZ_SAN) -o $(FUZZBIN)/ws-answer $(FUZZ_SRC_ws-answer)
	$(CC14) -std=c11 $(FUZZ_SAN) -DFETCH_MAX_HEAD=8192 -o $(FUZZBIN)/fetch-head $(FUZZ_SRC_fetch-head)
	$(CC14) -std=c11 $(FUZZ_SAN) -o $(FUZZBIN)/utf8-decode $(FUZZ_SRC_utf8-decode)
	$(CC14) -std=c11 $(FUZZ_SAN) -pthread -o $(FUZZBIN)/audio-ring $(FUZZ_SRC_audio-ring)
	$(CXX23) -std=c++23 $(FUZZ_SAN) -fsanitize=float-cast-overflow -Itelephonyd/src -o $(FUZZBIN)/telephonyd-rpc $(FUZZ_SRC_telephonyd-rpc)
	$(CXX23) -std=c++23 $(FUZZ_SAN) -fsanitize=float-cast-overflow -Itelephonyd/src -o $(FUZZBIN)/telephonyd-state $(FUZZ_SRC_telephonyd-state)
	$(CXX23) -std=c++23 $(FUZZ_SAN) -fsanitize=float-cast-overflow -Itelephonyd/src -o $(FUZZBIN)/telephonyd-mm $(FUZZ_SRC_telephonyd-mm)

fuzz: fuzz-harnesses
	@for t in $(FUZZ_TARGETS); do \
	    echo "$$t" | grep -Eq '$(ONLY)' || continue; \
	    echo "fuzz: $$t for $(FUZZTIME)"; \
	    KARIO_CFUZZ_BIN=$(FUZZBIN) GO='$(GO)' sh scripts/fuzz-go.sh "$${t%%:*}" "$${t#*:}" -fuzztime=$(FUZZTIME) \
	        -fuzzminimizetime=10s -parallel=$(FUZZPAR) || exit 1; \
	done

# The same C and C++ harnesses as libFuzzer targets (clang), which follow
# the coverage of the code instead of mutating blindly: each for FUZZTIME
# (s, m or h) from its seeds (tools/cfuzz/testdata/libfuzzer) and the
# corpus it grew in FUZZCORPUS; what fails lands in FUZZOUT. make fuzz-list
# prints both kinds of target, ONLY applying (the fuzz workflow's jobs).
LF_CC ?= clang
LF_CXX ?= clang++
LF_SAN := -g -O1 -fsanitize=fuzzer,address,undefined -fno-sanitize-recover=all -fno-omit-frame-pointer -DKARIO_LIBFUZZER
FUZZCORPUS ?= /tmp/fuzz/corpus
FUZZOUT ?= /tmp/fuzz/out
LF_TARGETS := libfuzzer:phoneui-lines libfuzzer:telephonyd-json libfuzzer:ws-frames libfuzzer:telephonyd-rpc libfuzzer:ws-answer \
	libfuzzer:fetch-head libfuzzer:utf8-decode libfuzzer:telephonyd-state libfuzzer:audio-ring libfuzzer:telephonyd-mm
.PHONY: fuzz-list fuzz-libfuzzer fuzz-libfuzzer-harnesses fuzz-libfuzzer-replay
fuzz-list:
	@for t in $(FUZZ_TARGETS) $(LF_TARGETS); do echo "$$t" | grep -E '$(ONLY)' || true; done

fuzz-libfuzzer-harnesses:
	mkdir -p $(FUZZBIN)
	$(LF_CC) -std=c11 $(LF_SAN) -Isdk/c -o $(FUZZBIN)/lf-phoneui-lines $(FUZZ_SRC_phoneui-lines) -lpthread
	$(LF_CXX) -std=c++23 $(LF_SAN) -Itelephonyd/src -o $(FUZZBIN)/lf-telephonyd-json $(FUZZ_SRC_telephonyd-json)
	$(LF_CC) -std=c11 $(LF_SAN) -o $(FUZZBIN)/lf-ws-frames $(FUZZ_SRC_ws-frames)
	$(LF_CC) -std=c11 $(LF_SAN) -o $(FUZZBIN)/lf-ws-answer $(FUZZ_SRC_ws-answer)
	$(LF_CC) -std=c11 $(LF_SAN) -DFETCH_MAX_HEAD=8192 -o $(FUZZBIN)/lf-fetch-head $(FUZZ_SRC_fetch-head)
	$(LF_CC) -std=c11 $(LF_SAN) -o $(FUZZBIN)/lf-utf8-decode $(FUZZ_SRC_utf8-decode)
	$(LF_CC) -std=c11 $(LF_SAN) -pthread -o $(FUZZBIN)/lf-audio-ring $(FUZZ_SRC_audio-ring)
	$(LF_CXX) -std=c++23 $(LF_SAN) -Itelephonyd/src -o $(FUZZBIN)/lf-telephonyd-rpc $(FUZZ_SRC_telephonyd-rpc)
	$(LF_CXX) -std=c++23 $(LF_SAN) -Itelephonyd/src -o $(FUZZBIN)/lf-telephonyd-state $(FUZZ_SRC_telephonyd-state)
	$(LF_CXX) -std=c++23 $(LF_SAN) -Itelephonyd/src -o $(FUZZBIN)/lf-telephonyd-mm $(FUZZ_SRC_telephonyd-mm)

# make test links every harness from its FUZZ_SRC list with this host's
# compilers and no sanitizers (gcc-toolset-14 has no runtimes for them), so
# a list that misses a source fails here rather than first in CI's fuzz
# jobs. telephonyd's sources come as make telephonyd's objects: only each
# harness's own file is compiled.
FUZZ_LINK := build/fuzz-link
fuzz_link_objs = $(patsubst telephonyd/src/%.cpp,build/telephonyd/CMakeFiles/telephony.dir/src/%.cpp.o,$(or $(FUZZ_SRC_$(1)),$(error libfuzzer:$(1) has no FUZZ_SRC_$(1))))
define fuzz_link
$(if $(filter %.cpp,$(FUZZ_SRC_$(1))),$(CXX23) -std=c++23,$(CC14) -std=c11) -O0 -w -pthread -Isdk/c -Itelephonyd/src -DFETCH_MAX_HEAD=8192 -o $(FUZZ_LINK)/$(1) $(call fuzz_link_objs,$(1))

endef
.PHONY: fuzz-link-check
fuzz-link-check: telephonyd
	rm -rf $(FUZZ_LINK) && mkdir -p $(FUZZ_LINK)
	$(foreach n,$(patsubst libfuzzer:%,%,$(LF_TARGETS)),$(call fuzz_link,$(n)))
test: fuzz-link-check

# Leaks count as the Go driver counts them (tools/cfuzz): in the WebSocket
# reader and handshake check, fetch's response headers, TextDecoder, the
# audio ring, and telephonyd's server, state files and modem texts (LF_LEAKS
# sets leaks for target n).
LF_LEAKS = leaks=1; [ "$$n" = phoneui-lines ] || [ "$$n" = telephonyd-json ] && leaks=0
fuzz-libfuzzer: fuzz-libfuzzer-harnesses
	@secs=$$(echo '$(FUZZTIME)' | sed -n 's/^\([0-9][0-9]*\)s$$/\1/p; s/^\([0-9][0-9]*\)m$$/\1*60/p; s/^\([0-9][0-9]*\)h$$/\1*3600/p'); \
	[ -n "$$secs" ] || { echo "fuzz-libfuzzer: FUZZTIME is seconds, minutes or hours (30s, 10m, 1h)" >&2; exit 2; }; \
	for t in $(LF_TARGETS); do \
	    echo "$$t" | grep -Eq '$(ONLY)' || continue; \
	    n=$${t#libfuzzer:}; $(LF_LEAKS); \
	    mkdir -p $(FUZZCORPUS)/$$n $(FUZZOUT); \
	    echo "fuzz: $$t for $(FUZZTIME)"; \
	    $(FUZZBIN)/lf-$$n -max_total_time=$$(($$secs)) -max_len=65536 -timeout=10 -detect_leaks=$$leaks \
	        -artifact_prefix=$(FUZZOUT)/$$n- -print_final_stats=1 $(FUZZCORPUS)/$$n tools/cfuzz/testdata/libfuzzer/$$n || exit 1; \
	done

# Each libFuzzer target once over its committed seeds and nothing more: no
# mutation, no corpus from earlier runs (CI's libfuzzer-replay job). A
# crash, leak or timeout fails it, its input in FUZZOUT; the other targets
# still run.
fuzz-libfuzzer-replay: fuzz-libfuzzer-harnesses
	@failed=; \
	for t in $(LF_TARGETS); do \
	    echo "$$t" | grep -Eq '$(ONLY)' || continue; \
	    n=$${t#libfuzzer:}; $(LF_LEAKS); \
	    mkdir -p $(FUZZOUT); \
	    echo "replay: $$t over tools/cfuzz/testdata/libfuzzer/$$n"; \
	    $(FUZZBIN)/lf-$$n -runs=0 -timeout=10 -detect_leaks=$$leaks -artifact_prefix=$(FUZZOUT)/$$n- \
	        tools/cfuzz/testdata/libfuzzer/$$n || failed="$$failed $$t"; \
	done; \
	[ -z "$$failed" ] || { echo "fuzz-libfuzzer-replay: failed:$$failed (inputs in $(FUZZOUT))" >&2; exit 1; }
vendor:
	$(GO) mod tidy
	$(GO) mod vendor

# vendor/ is not in git; the licence check reads its modules.txt, and go
# builds from vendor/ whenever it exists, so an old one is made again.
vendor/modules.txt: go.mod go.sum
	$(GO) mod vendor

# What this machine has and lacks for the targets below, as they would run
# here; yocto-doctor: the device image's part alone, failing when it misses
# something.
DOCTORENV = GO='$(GO)' CXX23='$(CXX23)' KAS='$(KAS)' KAS_CONTAINER_ENGINE=$(KAS_CONTAINER_ENGINE) WORK='$(WORK)' \
            BB_NUMBER_THREADS=$(BB_NUMBER_THREADS) PARALLEL_MAKE='$(PARALLEL_MAKE)'
.PHONY: yocto-doctor
doctor:
	$(DOCTORENV) sh scripts/doctor.sh $(YOCTO)
yocto-doctor:
	$(DOCTORENV) sh scripts/doctor.sh --image $(YOCTO)

# The Go modules the phone-fw recipe fetches (gomod://) and their licences,
# after go.mod or go.sum change (needs the network and a Go as new as
# go.mod's; make test notices when they are stale, make yocto-src writes
# them again).
FW_RECIPE := yocto/meta-phone/recipes-phone/phone-fw
FW_PKGS := ./cmd/... ./apps/... ./cts/... ./examples/...
gomods:
	GO='$(GO)' python3 tools/gomodinc.py $(FW_RECIPE) phone-fw $(FW_PKGS)

# The licences of the crates phone-paint and phone-gui link in
# (tools/cratelicenses.py), after Cargo.lock or Cargo.toml change (needs
# cargo and the crates: the network, or cargo fetch first; make test
# notices when they are stale, make yocto-src writes them again). The
# features are the ones the recipe builds with.
PAINT_RECIPE := yocto/meta-phone/recipes-phone/phone-paint
GUI_RECIPE := yocto/meta-phone/recipes-phone/phone-gui
GUI_CRATE_FEATURES := --features kms
.PHONY: crate-licenses
crate-licenses:
	python3 tools/cratelicenses.py paint $(PAINT_RECIPE) phone-paint
	python3 tools/cratelicenses.py $(GUI_CRATE_FEATURES) gui $(GUI_RECIPE) phone-gui

# The overlay that switches the recipes to a commit (SRC=git).
src-conf:
ifeq ($(SRC)$(SRCGEN),git1)
	mkdir -p $(dir $(SRCYML))
	printf 'header:\n  version: 14\nlocal_conf_header:\n  zz-src: |\n    PHONE_SRC = "git"\n    PHONE_KARIO_GIT = "%s"\n    PHONE_KARIO_REV = "%s"\n' \
	    '$(if $(filter github,$(GIT)),git://github.com/kario-os/kario.git;protocol=https,git:///kario;protocol=file)' \
	    "$$(git rev-parse --verify '$(REV)^{commit}')" > $(SRCYML)
endif

.PHONY: version-conf
version-conf:
	$(if $(VERSIONCONF),python3 tools/version-conf.py $(VERSIONQ) $(VERSIONYML))

# Source tarballs of the working tree for the recipes (the layer is mounted
# read-only inside kas-container, so they unpack a tarball instead of using
# externalsrc); the Go modules come from -go-mods.inc, not vendor/, written
# again first when it is not from the go.mod and go.sum built (SRC=git:
# REV's).
# Byte-identical tarballs for identical sources (gzip -n: no timestamp in the
# header), so bitbake only rebuilds the recipes whose sources changed.
TAR_REPRO := tar --sort=name --mtime='2026-01-01' --owner=0 --group=0 --numeric-owner --use-compress-program='gzip -n'

yocto-src: sku-gen ota-keys src-conf
	GO='$(GO)' python3 tools/gomodinc.py --ensure $(if $(filter git,$(SRC)),--rev '$(REV)') $(FW_RECIPE) phone-fw $(FW_PKGS)
	mkdir -p $(dir $(SRC_TAR)) $(dir $(GUI_TAR)) $(dir $(TEL_TAR)) $(dir $(PAINT_TAR))
	$(TAR_REPRO) --exclude=./build --exclude=./yocto --exclude=./gui --exclude=./paint --exclude=./telephonyd --exclude=./halhost --exclude=./tee --exclude=./docs --exclude=./.git --exclude=./vendor \
	    --transform 's,^\.,kario,' -cf $(SRC_TAR) .
	$(TAR_REPRO) -cf $(TEL_TAR) telephonyd LICENSE
	mkdir -p $(dir $(HAL_TAR))
	$(TAR_REPRO) --exclude=halhost/compile_commands.json -cf $(HAL_TAR) halhost LICENSE
	mkdir -p $(dir $(TEE_TAR))
	$(TAR_REPRO) -cf $(TEE_TAR) tee LICENSE
	mkdir -p $(dir $(CAPI_TAR))
	$(TAR_REPRO) --transform 's,^sdk/c,capi,' -cf $(CAPI_TAR) sdk/c LICENSE
	$(TAR_REPRO) --exclude=./target --transform 's,^\.,gui,' -C gui -cf $(GUI_TAR) .
	python3 tools/cratesinc.py gui/Cargo.lock > yocto/meta-phone/recipes-phone/phone-gui/phone-gui-crates.inc
	python3 tools/cratelicenses.py --ensure $(GUI_CRATE_FEATURES) gui $(GUI_RECIPE) phone-gui
	$(TAR_REPRO) --exclude=paint/target -cf $(PAINT_TAR) paint LICENSE
	python3 tools/cratesinc.py paint/Cargo.lock > yocto/meta-phone/recipes-phone/phone-paint/phone-paint-crates.inc
	python3 tools/cratelicenses.py --ensure paint $(PAINT_RECIPE) phone-paint

# phone-gui's community build for the host (headless PNG snapshots, and the
# preview); the device build adds the "kms" feature in its recipe.
gui:
	cd gui && cargo build --release

# phone-paint, the device's renderer (headless here, PNG snapshots).
paint:
	cd paint && cargo build --release

# The renderer the host targets use: phone-paint or phone-gui built here, or
# any other RENDERER names.
renderer:
	$(if $(filter $(PAINT),$(RENDERER)),$(MAKE) paint,$(if $(filter $(GUI),$(RENDERER)),$(MAKE) gui,test -x $(RENDERER)))

# Selftest through the pixel renderer, one PNG per snap step and device.
# Compatibility run: selftest + CTS cases + capability coverage report.
# Copyleft only in the renderer slot (gui/); the platform stays Apache-2.0 (D7).
license-check:
	python3 scripts/license-check.py

# It compares no snapshots, so on a machine of 16 processors or more the
# scenario's parts run at once, each in a phone-shell of its own from the
# boot (phone-shell --parallel, as go test ./shell and the emulators run
# them), each with a report signed by its own device
# (cts-report-<part>.json), checked together; CTS_PARTS=0: the whole script
# in one Shell and one report, the one a certifier takes.
CTS_PARTS ?= $(shell [ "$$(nproc)" -ge 16 ] && echo 1 || echo 0)
cts: build
	rm -f build/cts-report*.json build/cts-report*.json.root
	$(PREFIX)/bin/phone-shell --cts build/cts-report.json $(if $(filter 1,$(CTS_PARTS)),--parallel)
	$(PREFIX)/bin/phone-cts-verify --root-beside build/cts-report*.json

# The soak run (22-developer-api.md §8.1, 40-testing.md §14): rounds of
# shell/soak.script on the full stack and a headless phone-paint for SOAK;
# the resident memory, descriptors, threads and goroutines of the Shell,
# the renderer and each service sampled every SOAK_SAMPLE into SOAK_OUT
# (CSV) and at the end of every round into its -rounds file; growth over
# the rounds past the limits in shell/soak_test.go fails it. soak-short:
# five minutes, for clear growth.
SOAK ?= 30m
SOAK_SAMPLE ?= 1m
SOAK_OUT ?= $(CURDIR)/build/soak.csv
.PHONY: soak soak-short compat-old
soak: telephonyd jsrt paint
	mkdir -p $(dir $(SOAK_OUT))
	PHONE_SOAK=$(SOAK) PHONE_SOAK_EVERY=$(SOAK_SAMPLE) PHONE_SOAK_OUT=$(SOAK_OUT) $(GO) test ./shell -run '^TestSoak$$' -count=1 -timeout 0 -v
soak-short:
	$(MAKE) soak SOAK=5m SOAK_SAMPLE=10s SOAK_OUT=$(CURDIR)/build/soak-short.csv

# The app binaries of an older commit (OLD_REV, a release) against this
# tree's Shell and services: each must start, show a page and take keys
# without a malformed or unknown message (22-developer-api.md §2.1). The
# old sources and binaries go to OLD_DIR.
OLD_REV ?=
OLD_DIR ?= /tmp/kario-compat-old
compat-old: telephonyd jsrt
	@test -n "$(OLD_REV)" || { echo "make compat-old OLD_REV=<commit or tag of this repository>"; exit 1; }
	rm -rf $(OLD_DIR) && mkdir -p $(OLD_DIR)/src $(OLD_DIR)/bin
	git archive "$(OLD_REV)" | tar -x -C $(OLD_DIR)/src
	cd $(OLD_DIR)/src && $(GO) build -o $(OLD_DIR)/bin/ ./apps/...
	PHONE_OLD_APPS=$(OLD_DIR) $(GO) test ./shell -run '^TestOldApps$$' -count=1 -timeout 30m -v

# The selftest drawn by the pixel renderer on the three form factors at
# once, each as make selftest's: its parts at once on a machine of 32
# processors or more (three times the stacks, each with its renderer),
# else (PIXEL_PARTS=0) the whole script in one Shell, in order, and
# UPDATE=1 (make pixel-baselines) records the same way (each part into a
# copy of its own, put together at the end; in one Shell the snapshots
# it did not reach are named, PHONE-SNAPSHOTS-NOT-RECORDED); each form
# factor's output goes to build/pixel/<form factor>.log,
# printed with its result when all three are done. At the end of each, how
# long phone-paint took a step of the live display (a report, never a
# failure; docs/37-motion.md §5). ONLY='regexp': only those cases, as make
# selftest's. The PNGs of the baselines are kept in build/pixel-baseline
# for diff images. A form factor with no baselines for this renderer and
# these fonts fails (docs/40-testing.md §2); PIXEL_NO_BASELINES=1: it only
# draws the screens, and passes.
FORM_FACTORS := bar-t9 bar-qwerty communicator
PIXEL_PARTS ?= $(shell [ "$$(nproc)" -ge 32 ] && echo 1 || echo 0)
pixel-selftest: build renderer
	mkdir -p build/pixel; pids=; for d in $(FORM_FACTORS); do \
	    PHONE_PAINT_STEPS=$(CURDIR)/build/pixel/$$d/motion.jsonl \
	    $(PREFIX)/bin/phone-shell --selftest $(if $(filter 1,$(PIXEL_PARTS)),--parallel) --gui $(RENDERER) \
	        --device $$d --pixel-dir build/pixel/$$d --baselines $(BASELINES) --baseline-images build/pixel-baseline/$$d \
	        $(if $(filter 1,$(PIXEL_NO_BASELINES)),--uncompared-ok) \
	        $(if $(UPDATE),--update-baselines) $(if $(ONLY),--only '$(ONLY)') > build/pixel/$$d.log 2>&1 & pids="$$pids $$!"; \
	done; status=0; set -- $$pids; for d in $(FORM_FACTORS); do \
	    if wait $$1; then r=PASS; else r=FAIL; status=1; fi; shift; \
	    echo "=== $$d"; cat build/pixel/$$d.log; echo "pixel-selftest: $$d $$r (build/pixel/$$d.log)"; \
	done; exit $$status

pixel-baselines:
	$(MAKE) pixel-selftest UPDATE=1

# The same drawn by phone-gui, to compare the two renderers (it has no
# baselines of its own).
gui-selftest:
	$(MAKE) pixel-selftest RENDERER=$(GUI) PIXEL_NO_BASELINES=1

# Each snapshot inside a phone body with its keypad (phone-paint draws it),
# for design reviews: build/skins/<form factor>/*.skin.png, the three form
# factors at once (their output in build/skins/<form factor>.log).
skins: build paint
	mkdir -p build/skins; pids=; for d in $(FORM_FACTORS); do \
	    $(PREFIX)/bin/phone-shell --selftest --gui $(PAINT) --skin \
	        --device $$d --pixel-dir build/skins/$$d > build/skins/$$d.log 2>&1 & pids="$$pids $$!"; \
	done; status=0; set -- $$pids; for d in $(FORM_FACTORS); do \
	    if wait $$1; then r=PASS; else r=FAIL; status=1; fi; shift; \
	    echo "skins: $$d $$r (build/skins/$$d.log)"; \
	done; exit $$status

# The do and don't pictures of the app guidelines (docs/33-app-guidelines.md
# §1.3): examples/guidelines drawn by phone-paint, small, in docs/img/33/.
.PHONY: guideline-shots
guideline-shots: build paint
	PREFIX=$(abspath $(PREFIX)) PAINT=$(abspath $(PAINT)) sh scripts/guideline-shots.sh

# The pixel selftest with the web view on a development machine without
# WPE packages: phone-webview built and run in a Debian container.
MM_IMAGE := localhost/phone-telephonyd-mm
# Docker, unlike rootless podman, runs the container as root (build/telephonyd-mm
# would be root's) and builds without the caller's proxy; run as the caller,
# dbus-daemon wants the user in the container's password database.
DOCKER_ONLY = $(if $(filter docker,$(notdir $(CONTAINER_ENGINE))),$(1))
mm-selftest:
	$(CONTAINER_ENGINE) build -q $(call DOCKER_ONLY,--build-arg http_proxy --build-arg https_proxy) \
	    -t $(MM_IMAGE) -f telephonyd/test/Containerfile telephonyd/test >/dev/null
	mkdir -p build/telephonyd-mm
	$(call DOCKER_ONLY,printf 'root:x:0:0::/root:/bin/sh\nkario:x:%s:%s::/tmp:/bin/sh\n' $$(id -u) $$(id -g) >build/telephonyd-mm.passwd)
	$(CONTAINER_ENGINE) run --rm $(call DOCKER_ONLY,--user $$(id -u):$$(id -g) -v $(CURDIR)/build/telephonyd-mm.passwd:/etc/passwd:ro) \
	    -v $(CURDIR)/telephonyd:/src:ro,Z -v $(CURDIR)/build/telephonyd-mm:/out:Z $(MM_IMAGE) sh -c \
	    'cmake -S /src -B /out -G Ninja -DTEL_MODEMMANAGER=ON >/dev/null && ninja --quiet -C /out && \
	     /out/telephonyd_test && python3 /src/test/mm_test.py /out/phone-telephonyd'

WEBVIEW_IMAGE := localhost/phone-webview-dev
webview-dev:
	podman build -q -t $(WEBVIEW_IMAGE) -f webview/dev.Containerfile webview >/dev/null
	mkdir -p build/webview
	podman run --rm -v $(CURDIR)/webview:/src:ro,Z -v $(CURDIR)/build/webview:/out:Z $(WEBVIEW_IMAGE) \
	    make -s -C /src O=/out CC=gcc

web-selftest: build renderer webview-dev
	PHONE_WEBVIEW=$(CURDIR)/webview/podman-run.sh $(PREFIX)/bin/phone-shell --selftest \
	    --gui $(RENDERER) --device bar-t9 --pixel-dir build/pixel-web

# The web view in the Shell's sandbox on the OnePlus 6T's Mesa, without a
# GPU (shell/websandbox_test.go, 47 §14.29). The container's network gives
# it an address and a default route, as a phone online has (without them
# glibc looks no name up); the tests' names come from their own resolver.
web-sandbox-test: webview-dev
	podman build -q -t localhost/phone-webview-sandbox -f webview/sandbox.Containerfile webview >/dev/null
	CGO_ENABLED=0 $(GO) build -o build/webview/phone-sandbox ./cmd/phone-sandbox
	CGO_ENABLED=0 $(GO) test -c -o build/webview/shell.test ./shell
	cp cmd/phone-chatsrv/testdata/clip.webm cmd/phone-chatsrv/testdata/clip-vp9.webm cmd/phone-chatsrv/testdata/tone660.ogg \
	    audio/testdata/tone520.opus build/webview/
	podman run --rm --cap-add SYS_ADMIN --security-opt seccomp=unconfined --security-opt label=disable \
	    -e PHONE_WEB_SANDBOX=/w -v $(CURDIR)/build/webview:/w:ro localhost/phone-webview-sandbox \
	    /w/shell.test -test.run '^TestWebSandbox' -test.v

# The web view's smoothness and memory on SMOOTH_CPUS of this machine
# (shell/websmooth_test.go, 14-tui-route-and-app-framework.md §5),
# measured, not judged:
# SMOOTH_PAGES local, local pages by name and/or addresses, SMOOTH_PHONE 6t
# or ref, SMOOTH_IMAGE the phones' Mesa (llvmpipe; softpipe with
# GALLIUM_DRIVER=softpipe in SMOOTH_ENV) or
# localhost/phone-webview-llvmpipe (Debian's Mesa), both with the same
# GStreamer, SMOOTH_ENV variables for the web view (the phone's GStreamer
# plugins alone: GST_PLUGIN_SYSTEM_PATH_1_0=/usr/lib/kario-gst-phone,
# webview/sandbox.Containerfile), SMOOTH_VIDEO video files
# in build/webview (comma separated) the local pages play, SMOOTH_HZ a
# panel's rate whose refreshes show the page's frames (unset: none told),
# SMOOTH_LOG a regular expression for webview.log's lines to print.
SMOOTH_PAGES ?= local
SMOOTH_PHONE ?= 6t
SMOOTH_IMAGE ?= localhost/phone-webview-sandbox
SMOOTH_CPUS ?= 2-9
SMOOTH_ENV ?= WEBKIT_SKIA_CPU_PAINTING_THREADS=4
SMOOTH_VIDEO ?=
SMOOTH_HZ ?=
SMOOTH_LOG ?=
.PHONY: web-smooth
web-smooth: webview-dev
	podman build -q -t localhost/phone-webview-sandbox -f webview/sandbox.Containerfile webview >/dev/null
	podman build -q --target llvmpipe -t localhost/phone-webview-llvmpipe -f webview/sandbox.Containerfile webview >/dev/null
	CGO_ENABLED=0 $(GO) build -o build/webview/phone-sandbox ./cmd/phone-sandbox
	CGO_ENABLED=0 $(GO) test -c -o build/webview/shell.test ./shell
	podman run --rm --cpuset-cpus $(SMOOTH_CPUS) --cap-add SYS_ADMIN --cap-add SYS_PTRACE --security-opt seccomp=unconfined --security-opt label=disable \
	    -e PHONE_WEB_SANDBOX=/w -e PHONE_WEB_SMOOTH='$(SMOOTH_PAGES)' -e PHONE_WEB_SMOOTH_PHONE=$(SMOOTH_PHONE) -e PHONE_WEB_SMOOTH_ENV='$(SMOOTH_ENV)' \
	    -e PHONE_WEB_SMOOTH_VIDEO='$(SMOOTH_VIDEO)' -e PHONE_WEB_SMOOTH_LOG='$(SMOOTH_LOG)' $(if $(SMOOTH_HZ),-e PHONE_WEB_SMOOTH_HZ=$(SMOOTH_HZ)) \
	    -v $(CURDIR)/build/webview:/w:ro $(SMOOTH_IMAGE) /w/shell.test -test.run '^TestWebSandboxSmooth$$' -test.v -test.timeout 2h

# The web view's GPU path without a GPU (shell/webgpu_test.go,
# webview/gpu.Containerfile): the tests in a QEMU guest (TCG) on the web
# view's image whose GPU is virtio-gpu with virgl. WEB_GPU_RUN the tests
# (a -test.run expression), WEB_GPU_ENV PHONE_WEB_* settings for them
# (PHONE_WEB_SMOOTH=local PHONE_WEB_SMOOTH_GPU=1 with
# WEB_GPU_RUN='^TestWebSandboxSmooth$$', say); results in build/webview-gpu.
WEB_GPU_RUN ?= ^TestWebGPU
WEB_GPU_ENV ?=
.PHONY: web-gpu-test
web-gpu-test: webview-dev
	podman build -q -t localhost/phone-webview-sandbox -f webview/sandbox.Containerfile webview >/dev/null
	podman build -q --target llvmpipe -t localhost/phone-webview-llvmpipe -f webview/sandbox.Containerfile webview >/dev/null
	podman build -q --build-context fdo=yocto/meta-phone/dynamic-layers/webkit/recipes-browser/wpebackend-fdo/files \
	    -t localhost/phone-webview-gpu -f webview/gpu.Containerfile webview >/dev/null
	CGO_ENABLED=0 $(GO) build -o build/webview/phone-sandbox ./cmd/phone-sandbox
	CGO_ENABLED=0 $(GO) test -c -o build/webview/shell.test ./shell
	mkdir -p build/webview-gpu
	podman run --rm --security-opt label=disable --mount type=image,source=localhost/phone-webview-sandbox,destination=/guest \
	    -v $(CURDIR)/build/webview:/w:ro -v $(CURDIR)/build/webview-gpu:/out -e PHONE_WEB_SANDBOX=/srv \
	    -e PHONE_WEB_GPU_OUT=/mnt -e PHONE_WEB_GPU_RUN='$(WEB_GPU_RUN)' $(foreach e,$(WEB_GPU_ENV),-e '$(e)') \
	    localhost/phone-webview-gpu sh /usr/lib/kario-gpu/gpu-vm.sh

yocto-build: version-conf yocto-src
	$(KASCMD) build $(KASCONF)$(VERSIONCONF)

# The media formats' clips (media/testmedia, 40-testing.md §16), made by
# this computer's ffmpeg (without one: none, and their cases skip), as the
# tar yocto/qemu-selftest.sh gives the machines as a disk.
testmedia:
	$(GO) run ./tools/testmedia -tar $(WORK)/build/testmedia.tar

# Boots the image in QEMU with phone.selftest=1; the image runs the same
# scenario at boot, prints PHONE-SELFTEST-RESULT and powers off; its parts
# on several emulators at once (at most SELFTEST_VMS, default from the
# processors and memory, and no more than end as soon; 1: the whole
# scenario in one), whose recordings and compatibility reports are checked
# together.
# ONLY='regexp' (development only, as make selftest's): only those cases,
# hex on the kernel command line, in one emulator; without the whole run
# there is no sound or compatibility report to verify, and the fd store
# check runs only its cases that match (shell/fdstore.script), if any.
# SELFTEST_ENV='NAME=value ...' (development only): set for phone-shell in
# the image, as a case's require-env wants. The emulators are counted here,
# as YOCTO_JOBS is: rootless podman's container does not see the user's
# memory limit.
# SELFTEST_EXTRA='<file> ...' (absolute, or from this directory): a product's
# own parts of the scenario (40-testing.md §2), which a build with private
# layers passes for its apps: "#part" lines whose every case begins with
# require-app (yocto/selftest-plan.py refuses any other), planned and
# reported with the scenario's; copied in this order into the build
# directory's selftest-extra/, where qemu-selftest.sh reads them.
SELFTEST_EXTRA ?=
SELFTEST_VMS ?= $(shell python3 yocto/selftest-plan.py --machines shell/selftest.script shell/cts.script $(if $(SELFTEST_EXTRA),--extra $(SELFTEST_EXTRA)))
yocto-selftest: build sku-gen src-conf testmedia
	rm -rf $(WORK)/build/selftest-extra
	$(if $(SELFTEST_EXTRA),mkdir -p $(WORK)/build/selftest-extra && n=0 && for f in $(SELFTEST_EXTRA); do n=$$((n + 1)) && cp "$$f" "$(WORK)/build/selftest-extra/$$(printf %03d $$n)-$$(basename "$$f" .script).script" || exit 1; done)
	$(KASCMD) shell $(KASCONF) -c '$(if $(ONLY),PHONE_SELFTEST_ONLY=$(shell printf %s '$(ONLY)' | od -An -tx1 | tr -d ' \n') )$(if $(SELFTEST_ENV),PHONE_SELFTEST_ENV=$(shell printf %s '$(SELFTEST_ENV)' | od -An -tx1 | tr -d ' \n') )$(if $(SELFTEST_MEM),PHONE_SELFTEST_MEM=$(SELFTEST_MEM) )$(if $(SELFTEST_EXTRA),PHONE_SELFTEST_EXTRA=/work/build/selftest-extra )PHONE_SELFTEST_VMS=$(SELFTEST_VMS) sh $(KAS_KARIO)/yocto/qemu-selftest.sh'
	$(if $(ONLY),,python3 yocto/audio-check.py $(WORK)/build/selftest/vm*/audio.wav)
	$(if $(ONLY),,$(PREFIX)/bin/phone-cts-verify --root-beside $(WORK)/build/selftest/vm*/cts-device.json)

# The selftest on a kernel that is not mainline (24-sku-framework.md §8.10):
# the image with yocto/kas/phone-qemuarm64-gki.yml (the Android common
# kernel android12-5.10, built as a vendor's GKI kernel), then
# yocto-selftest on it, ONLY and SELFTEST_VMS as there. A WORK of its own:
# its kernel replaces the image's.
KAS_GKI ?= yocto/kas/phone-qemuarm64-gki.yml
yocto-gki-test:
	$(MAKE) yocto-build KASFILE=$(KAS_GKI)
	$(MAKE) yocto-selftest KASFILE=$(KAS_GKI)

# The selftest on the keyboard emulator beside the default 9-key one:
# qemu-qwerty (QWERTY_SKU), the QCM6490 keyboard phones' stand-in, whose
# keys step names its own keys (no Fn layer, no /); its image, then
# yocto-selftest on it, ONLY and SELFTEST_VMS as there. A WORK of its own
# (QWERTY_WORK): the same machine's image would replace the default SKU's
# in WORK, which the other QEMU tests boot.
QWERTY_SKU ?= qemu-qwerty
QWERTY_WORK ?= $(YOCTO)/qwerty-work
.PHONY: yocto-qwerty-test
yocto-qwerty-test:
	$(MAKE) yocto-build SKU=$(QWERTY_SKU) WORK=$(QWERTY_WORK)
	$(MAKE) yocto-selftest SKU=$(QWERTY_SKU) WORK=$(QWERTY_WORK)

# Boots with phone.gui=1: the renderer on the virtio-gpu DRM display, keys
# from the QEMU monitor, screendumps under $(WORK)/build/gui-shots.
# GUI_ENV='NAME=value ...': set for every service, e.g. PHONE_PAINT_GPU=soft;
# GUI_WAIT: a whole number, above 1 for a renderer that takes many seconds a
# frame (each screen then waits until it settles, yocto/qemu-gui-drive.py).
# GUI_PARTS: some of keys push input touch power only (yocto-gui-gpu's too).
GUI_ENV ?=
GUI_WAIT ?= 1
GUI_PARTS ?=
yocto-gui: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'PHONE_GUI_ENV="$(GUI_ENV)" PHONE_GUI_WAIT=$(GUI_WAIT) PHONE_GUI_PARTS="$(GUI_PARTS)" sh $(KAS_KARIO)/yocto/qemu-gui.sh'

# phone-paint's GPU path on that display through Mesa's softpipe, also
# rendering on another DRM file than the display's, its screendumps
# against the CPU path's, and a GPU failing mid-run
# (docs/42-gpu-rendering.md §7; about five hours). GUI_GPU_RUNS: some of
# gpu gpu-split gpu-fail only, after the CPU's run.
GUI_GPU_RUNS ?=
yocto-gui-gpu: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'PHONE_GUI_GPU_RUNS="$(GUI_GPU_RUNS)" PHONE_GUI_PARTS="$(GUI_PARTS)" sh $(KAS_KARIO)/yocto/qemu-gui-gpu.sh'

# The web view on QEMU as the OnePlus 6T runs it (40-testing.md §15): the
# image with yocto/kas/web-test.yml (the 6T's WPE WebKit, Mesa and CPU
# tune), then one phone.gui=1 boot a run (yocto/qemu-web.sh): the sandboxed
# CPU path (the browser's page and form, the chat sample's article), the GPU path
# on softpipe, a page that crashes its web process; then the selftest's web
# cases on that image. WEB_RUNS: some of cpu gpu crash selftest (the
# default), gpu-dmabuf (the GPU path on QEMU's virgl, after cpu, whose
# screendumps it compares with: WEB_RUNS='cpu gpu-dmabuf'), or debug runs
# (d-core+noseccomp: PHONE_WEBVIEW_DEBUG=core,noseccomp).
KAS_WEBTEST ?= yocto/kas/web-test.yml
WEB_RUNS ?=
yocto-web-test: testmedia
	$(MAKE) yocto-build KASEXTRA=$(KAS_WEBTEST)$(if $(KASEXTRA),:$(KASEXTRA))
	$(KASCMD) shell $(KASFILE)$(SKUCONF)$(SRCCONF):$(KAS_WEBTEST)$(if $(KASEXTRA),:$(KASEXTRA)) \
	    -c 'PHONE_WEB_RUNS="$(WEB_RUNS)" sh $(KAS_KARIO)/yocto/qemu-web.sh'

# Semantic-vs-web comparison on the device (adds WPE WebKit + cog, see docs/15).
yocto-web-build:
	$(MAKE) yocto-build KASEXTRA=$(KAS_WEB)

# runqemu boots the image built last: the web image, whose python3 runs
# bench.py and cog the web route (the default image has neither).
yocto-bench: yocto-web-build
	$(KASCMD) shell $(KASFILE)$(SKUCONF)$(SRCCONF):$(KAS_WEB) -c 'sh $(KAS_KARIO)/yocto/qemu-bench.sh'

# The low-memory stress run: the web image on a 1 GB SKU, rounds of SMS,
# chat, photos, a video and an app's web pages over it with music in the
# background; every step in its time, the renderer and the system services
# never lost, the kernel's OOM killer never needed (stress-boot.sh).
# STRESS_MEM= the machine's memory in MB, the SKU's tier kept; ZRAM=0
# boots without zram (here and in yocto-soak). STRESS_SCRIPT=<name>: the
# rounds of /usr/share/phone/<name>.script instead. STRESS_SWAP=apps: only
# the apps' groups swap; STRESS_SWAP=swappiness-<n>: that vm.swappiness.
# STRESS_TIMEOUT=<minutes> the run may take (90). STRESS_WEB_MIN=<MB>: the
# least MemTotal apps' pages open with instead of the SKU's (0: any).
# PRESSURE_TRIGGER=tight|wake|tight-under-25: what the Shell's memory
# pressure trigger counts for (here and in yocto-soak). STRESS_WATCH_LOOP=1:
# the Shell's loop watchdog's lines (where its loop stuck) in the report.
STRESS_SKU ?= qemu-t9-1g
STRESS_ROUNDS ?= 5
yocto-stress:
	$(MAKE) yocto-build SKU=$(STRESS_SKU) KASEXTRA=$(KAS_WEB)
	$(KASCMD) shell $(KASFILE)$(SKUCONF)$(SRCCONF):$(KAS_WEB) \
	    -c '$(if $(STRESS_MEM),PHONE_STRESS_MEM=$(STRESS_MEM) )$(if $(ZRAM),PHONE_ZRAM=$(ZRAM) )$(if $(STRESS_SCRIPT),PHONE_STRESS_SCRIPT=$(STRESS_SCRIPT) )$(if $(STRESS_SWAP),PHONE_STRESS_SWAP=$(STRESS_SWAP) )$(if $(STRESS_TIMEOUT),PHONE_STRESS_TIMEOUT=$(STRESS_TIMEOUT) )$(if $(STRESS_WEB_MIN),PHONE_STRESS_WEB_MIN=$(STRESS_WEB_MIN) )$(if $(PRESSURE_TRIGGER),PHONE_PRESSURE_TRIGGER=$(PRESSURE_TRIGGER) )$(if $(STRESS_WATCH_LOOP),PHONE_STRESS_WATCH_LOOP=$(STRESS_WATCH_LOOP) )PHONE_STRESS_ROUNDS=$(STRESS_ROUNDS) sh $(KAS_KARIO)/yocto/qemu-stress.sh'

# The switching run: the stress run's report over webswitch.script, five
# sample sites (examples/websites) opened in turn from the search,
# WEBSWITCH_ROUNDS times each; STRESS_MEM, STRESS_SKU and ZRAM as there.
WEBSWITCH_ROUNDS ?= 4
.PHONY: yocto-webswitch
yocto-webswitch:
	$(MAKE) yocto-stress STRESS_SCRIPT=webswitch STRESS_ROUNDS=$(WEBSWITCH_ROUNDS)

# The soak run on the device: SOAK_ROUNDS rounds of shell/soak.script in
# one Shell with the pixel renderer, the Shell's, its services' and the
# system's daemons' memory, descriptors and threads (and the Shell's
# goroutines) sampled every SOAK_EVERY seconds; a failed round, a restarted
# service or sustained growth fails it (soak-boot.sh). The samples and the
# report are left in $(WORK)/build/soak-files/. SOAK_CRYPT=1 with
# KASEXTRA=yocto/kas/crypt-qemu.yml: the Shell's state directory encrypted.
SOAK_ROUNDS ?= 20
SOAK_EVERY ?= 60
.PHONY: yocto-soak
yocto-soak:
	$(MAKE) yocto-build
	$(KASCMD) shell $(KASCONF) -c '$(if $(SOAK_MEM),PHONE_SOAK_MEM=$(SOAK_MEM) )$(if $(ZRAM),PHONE_ZRAM=$(ZRAM) )$(if $(SOAK_CRYPT),PHONE_SOAK_CRYPT=$(SOAK_CRYPT) )$(if $(PRESSURE_TRIGGER),PHONE_PRESSURE_TRIGGER=$(PRESSURE_TRIGGER) )PHONE_SOAK_ROUNDS=$(SOAK_ROUNDS) PHONE_SOAK_EVERY=$(SOAK_EVERY) sh $(KAS_KARIO)/yocto/qemu-soak.sh'

yocto-run: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'runqemu qemuarm64 nographic slirp snapshot'

# The SKUs: check them all (part of make test), write one's files, build
# one's firmware package (make sku SKU=kario-t9-sd662-2g): its image, then
# build/sku/<sku>/firmware/ with a manifest.
sku-check: bsp-fetch kernel-fetch $(if $(wildcard vendor),vendor/modules.txt)
	$(BSPENV) PHONE_KERNEL_SRC=$(KERNEL_DIR) python3 tools/sku.py check
	$(BSPENV) PHONE_KERNEL_SRC=$(KERNEL_DIR) python3 -m unittest -q tools/sku_test.py tools/kernel_src_test.py tools/factorypkg_test.py tools/productcheck_test.py tools/sourcepkg_test.py tools/version_conf_test.py tools/slots_test.py tools/slot_avb_test.py tools/fwparts_test.py tools/rescue_test.py tools/rescuefont_test.py tools/phone_chroot_test.py tools/android_compare_test.py tools/perf_apps_test.py tools/perf_gc_test.py tools/perf_idle_test.py

# The kernel tree sku-check checks the boards' device trees, wake GPIOs and
# part drivers against: linux-yocto at the commit QEMU's image builds, only
# what the checks read, in build/kernel-src (tools/kernel-src.py; from the
# Yocto download directory's mirror when it has the commit), and a copy of
# it with the device tree hunks of the patches kario-bsp's appends of
# linux-yocto add for the boards' machines (the QCM6490 carriers' trees) in
# build/kernel-src-bsp; or PHONE_KERNEL_SRC as it is.
PHONE_KERNEL_SRC ?=
KERNEL_FETCHED = $(CURDIR)/build/kernel-src
KERNEL_DIR = $(if $(PHONE_KERNEL_SRC),$(abspath $(PHONE_KERNEL_SRC)),$(CURDIR)/build/kernel-src-bsp)
kernel-fetch: $(if $(PHONE_KERNEL_SRC),,bsp-fetch)
	$(if $(PHONE_KERNEL_SRC),@echo "kernel tree: $(KERNEL_DIR) as it is (PHONE_KERNEL_SRC)",python3 tools/kernel-src.py fetch $(KERNEL_FETCHED) $(YOCTO)/cache/downloads && $(BSPENV) python3 tools/kernel-src.py patch $(KERNEL_DIR) $(KERNEL_FETCHED))

# Today's kernel contract on the kernels $(WORK) has configured, each with
# the tier and needs its build checked it with (24-sku-framework.md
# §8.10.2): a build checks a kernel only when it configures it again.
# CONFIGURE=1 (yocto-build's variables): bitbake configures the kernel
# first, which a kernel from the shared state never was; its parse needs
# what yocto-src writes, as yocto-build's does (the SKU's machine, every
# recipe's source tarball).
.PHONY: kernel-contract
kernel-contract: $(if $(CONFIGURE),yocto-src)
	$(if $(CONFIGURE),$(KASCMD) shell $(KASCONF) -c 'bitbake -c phone_kernel_contract virtual/kernel')
	python3 tools/kernel-contract.py built $(WORK)/build

# kario-bsp at the pinned commit in build/kario-bsp, or KARIO_BSP as it is.
bsp-fetch:
	$(if $(KARIO_BSP),@echo "kario-bsp: $(BSP_DIR) as it is (KARIO_BSP)",python3 scripts/kario-bsp.py fetch $(BSP_DIR))
	@python3 scripts/kario-bsp.py layers $(BSP_DIR) > /dev/null

# kario-bsp's layers when there are (make bsp-fetch, KARIO_BSP): gen refuses
# a board of theirs without them, so without KARIO_BSP and with no layers
# fetched yet a refusal fetches them and gens again (a QEMU SKU's build
# needs no network for it). The build's kas files and mounts: the other
# repositories source.txt names.
SKUGEN = KARIO_BSP_LAYERS=$$(python3 scripts/kario-bsp.py layers $(BSP_DIR) 2>/dev/null) python3 tools/sku.py gen $(SKU) --work $(WORK) $(if $(filter git,$(SRC)),--rev '$(REV)') \
         --kas '$(KASCONF)' --mounts "$(strip $(KASMOUNTS))"
sku-gen:
	$(SKUGEN)$(if $(KARIO_BSP),, || { ! python3 scripts/kario-bsp.py layers $(BSP_DIR) > /dev/null 2>&1 && python3 scripts/kario-bsp.py fetch $(BSP_DIR) && $(SKUGEN); })

# A SKU whose board's machine is kario-bsp's (tools/sku.py bsp: the 6T's,
# the QCM6490 phones') gens with kario-bsp fetched first, as make sku
# builds with it: its files are the pinned commit's whatever was fetched
# before (24-sku-framework.md §8.7.1). Other SKUs fetch nothing.
sku-gen: $(if $(shell python3 tools/sku.py bsp $(SKU) 2>/dev/null),bsp-fetch)

# Every SKU in sku/skus is a target of its own: make sku-<name> builds its
# firmware package (make sku SKU=<name>); make skus lists them.
SKUS := $(sort $(basename $(notdir $(wildcard sku/skus/*.toml))))
SKU_TARGETS := $(addprefix sku-,$(SKUS))
.PHONY: skus $(SKU_TARGETS)
skus:
	@python3 tools/sku.py list | sed 's/^/sku-/'
$(SKU_TARGETS): sku-%:
	$(MAKE) sku SKU=$*

# System updates (25-system-update.md): development keys outside git, and
# the A/B update test on QEMU (yocto/qemu-ota.sh, a boot for each step:
# held back by a staged rollout and a pause, refuse, install adaptively,
# mark good with the shell and renderer up, install back, three boots whose
# renderer cannot start, roll back, a tampered slot, descriptor and vbmeta
# image, automatic updates on metered and unmetered Wi-Fi, a power cut and
# a full data partition while installing, a rollback index below the
# stored minimum). In OTAKEYS ota-keys.sh keeps a key that is there and
# lists those it makes in development-keys.txt, which make product refuses.
OTAKEYS ?= $(WORK)/ota-keys
ota-keys:
	sh yocto/ota-keys.sh $(OTAKEYS)

# phone-ota-delta (25-system-update.md §5): for this machine, where it makes
# incremental payloads, and for the phones, inside each delta bundle.
OTA_GOARCH ?= arm64
.PHONY: ota-delta
ota-delta:
	CGO_ENABLED=0 $(GO) build -trimpath -o build/bin/ ./cmd/phone-ota-delta
	CGO_ENABLED=0 GOOS=linux GOARCH=$(OTA_GOARCH) $(GO) build -trimpath -ldflags='-s -w' -o build/ota/linux-$(OTA_GOARCH)/ ./cmd/phone-ota-delta

# The signed update bundle of the image (phone-bundle, and the one signed by
# an untrusted key for the update test). OTA_DELTA_FROM="<label>[@<formats>]=<image> ...":
# also a delta bundle from each earlier slot image or A/B disk (paths in the
# container) into OTA_DELTA_OUT, <label>.raucb with the generator's report;
# without the applier where <formats> (that system's own) has the payload's.
OTA_DELTA_FROM ?=
OTA_DELTA_OUT ?= /work/build/ota-deltas
yocto-bundle: sku-gen src-conf $(if $(OTA_DELTA_FROM),ota-delta)
	$(KASCMD) shell $(KASCONF) -c 'bitbake phone-bundle$(if $(OTA_DELTA_FROM), && sh $(KAS_KARIO)/yocto/qemu-ota-delta.sh bundle $(OTA_DELTA_OUT) $(OTA_DELTA_FROM))'

# OTA_SERVER and OTA_ROLLOUT (paths in the container): an update server and
# a staged-rollout tool to run against instead of checking the reports alone.
# OTA_TIMEOUT_SCALE: the run's limits that many times as long, for a busy host.
OTA_TIMEOUT_SCALE ?= 1
yocto-ota-test: build sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'bitbake phone-bundle phone-bundle-untrusted phone-bundle-otherdevice && OTA_SERVER=$(OTA_SERVER) OTA_ROLLOUT=$(OTA_ROLLOUT) sh $(KAS_KARIO)/yocto/qemu-ota.sh --timeout-scale $(OTA_TIMEOUT_SCALE)'

# Power cuts during a system update on QEMU (25-system-update.md §3.2):
# during the download, half-way through the slot's write, before the slot is
# made primary, while the boot state is written; each followed by the old
# system's start and the install retried from Settings.
yocto-ota-cut-test: build sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'bitbake phone-bundle && sh $(KAS_KARIO)/yocto/qemu-ota-cut.sh'

# A system update's download going silent half-way on QEMU
# (25-system-update.md §3.1): the server stops sending, then the phone's
# address changes under its connections; each install must go on after the
# Shell's install proxy ends the silent download, with neither the kernel's
# NBD timeout nor a retry of the Shell's. Then the server silent past that
# timeout: RAUC must end the install with its error, its service alive,
# and the Shell's retry install it.
yocto-ota-stall-test: build sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'bitbake phone-bundle && sh $(KAS_KARIO)/yocto/qemu-ota-stall.sh'

# The OnePlus 6T's userdata layout on QEMU (39-oneplus-6t.md §1): the root
# file system on a GPT partition named userdata, booted through
# phone-initramfs with what the phone's bootloader may append to the
# command line, and without an initramfs, as the 6T's boot image was.
# USERDATA_ONLY: the selftest's cases each boot runs (a regular expression of
# their names; by default the first one).
USERDATA_ONLY ?=
yocto-userdata-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'USERDATA_ONLY="$(USERDATA_ONLY)" sh $(KAS_KARIO)/yocto/qemu-userdata.sh'

# The 6T's coprocessor firmware read from its own partitions at boot
# (39-oneplus-6t.md §10): the userdata layout's disk with fakes of its
# modem, bluetooth and vendor partitions, slot b's linked before
# switch_root and found by the started system, the partitions untouched.
yocto-fwparts-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-fwparts.sh'

# A new phone's setup wizard (19-core-apps.md §1.7) on that disk, the
# firmware the image's (fajita-closedfw.yml's ramdisk, no firmware.conf)
# and the phone's own partitions': phone.gui=1 on a new data partition,
# the language step left by OK, another language, and taps on the soft keys.
yocto-setupwizard-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-setupwizard.sh'

# Dynamic partitions on QEMU (43-phone-partitions.md §7.2): the A/B disk's
# root pair as logical partitions of a super partition, mapped by
# phone-initramfs; slot a, then slot b, each through the selftest's first case.
# SUPER_ONLY: the selftest's cases each slot runs (a regular expression of
# their names; by default the first one).
SUPER_ONLY ?=
yocto-super-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'SUPER_ONLY="$(SUPER_ONLY)" sh $(KAS_KARIO)/yocto/qemu-super.sh'

# Kario's verified A/B boot on QEMU (43-phone-partitions.md §8.8.4): U-Boot
# with kario_boot (yocto/kas/uboot-qemu.yml) as QEMU's firmware, on a disk
# laid out like the reference phones' with this build's kernel and
# initramfs in boot_a and boot_b; the image is the overlay's, whose system
# keeps the slot in misc as U-Boot does (slots = "bootctl"): a slot on
# trial the system marks successful itself, a changed boot image, vbmeta
# signed by another key (refused locked, orange unlocked), a slot failing
# until its tries are spent, a rollback index below the stored one, an
# update RAUC installs into the other slot, no bootable slot, the
# bootloader message's boot-recovery (left by the host, and by the system
# itself on phone-dev reboot recovery), and U-Boot's fastboot. UBOOT_ONLY:
# some of those cases (yocto/qemu-uboot.py).
KAS_UBOOT ?= yocto/kas/uboot-qemu.yml
UBOOT_ONLY ?=
yocto-uboot-test: yocto-src
	$(KASCMD) shell $(KASCONF):$(KAS_UBOOT) -c 'bitbake u-boot phone-image && UBOOT_ONLY="$(UBOOT_ONLY)" sh $(KAS_KARIO)/yocto/qemu-uboot.sh'

# OP-TEE on the emulator (31-lock-and-biometrics.md §12.7): the image with
# yocto/kas/tee-qemu.yml last (meta-arm's qemuarm64-secureboot: TF-A,
# OP-TEE, U-Boot; optee-client, Kario's TA), then the selftest's TEE case
# in it (TEE_ONLY, as ONLY= is). Its machine's deploy directory is its
# own, so a WORK may hold it beside the plain image.
KAS_TEE ?= yocto/kas/tee-qemu.yml
TEE_ONLY ?= ^TEE
yocto-tee-test:
	$(MAKE) yocto-build KASEXTRA=$(if $(KASEXTRA),$(KASEXTRA):)$(KAS_TEE)
	$(MAKE) yocto-selftest KASEXTRA=$(if $(KASEXTRA),$(KASEXTRA):)$(KAS_TEE) ONLY='$(TEE_ONLY)'

# The TA's count of a PIN's wrong tries across a real restart, and each
# way of erasing the data ending the lock screen PIN's record in the TA
# (docs/43 §11.5): the image with yocto/kas/tee-qemu.yml last, booted on
# one copy of its root file system and two of its A/B disk
# (yocto/qemu-teepin.sh; TEEPIN_DISKS=root, ab or rescue for one);
# yocto-teepin-step runs them on the image WORK has.
TEEPIN_DISKS ?=
yocto-teepin-test:
	$(MAKE) yocto-build KASEXTRA=$(if $(KASEXTRA),$(KASEXTRA):)$(KAS_TEE)
	$(MAKE) yocto-teepin-step KASEXTRA=$(if $(KASEXTRA),$(KASEXTRA):)$(KAS_TEE)

yocto-teepin-step: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-teepin.sh $(TEEPIN_DISKS)'

# The radio relay on the emulator (24-sku-framework.md §8.9.1): the image
# with yocto/kas/radio-qemu.yml last (telephonyd on the android-radio
# backend, through the HAL host's relay to the fake radio HAL), then the
# selftest's HAL cases in it (RADIO_ONLY, as ONLY= is). Its image replaces
# the plain one in WORK (the same machine): yocto-build without the
# overlay builds that again.
KAS_RADIO ?= yocto/kas/radio-qemu.yml
RADIO_ONLY ?= ^HAL\b
yocto-radio-test:
	$(MAKE) yocto-build KASEXTRA=$(if $(KASEXTRA),$(KASEXTRA):)$(KAS_RADIO)
	$(MAKE) yocto-selftest KASEXTRA=$(if $(KASEXTRA),$(KASEXTRA):)$(KAS_RADIO) ONLY='$(RADIO_ONLY)'

# The OnePlus 6T's boot chain (39-oneplus-6t.md §5.1): U-Boot with
# kario_boot in its ABL mode (yocto/kas/fajita-uboot.yml), which the 6T's
# ABL starts as an Android boot image; bitbake u-boot only, then the image
# checked against this build's AVB key (yocto/fajita-uboot.py). With
# KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9.
yocto-fajita-uboot: yocto-src
	$(KASCMD) shell $(KASCONF):yocto/kas/fajita-uboot.yml -c 'bitbake u-boot'
	python3 yocto/fajita-uboot.py check $(WORK)/build/tmp/deploy/images/oneplus-fajita/u-boot-oneplus-fajita.img --key $(OTAKEYS)/avb.pub.pem

# Charger mode on QEMU (28-battery.md §10): booted as the 6T's bootloader
# boots a phone its charger started, with test_power's battery; the
# charger's screen, then the power-off once the chargers are unplugged;
# a second boot: a hold at 2% waits, and the start comes at 3%.
yocto-charger-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-charger.sh'

# The last restart's reason on QEMU (17-app-sandbox.md §5.2): a kernel panic
# (sysrq c), the boot after it shows it and keeps its log from pstore, a
# clean reboot after that keeps it no second time; a reset at once (sysrq
# b) reads as a reset, not a watchdog's; the hardware watchdog's own reset
# reads as the watchdog's.
yocto-lastboot-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-lastboot.sh'

# Power cuts in the middle of state writes on QEMU (11-platform-architecture.md
# §17, 47-6t-checklist-part1.md §14.41): a boot for each cut (sysrq b) at a point of
# package statefile's writes, of files written in place the old way, or at a
# random moment among rounds of writes; the boot after each checks what it
# left as the readers read it.
yocto-statecut-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-statecut.sh'

# The data partition really full on QEMU (19-core-apps.md §1.6), on the A/B
# disk: one file written as an app, in its sandbox, until the kernel refuses
# it, then by root to root's last block; the storage notice, the camera's
# refusal, the services restarted, a power cut and the initramfs's check, an
# SMS held, and all of it back without a restart once the file is removed.
yocto-fulldata-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-fulldata.sh'

# The move into encryption of a data partition made before its board
# encrypted the user data, on QEMU (43-phone-partitions.md §11.9): the
# plain image's A/B disk booted once with an owner's data put on it; then
# the image of yocto/kas/crypt-olddisk-qemu.yml (a crypt board's kernel
# and partitions.conf) on that data partition: the owner asks on Settings'
# Data encryption page and restarts from it, the start after moves the
# directories into their classes, the data and the page are checked; a
# copy asked before its first start shows the move's screen
# (yocto/qemu-cryptmove.sh). Both images in WORK, one after the other;
# yocto-cryptmove-step runs one step (CRYPTMOVE_STEP=fill or move) on the
# image WORK has.
KAS_CRYPTMOVE ?= yocto/kas/crypt-olddisk-qemu.yml
yocto-cryptmove-test:
	$(MAKE) yocto-build
	$(MAKE) yocto-cryptmove-step CRYPTMOVE_STEP=fill
	$(MAKE) yocto-build KASEXTRA=$(if $(KASEXTRA),$(KASEXTRA):)$(KAS_CRYPTMOVE)
	$(MAKE) yocto-cryptmove-step CRYPTMOVE_STEP=move KASEXTRA=$(if $(KASEXTRA),$(KASEXTRA):)$(KAS_CRYPTMOVE)

yocto-cryptmove-step: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-cryptmove.sh $(CRYPTMOVE_STEP)'

# The state partition on QEMU (43-phone-partitions.md §8.7, §8.4), on copies
# of the A/B disk: its primary superblock zeroed between two boots and
# repaired from its backup; another file system on it, rescue mode with
# reason state refusing to erase or install; an unclean shutdown, checked
# once at the next boot.
yocto-statepart-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-statepart.sh'

# A factory reset on a damaged data partition on QEMU (31-lock-and-biometrics.md
# §11, 43-phone-partitions.md §8.7), on copies of the A/B disk: the
# Shell's request with the data partition's primary superblock zeroed, and
# rescue mode's "Erase all data" on the same, each repaired and made anew
# with the device's keys and the factory's files kept; its first MiB
# overwritten, made anew all the same.
yocto-wiperepair-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-wiperepair.sh'

# Rescue mode's "Erase all data" on a board without a state partition on
# QEMU (43-phone-partitions.md §8.4, §8.7): the disk of yocto-uboot-test
# without its state partition, the persistent area on the data partition
# as on the 6T, rescue mode asked by misc's boot-recovery; the data
# partition repaired and emptied in place after its primary superblock was
# zeroed, left as it is when the repair does not let it mount (its first
# MiB overwritten) (yocto/qemu-rescueerase.sh).
yocto-rescueerase-test: yocto-src
	$(KASCMD) shell $(KASCONF):$(KAS_UBOOT) -c 'bitbake u-boot phone-image && sh $(KAS_KARIO)/yocto/qemu-rescueerase.sh'

# The Shell's watchdog on QEMU (17-app-sandbox.md §5.2): one phone.gui=1
# boot; the Shell stopped by SIGSTOP is ended by systemd's watchdog and
# restarted, phone-display.service's ExecStopPost keeps the stop, the new
# Shell tells it once, a clean restart after it keeps and tells nothing.
yocto-shellwatchdog-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-shellwatchdog.sh'

# How long a power-off takes on QEMU (11-platform-architecture.md §5): two
# phone.gui=1 boots powered off once the Shell is up, every service as it
# is, then with a service beside them that ignores SIGTERM, which the stop
# timeout ends; each unit's stop timed from the kernel's log.
yocto-stoptimeout-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-stoptimeout.sh'

# The power menu's Restart on QEMU (28-battery.md §7): one phone.gui=1 boot
# of the build's image (make product's too), the power button held for the
# menu and 2 pressed; the machine must restart, not power off, the Shell
# come up again and phone-lastboot say it was shut down to restart.
yocto-reboot-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-reboot.sh'

# What the long-running services reach of /var/lib/phone on QEMU
# (17-app-sandbox.md §5.7): one phone.gui=1 boot; each service's view, and
# a probe in its sandbox after a restart: the device key and the factory
# identity out of reach, what the narrowed units write and keep.
yocto-servicepaths-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-servicepaths.sh'

# Rescue mode on QEMU (43-phone-partitions.md §8.4): three boots that never
# come up healthy bring it by themselves; volume down and power held from a
# USB keyboard bring it too; the boot logs shown and saved to a USB stick,
# the build's bundle installed from it, the factory reset asked and done.
yocto-rescue-test: build sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'bitbake phone-bundle && sh $(KAS_KARIO)/yocto/qemu-rescue.sh'

# The data locked screen on QEMU (43-phone-partitions.md §11.6), with
# KASEXTRA=yocto/kas/crypt-qemu.yml: shell/ swapped for a plain directory,
# the screen up instead of the Shell, 112 dialled from it on the simulated
# modem, handed to the fake audio HAL, its ringback (phone-audiod restarted
# meanwhile) and voice, Speaker, mute, the volume keys and a keypad tone;
# swapped back, the Shell again; phone-datakeys made to fail, the screen
# saying so, 112 dialled again; restored, the Shell again.
yocto-datalocked-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-datalocked.sh'

# Factory mode on QEMU (40-testing.md §10): booted with kario.factory=1,
# the runner's automatic checks, a missing sound card failing them, the
# provisioning through the runner, the refusals after it; a second boot of
# the provisioned disk refuses factory mode.
yocto-factory-test: sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-factory.sh'

# An update across versions: yocto-ota-base keeps this build (A/B disk, slot
# image, file list, its applier's payload formats) as the base; after changes
# and a rebuild, yocto-ota-delta installs this build on copies of the base
# from a delta bundle made against the base (with a rollback, an update from
# B back to A, a power cut while it is written, a damaged delta falling back
# to the full bundle) and adaptively from the full bundle, and reports the
# bytes each downloaded against the blocks and files that changed.
# OTA_DELTA_CANAPPLY=<n>: only the lane of the network gone while the hook's
# can-apply reads the payload's header, n times with each applier.
yocto-ota-base: ota-delta sku-gen src-conf
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-ota-delta.sh save'

OTA_DELTA_CANAPPLY ?=
yocto-ota-delta: build ota-delta sku-gen src-conf yocto-src
	$(KASCMD) shell $(KASCONF) -c 'bitbake phone-bundle phone-bundle-untrusted && sh $(KAS_KARIO)/yocto/qemu-ota-delta.sh run$(if $(OTA_DELTA_CANAPPLY), canapply $(OTA_DELTA_CANAPPLY))'

# Earlier releases' A/B disks updated through Settings to a later release,
# from its own latest.json and bundles (paths inside kas-container, e.g.
# OTA_RELEASE="/repo/dist/v0.7.1 /repo/dist/v0.7.0 /repo/dist/v0.6.0" from
# kario-internal: the new one first).
yocto-ota-release: sku-gen src-conf
	@test -n "$(OTA_RELEASE)" || { echo "make yocto-ota-release OTA_RELEASE=\"<new dist dir> <old dist dir>...\""; exit 1; }
	$(KASCMD) shell $(KASCONF) -c 'bitbake phone-bundle-untrusted && sh $(KAS_KARIO)/yocto/qemu-ota-delta.sh release $(OTA_RELEASE)'

# The phone against cloud services (R42): the store, push gateway and update
# server run in the build container, the image is built naming them
# (phone-services) and boots its cloud test; then it is built without them.
yocto-cloud-test: build sku-gen src-conf yocto-src
	$(KASCMD) shell $(KASCONF) -c 'sh $(KAS_KARIO)/yocto/qemu-cloud.sh'

# The SKU's firmware package; where it holds Kario's ABL, none unless the
# ABL carries the AVB key this build signs with (kario-bsp's abl_check.py,
# from the checkout bsp-fetch makes: a copy without build/ has none).
sku: bsp-fetch yocto-build
	python3 tools/sku.py package $(SKU) $(WORK)/build/tmp/deploy/images --key $(OTAKEYS)/avb.pub.pem --bsp $(BSP_DIR)

# A user image (27-usb-typec.md §4.2): the SKU's build with
# yocto/kas/product.yml after every other overlay (no bring-up aids or boot
# log, root locked, no SSH server but the developer account's on the
# trusted cable), then tools/productcheck.py: the
# firmware package as make sku makes it, where the board has one, and the
# checks a user image must pass, each printed. VERSION=0.6.0 (above): the
# image says that release's version, and productcheck checks it does.
# Checked as a release (--release: no development keys, a rollback floor,
# no stand-in or example servers) but with PRODUCT_DEV=1 on the command
# line: an engineering build, which productcheck's last line names. Then
# tools/sourcepkg.py: the licences, the GPL sources and the kernel's .config in
# $(WORK)/build/tmp/deploy/release/<machine>/ (24-sku-framework.md §8.5),
# checked.
KAS_PRODUCT ?= yocto/kas/product.yml
.PHONY: product
product: version-conf bsp-fetch
	$(MAKE) yocto-build KASEXTRA=$(if $(KASEXTRA),$(KASEXTRA):)$(KAS_PRODUCT)
	$(BSPENV) python3 tools/productcheck.py --package$(if $(and $(filter command,$(origin PRODUCT_DEV)),$(filter 1,$(PRODUCT_DEV))),, --release) --key $(OTAKEYS)/avb.pub.pem --bsp $(BSP_DIR)$(if $(VERSIONCONF), --version $(VERSIONQ)) $(SKU) $(WORK)
	$(BSPENV) python3 tools/sourcepkg.py$(if $(VERSIONCONF), --version $(VERSIONQ)) --keys $(OTAKEYS) $(SKU) $(WORK)

# Try the image by hand: it boots into the pixel UI on QEMU's display,
# served over VNC on 127.0.0.1:5900 of this machine (forward the port to
# yours); the PC keyboard is the keypad (13 §4.1). Changes are not kept.
yocto-vnc: sku-gen src-conf
	$(KASENV) $(KAS) --runtime-args "--publish 127.0.0.1:5900:5900 $(KASMOUNTS)" shell $(KASCONF) \
	    -c 'runqemu qemuarm64 publicvnc serialstdio slirp snapshot bootparams="phone.gui=1"'

# Regenerate the embedded Mermaid renderer (lovely-mermaid, Apache-2.0) and
# its licence; the bundle's first line names the version. make mermaid-check
# says when npm has a newer release (information, never a failure): then
# make mermaid-bundle MERMAID_VERSION=<it>, set it here, and go test -run
# Mermaid ./shell names what else to update (docs/14 §8.1, docs/22 §3.2).
MERMAID_VERSION := 0.3.3
.PHONY: mermaid-bundle mermaid-check
mermaid-bundle:
	rm -rf build/mermaid && mkdir -p build/mermaid
	cd build/mermaid && npm init -y >/dev/null && npm i --ignore-scripts --no-audit --no-fund lovely-mermaid@$(MERMAID_VERSION) && \
	npx -y esbuild@0.25.0 node_modules/lovely-mermaid/dist/index.js --bundle --format=iife \
	    --global-name=LovelyMermaid --target=es2017 --minify --legal-comments=eof \
	    '--banner:js=// lovely-mermaid $(MERMAID_VERSION) (make mermaid-bundle)' \
	    --outfile=../../shell/mermaid/lovely-mermaid.iife.js && \
	cp node_modules/lovely-mermaid/LICENSE ../../shell/mermaid/LICENSE.lovely-mermaid

mermaid-check:
	@latest=$$(npm view lovely-mermaid version 2>/dev/null); \
	if [ -z "$$latest" ]; then echo "mermaid-check: npm did not answer; lovely-mermaid $(MERMAID_VERSION) is bundled"; \
	elif [ "$$latest" = "$(MERMAID_VERSION)" ]; then echo "mermaid-check: lovely-mermaid $(MERMAID_VERSION) is bundled, npm's newest"; \
	else echo "mermaid-check: npm has lovely-mermaid $$latest, $(MERMAID_VERSION) is bundled: make mermaid-bundle MERMAID_VERSION=$$latest"; fi

# This repository as its one commit, pushed over the remote's
# (scripts/publish.sh).
publish:
	sh scripts/publish.sh "Kario, a keyboard-first phone OS: shell, services, renderer, SDK, apps, Yocto layer, docs"

clean:
	rm -rf build
