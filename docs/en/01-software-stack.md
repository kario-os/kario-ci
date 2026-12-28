> English translation of [the Chinese original](../01-software-stack.md). The Chinese text is authoritative; keep both in sync.

# Software stack

56-product-strategy.md (internal document) · [05-implementation.md](05-implementation.md) · [06-gui-architecture.md](06-gui-architecture.md) · [09-ui-feasibility-review.md](09-ui-feasibility-review.md)

## Layers

```
┌────────────────────────────────────────────────────────────────────┐
│  Apps (separate processes) ── phone.Ui semantic tree + action list │
├────────────────────────────────────────────────────────────────────┤
│  Shell: focus · keys · menu · soft keys · back stack · tasks       │
│    phone-paint (Rust, pixels) · text renderer (Go)                 │
├──────────────────────────────┬─────────────────────────────────────┤
│  phone-displayd              │  Media services (on demand)         │
│  picks the refresh rate (Go) │  images / video / PDF / camera      │
├──────────────────────────────┴─────────────────────────────────────┤
│  telephonyd (C++23)  →  JSON lines (Unix socket)                   │
├────────────────────────────────────────────────────────────────────┤
│  telephonyd backends (per chip) · phone-audiod (ALSA)              │
├────────────────────────────────────────────────────────────────────┤
│  Kernel: baseband panel evdev codec GPU V4L2 …                     │
└────────────────────────────────────────────────────────────────────┘
```

## Shell and apps

Apps only describe their content and the actions of each element; key mapping, the options menu, soft keys and Back are handled centrally by the Shell, so every app can be operated completely with keys. Grammar and node table: [10-keyboard-interaction-model.md](10-keyboard-interaction-model.md).

## TUI

The Shell (Go + Bubble Tea) is a general-purpose `phone.Ui` text renderer: lists, soft keys, overlays (full-screen incoming call), with images degraded to `[图]` (image); it is used for SSH / serial console / debugging. The same logic drives the pixel renderer through the frame protocol ([06](06-gui-architecture.md)).

The TUI is not run directly on DRM: the Linux console cannot display Chinese, and Notcurses has no DRM backend ([09](09-ui-feasibility-review.md) §3.2).

## GUI

phone-paint (in-house, Rust, Apache-2.0) draws the frames of `phone.Ui` (the renderer protocol `phone.frame/1`, [23](23-renderer-protocol.md)), by default on the CPU; GPU composition and GPU rasterization are optional ([42](42-gpu-rendering.md)), GPU composition has come up on the OnePlus 6T's Adreno 630 ([42](42-gpu-rendering.md) §10), and every board's default is still the CPU; phone-gui (Slint, GPL-3.0-only), kept for comparison, is not in the device image. **phone-displayd** (Go, `programs/displayd`) manages the refresh rate centrally ([08-display-adaptive-refresh.md](08-display-adaptive-refresh.md); 60Hz baseline, 120Hz optional): on a panel with one refresh rate it switches nothing, and switching between 60 and 120Hz has only been tried on the simulated panel, **not tried on a phone**. The Shell and Kario's own system services talk JSON lines over Unix sockets (the `wire` package); there is no D-Bus `phone.*` interface, and D-Bus is used only to reach outside services such as iwd, BlueZ and ModemManager.

## Media services

Separate processes, started on demand and destroyed after use (adopted from the new draft). They produce the picture for `image` / `media` nodes: today media frames reach the renderer through shared memory ([23](23-renderer-protocol.md) §4.2); passing video and camera straight through to DRM hardware planes to save power, falling back to GPU composition when there are not enough planes, is an idea, **not implemented**. The camera's picture comes from phone-camerad (C++, libcamera).
