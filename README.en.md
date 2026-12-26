> English translation of [the Chinese original](README.md). The Chinese text is authoritative; keep both in sync.

# Kario — a keyboard-first phone system

Apps describe a semantic UI (`phone.Ui`); the system takes care of rendering, the input method, permissions and secure UI. This repository is the open-source platform: the Shell (UI, capability broker, system UI), the system services, the SDK, the system apps, sample apps (the chat and pay samples among them), telephonyd, the compatibility tests, the Yocto layer, the pixel renderers phone-paint (used on the device) and phone-gui (for comparison), and the documentation. Design and verification results are in [docs/en/13-prototype.md](docs/en/13-prototype.md); for app development see [docs/en/22-developer-api.md](docs/en/22-developer-api.md).

## Developer guide

### 1. Setup

A Linux development machine with git, make, curl, patch, openssl, Python 3.11, pkg-config, Go 1.25, GCC 14 (C++23, telephonyd), CMake, Ninja, libcurl's development files (`fetch` in `kario-jsrt`: `libcurl4-openssl-dev` on Debian / Ubuntu, `libcurl-devel` on RHEL), Rust 1.92 (both renderers) and the Noto Sans CJK fonts; ffmpeg for video; for writing apps (`kario run`, `kario test`, `kario preview`) also Node.js 22.15 or newer (CI tests on Node 22 and 24). The commands that install all of this on Debian 13 and Fedora 45 are in [docs/en/35](docs/en/35-quickstart.md) §0 (the Go, Rust and Node.js that come with Debian 13 are all too old). Building device images also needs podman (or docker) and kas (`python3 -m venv ~/.local/kas-venv && ~/.local/kas-venv/bin/pip install kas`; `~/.local/kas-venv/bin/kas-container` is tried first, then the one on PATH, `KAS=` changes it); rootless podman needs subuids and subgids.

```bash
git clone https://github.com/kario-os/kario.git && cd kario
make doctor          # what this machine lacks: MISS for what host targets or device images cannot do without, warn for what only some checks need
make vendor          # Go dependencies into vendor/ (not in git)
make run             # in the terminal: the text UI
```

Reproducing on another machine: with the tools above installed and no MISS in the host part of `make doctor` (its exit code looks at that part only), every host target runs (`make test`, `make selftest`, `make preview`, `make pixel-selftest`); `make test` also needs to reach GitHub: it first fetches [kario-bsp](https://github.com/kario-os/kario-bsp) at the commit `yocto/kas/phone-fajita.yml` pins into `build/kario-bsp`, and fails when it cannot ([docs/en/38-contributing.md](docs/en/38-contributing.md) §11); device images build only when the device-image part has no MISS either (`make yocto-doctor` checks only that part and exits 1 when anything is missing). The first device image build needs about 150 GB of disk and a few hours, later incremental builds a few minutes; parallelism follows this machine's processors and memory (`YOCTO_JOBS=` changes it); the download cache and sstate are in `~/yocto/cache` (`YOCTO=` changes it), and copying them from an existing machine saves most of the time. Behind a proxy that limits each connection, download large files in parallel segments with `sh yocto/fetch-mirror.sh <url> <file>` into the download cache ([docs/en/13-prototype.md](docs/en/13-prototype.md) §5.1). To build a commit rather than the working tree: `make yocto-build SRC=git REV=<tag>`.

### 2. The pixel UI: `make preview`

```bash
make preview                       # the T9 bar phone by default; DEVICE=bar-qwerty / communicator for the other forms
# open http://127.0.0.1:8790; on a remote machine: ssh -L 8790:127.0.0.1:8790 <machine>
```

The renderer (phone-paint) draws in the background and each new picture is shown on the web page; the page's keyboard and buttons are the phone's keys: arrow keys, Enter = OK, Esc = back, Tab / F1 = options, F2 = right soft key, F5 = call, F4 = hang up, F3 = switch apps, `/` = command palette, and holding Alt is a long press. No display and no emulator needed. Another renderer: `make preview RENDERER=gui/target/release/phone-gui` (`make gui` first).

### 3. Adding an app

To get going: `make install-kario` (puts `kario` into `~/.local/bin`), then follow [docs/en/35](docs/en/35-quickstart.md), ten minutes: a TypeScript app in the terminal and in Cursor (Kario Studio), an app written in C++ or Go, a TypeScript app with a native module.

In TypeScript, follow `apps/calc` (KarioUI, tutorial in [docs/en/34](docs/en/34-app-tutorial.md)): `src/main.ts`, `manifest.json` (`"runtime": "js"`), `test/` (`kario test`), and build it into the system apps' directory in `scripts/stage.sh` the way it is. In Go, follow `apps/weather` (background jobs, location, app settings) or `examples/notes` (the smallest UI): `apps/<name>/main.go` (`sdk.New`, `OnStart`, `OnAction`, returning a `ui.Screen`), `manifest.json` (ID, name, permissions, `folder`), `icon.png`, and add the name to the app list in `scripts/stage.sh`. It then opens in `make run` or `make preview`. Capability and event names are all in `ui/`: `ui/caps.go` (capabilities), `ui/names.go` (actions, states, events, settings keys); do not write the strings yourself; the system services' interfaces are in `svc/`. `scripts/const-check.py` in `make test` stops code that writes these strings again.

C/C++ apps use `sdk/c` (example `sdk/c/examples/hello-cpp`; its manifest in the system image is `apps/hello-cpp`); your own C/C++ or Go app directory (the manifest names `exec`, the program built next to it) runs in the development machine's Shell with `kario run`; JS / TypeScript mini-programs: see `apps/miniapp`; packaging, signing and installing third-party apps: [docs/en/22-developer-api.md](docs/en/22-developer-api.md) §12.

### 4. Debugging

- **Logs**: the services and apps of `make run` and `make preview` all log under `~/.local/state/phone-sim/run/`: `shell.log`, a `phone-<service>.log` per service and an `<app ID>.log` per app (everything an app writes with `log.Print`).
- **State**: in another terminal, `build/usr/bin/phone-shell --dump` prints the running Shell's apps, processes, queues and settings.
- **Breakpoints**: apps are ordinary processes, `dlv attach $(pgrep -f phone-app-<name>)`; the Shell itself `dlv exec build/usr/bin/phone-shell`.
- **Replaying input**: write the keys as a script (the syntax of `shell/selftest.script`, the list of steps at the top of `shell/headless.go`), `build/usr/bin/phone-shell --script my.script`; add `--gui paint/target/release/phone-paint --pixel-dir out` for a picture at every `snap`.

### 5. Tests

```bash
make test                 # licence and constant checks, go vet, unit and end-to-end tests, telephonyd's C++ tests, SKU and A/B slot logic
make selftest             # the whole end-to-end suite (text UI), JUnit report in build/selftest-junit.xml
make selftest ONLY='视频|音乐'   # only the cases whose names match (a few cases need the state earlier cases leave)
make pixel-selftest       # the same cases drawn by the pixel renderer, three forms, one PNG per snap
make cts                  # compatibility tests: the selftest plus privilege checks, a signed report
make web-selftest         # the web view (phone-webview built in a container)
make mm-selftest          # telephonyd against a simulated ModemManager
```

Cases are written in `shell/selftest.script`: `== name` starts a case, with steps such as `key`, `type`, `wait`, `wait-re`, `gone`, `snap` and `at`; the boot-time selftest on the device runs the same file.

### 6. Device images (QEMU)

```bash
make yocto-build          # build the qemuarm64 image (phone-paint in the renderer slot); build directory ~/yocto/kario-work
make yocto-selftest       # boot-time selftest and compatibility tests in QEMU, then power off
make yocto-vnc            # boot into the pixel UI, used over VNC (127.0.0.1:5900)
make yocto-ota-test       # A/B system update test (26 boots)
make sku SKU=kario-t9-sd662-2g   # one SKU's firmware package
make yocto-build SRC=git  # build from a commit (HEAD by default, REV= names one) instead of the working tree, as releases are built; GIT=github fetches from GitHub
make gomods               # after changing go.mod / go.sum: regenerate the list from which the recipes fetch Go modules (needs the network and a Go not older than go.mod; make test reminds you, make yocto-build regenerates it first when stale)
```

By default the recipes' sources are the package `make yocto-src` makes from the working tree, so uncommitted changes are in the image too; bitbake downloads and verifies the Go modules and Rust crates from the lists, and `vendor/` is not used for image builds.

The OnePlus 6T image ([docs/en/39-oneplus-6t.md](docs/en/39-oneplus-6t.md)): `make yocto-build WORK=$HOME/yocto/fajita-work KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9`; its machine, kernel, firmware and Qualcomm glue are in the public kario-bsp, which kas fetches at the commit `yocto/kas/phone-fajita.yml` pins (changing both repositories together: [docs/en/38-contributing.md](docs/en/38-contributing.md) §11). That is a development image (root has no password, [docs/en/39-oneplus-6t.md](docs/en/39-oneplus-6t.md) §7); the user image a 6T release ships is `make product PRODUCT_DEV=1 VERSION=<version> WORK=$HOME/yocto/fajita-work KASFILE=yocto/kas/phone-fajita.yml SKU=oneplus-fajita-t9` (an engineering build: without `PRODUCT_DEV=1` `make product` refuses the keys the build directory made; root locked, the developer account `dev` alone, the same section). Neither carries the 6T's closed firmware: it is read from the phone's own partitions at start ([docs/en/39-oneplus-6t.md](docs/en/39-oneplus-6t.md) §10.1); whether an image may be passed on: the same document's §10.

The image has no GPLv3 components. The phone-gui image, for comparison: `make yocto-build KASEXTRA=yocto/kas/phone-gui.yml` (phone-gui is GPL-3.0-only and used only for testing). The product's releases, update keys and developer portal are in the private kario-internal, which keeps this repository next to it (`../kario`) and builds with the same configuration.

### 7. Contributing

Contributions are signed off under the DCO (`git commit -s`, `CONTRIBUTING.md`). A PR's CI picks checks and tests by what changed, and branch protection only requires `pr-ok`; after CI passes, an AI review report is there for reference; before you push, `python3 scripts/ci-plan.py --base origin/main` shows locally what will run ([docs/en/38-contributing.md](docs/en/38-contributing.md)). Maintainers publish with `make publish` (until the first release the repository stays one complete commit); releases: [docs/en/25-system-update.md](docs/en/25-system-update.md) and `release` in Actions ([docs/en/38-contributing.md](docs/en/38-contributing.md) §12).

### 8. How to help

What is still to do in the built-in apps (`apps/`), the examples (`examples/`) and the SDK's conveniences for apps is listed in [docs/en/48-app-todo.md](docs/en/48-app-todo.md): each entry says what is missing, why it matters to someone with a keypad phone, where to start in the code, how to test it and how big it is, and the ones good for a first contribution are marked. Before you start, say in the [issues](https://github.com/kario-os/kario/issues) which one you are taking; submitting is as in §7 above.

## Releases

Releases are on [GitHub's Releases page](https://github.com/kario-os/kario/releases), each with its notes: which phones, what works, what has not been tried, known issues, how to install. The x86-64 Linux package `kario-<version>-linux-amd64.tar.gz` is the platform for a development machine, with the `kario` command in its `usr/bin/`.

### Checking the files you downloaded

Download all of a release's files into one directory, and there:

```bash
sha256sum -c SHA256SUMS
```

Every file must say `OK`; with a `FAILED` or a missing file, do not use them: download them again.

Releases are signed: a release's `SHA256SUMS.sig` is the OpenSSH signature of `SHA256SUMS`, and the release key's public key is `allowed_signers` at the repository's root (since 2026-12-19; take it from the repository at the release's tag, not from a download elsewhere). The signature is checked before `sha256sum -c`:

```bash
ssh-keygen -Y verify -f allowed_signers -I release@kario-os -n file -s SHA256SUMS.sig < SHA256SUMS
```

It passes only when it exits with 0 and prints `Good "file" signature for release@kario-os`. How maintainers make and sign a release: [docs/en/38-contributing.md](docs/en/38-contributing.md) §12.

### Reporting problems

Report problems in the [issues](https://github.com/kario-os/kario/issues) with the "Bug report" template: the release (Settings › About phone › Version), where, the steps, what you expected, what happened. Logs: with the phone's developer account on and the trusted cable in, `kario device bugreport -o bug.zip` ([docs/en/27-usb-typec.md](docs/en/27-usb-typec.md) §4); look through it before you attach it. **Never post an IMEI, a serial number or a phone number.** Security problems are reported privately: see [SECURITY.md](SECURITY.md).

## What is in the repository

| Directory | Contents | Licence |
|------|------|------|
| root | the Shell (`shell/`), system services (`cmd/`), SDK (`sdk/`), protocols (`ui/`, `svc/`), system apps (`apps/`), telephonyd, compatibility tests (`cts/`) | Apache-2.0 (`LICENSE`) |
| `yocto/` | the Yocto layer `meta-phone` and the kas configuration | Apache-2.0 |
| `paint/` | the pixel renderer phone-paint (Rust), used on the device; design system in `docs/en/26-design-system.md` | Apache-2.0 |
| `gui/` | the pixel renderer phone-gui (Rust + Slint), for comparison with phone-paint | GPL-3.0-only (`gui/COPYING`) |
| `docs/` | documentation for developers and device makers; English in `docs/en/` | CC BY 4.0 |
