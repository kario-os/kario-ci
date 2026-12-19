# A DMA-BUF pool target lets its buffers go when it is destroyed, not only
# when deinitialized, and tells the compositor at once: phone-webview's GPU
# path (webview/gpu.c) frees a closed page's buffers only then
# (42-gpu-rendering.md §4.9). The GPU test's guest takes the same patch
# (webview/gpu.Containerfile).
FILESEXTRAPATHS:prepend := "${THISDIR}/files:"
SRC_URI += "file://0001-dmabuf-pool-let-a-target-s-buffers-go-when-it-is-destroyed.patch"
