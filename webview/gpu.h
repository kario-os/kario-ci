/* The GPU path (14-tui-route-and-app-framework.md §5, 42-gpu-rendering.md
 * §11): WebKit's web processes compose with GLES on the GPU into buffers
 * this process makes on the render node, WPEBackend-fdo's DMA-BUF pool,
 * and each frame is copied out of its buffer into the view's surface.
 * gpu_start decides once, before WPEBackend-fdo starts, whether that works
 * in this process's sandbox, which is the web processes' too; where it
 * does not, frames come through shared memory as without the GPU. */
#pragma once

#include <glib.h>
#include <stdint.h>
#include <wpe/unstable/fdo-dmabuf.h>

struct view;
struct gpu_buf;

/* Whether the GPU path works here: a render node Mesa renders on (not its
 * software rasterizer), importing DMA-BUFs with modifiers, and a test
 * frame drawn with GLES into a buffer of this process's read back as
 * drawn. FALSE with why otherwise. */
gboolean gpu_start(char *why, size_t len);
/* gpu_start said yes. */
gboolean gpu_on(void);
/* The GPU and the frames' way, for the log: "virtio_gpu on
 * /dev/dri/renderD128, frames by DMA-BUF (XR24, linear)". */
const char *gpu_text(void);

/* A buffer of w x h for v's web process, its pool entry for
 * WPEBackend-fdo; NULL (logged) when the GPU makes none. The buffer lives
 * until the web process lets go of it (a resize, its end), whatever the
 * view does. */
struct wpe_dmabuf_pool_entry *gpu_buf_new(struct view *v, int w, int h);
/* The buffer of an entry gpu_buf_new made, and its size. */
struct gpu_buf *gpu_buf_of(struct wpe_dmabuf_pool_entry *e);
void gpu_buf_size(struct gpu_buf *b, int *w, int *h);
/* The web process still has the buffer: its release may go to it. */
gboolean gpu_buf_alive(struct gpu_buf *b);
/* The buffer's rows for reading, the top one first, once the GPU has drawn
 * the frame (GBM waits for it, and on virgl brings the host's pixels
 * back); NULL with why when it cannot be read. gpu_buf_unmap after. */
const uint8_t *gpu_buf_map(struct gpu_buf *b, uint32_t *stride, void **map, char *why, size_t len);
void gpu_buf_unmap(struct gpu_buf *b, void *map);
/* The view closes: its buffers are its no longer, each freed as the web
 * process lets go of it. */
void gpu_view_closed(struct view *v);
/* Destroys a view's pool and its view backend (WebKit's destroy notify of
 * the backend). */
void gpu_pool_destroy(void *pool);
