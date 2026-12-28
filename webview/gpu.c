#define _GNU_SOURCE
#include "gpu.h"

#include <EGL/egl.h>
#include <EGL/eglext.h>
#include <GLES2/gl2.h>
#include <GLES2/gl2ext.h>
#include <drm_fourcc.h>
#include <errno.h>
#include <fcntl.h>
#include <gbm.h>
#include <linux/dma-buf.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <unistd.h>
#include <wayland-server.h>
#include <wpe/fdo.h>
#include <wpe/wpebackend-fdo-version.h>
#include <xf86drm.h>

#include "view.h"

/* WPEBackend-fdo 1.16 keeps a pool entry's buffer resource as its first
 * field (src/dmabuf-pool-entry-private.h) and says nothing when the web
 * process destroys the buffer: it never calls destroy_entry, and releasing
 * an entry after that sends to a resource that is gone. So the buffers are
 * watched through that field, which only that version is known to have. */
#if WPE_FDO_MAJOR_VERSION == 1 && WPE_FDO_MINOR_VERSION == 16
#define POOL_KNOWN 1
#endif

static struct {
    gboolean on, mapped;
    int fd;
    struct gbm_device *gbm;
    char text[256], unmapped[256];
} gpu = {.fd = -1};

gboolean gpu_on(void) { return gpu.on; }

const char *gpu_text(void) { return gpu.text; }

gboolean gpu_mapped(const char **why) {
    if (why)
        *why = gpu.unmapped;
    return gpu.mapped;
}

static gboolean has_ext(const char *list, const char *name) {
    size_t n = strlen(name);
    for (const char *p = list; p && (p = strstr(p, name)); p += n)
        if ((p == list || p[-1] == ' ') && (p[n] == ' ' || p[n] == 0))
            return TRUE;
    return FALSE;
}

static gboolean fail(char *why, size_t len, const char *fmt, ...) __attribute__((format(printf, 3, 4)));

static gboolean fail(char *why, size_t len, const char *fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    vsnprintf(why, len, fmt, ap);
    va_end(ap);
    return FALSE;
}

static uint32_t rgb_at(const uint8_t *p) { return (uint32_t)p[2] << 16 | (uint32_t)p[1] << 8 | p[0]; }

static uint64_t bo_modifier(struct gbm_bo *bo) {
    uint64_t m = gbm_bo_get_modifier(bo);
    return m == DRM_FORMAT_MOD_INVALID ? DRM_FORMAT_MOD_LINEAR : m;
}

/* bo, whose DMA-BUF fd is, imported again to be mapped. A driver that
 * keeps the GPU's copy of a buffer apart from the memory a map shows
 * (virgl: the host's texture, Mesa 26) never reads back a buffer it made,
 * which it takes to be written by the CPU alone, and reads back an
 * imported one at every map. Elsewhere (freedreno) the import is the same
 * buffer. */
static struct gbm_bo *reader_of(struct gbm_bo *bo, int fd) {
    struct gbm_import_fd_modifier_data d = {
        .width = gbm_bo_get_width(bo),
        .height = gbm_bo_get_height(bo),
        .format = GBM_FORMAT_XRGB8888,
        .num_fds = 1,
        .fds = {fd},
        .strides = {(int)gbm_bo_get_stride(bo)},
        .offsets = {(int)gbm_bo_get_offset(bo, 0)},
        .modifier = bo_modifier(bo),
    };
    return gbm_bo_import(gpu.gbm, GBM_BO_IMPORT_FD_MODIFIER, &d, GBM_BO_USE_RENDERING);
}

/* The render node of the device Mesa renders on for the display, NULL for
 * its software rasterizer. */
static const char *render_node(EGLDisplay dpy, const char *client) {
    PFNEGLQUERYDISPLAYATTRIBEXTPROC display_attrib = (void *)eglGetProcAddress("eglQueryDisplayAttribEXT");
    PFNEGLQUERYDEVICESTRINGEXTPROC device_string = (void *)eglGetProcAddress("eglQueryDeviceStringEXT");
    EGLAttrib dev = 0;
    if (!has_ext(client, "EGL_EXT_device_query") || !display_attrib || !device_string ||
        !display_attrib(dpy, EGL_DEVICE_EXT, &dev) || !dev)
        return NULL;
    if (!has_ext(device_string((EGLDeviceEXT)dev, EGL_EXTENSIONS), "EGL_EXT_device_drm_render_node"))
        return NULL;
    return device_string((EGLDeviceEXT)dev, EGL_DRM_RENDER_NODE_FILE_EXT);
}

/* Draws into bo as a web process draws a frame into a pool buffer
 * (WPEBackend-fdo's egl-client-dmabuf-pool.cpp: a renderbuffer of an
 * EGLImage of the DMA-BUF, imported with its modifier), GL's lower half
 * red and its upper blue. */
static gboolean draw_test(EGLDisplay dpy, const char *ext, struct gbm_bo *bo, int w, int h, char *why, size_t len) {
    PFNEGLCREATEIMAGEKHRPROC create_image = (void *)eglGetProcAddress("eglCreateImageKHR");
    PFNEGLDESTROYIMAGEKHRPROC destroy_image = (void *)eglGetProcAddress("eglDestroyImageKHR");
    PFNGLEGLIMAGETARGETRENDERBUFFERSTORAGEOESPROC image_storage =
        (void *)eglGetProcAddress("glEGLImageTargetRenderbufferStorageOES");
    if (!create_image || !destroy_image || !image_storage)
        return fail(why, len, "EGL or GLES lacks EGLImages");
    int fd = gbm_bo_get_fd(bo);
    if (fd < 0)
        return fail(why, len, "GBM exports no DMA-BUF (%s)", strerror(errno));
    uint64_t mod = bo_modifier(bo);
    EGLint attrs[] = {EGL_WIDTH, w, EGL_HEIGHT, h, EGL_LINUX_DRM_FOURCC_EXT, DRM_FORMAT_XRGB8888,
                      EGL_DMA_BUF_PLANE0_FD_EXT, fd, EGL_DMA_BUF_PLANE0_OFFSET_EXT, (EGLint)gbm_bo_get_offset(bo, 0),
                      EGL_DMA_BUF_PLANE0_PITCH_EXT, (EGLint)gbm_bo_get_stride(bo),
                      EGL_DMA_BUF_PLANE0_MODIFIER_LO_EXT, (EGLint)(mod & 0xffffffff),
                      EGL_DMA_BUF_PLANE0_MODIFIER_HI_EXT, (EGLint)(mod >> 32), EGL_NONE};
    EGLImageKHR img = create_image(dpy, EGL_NO_CONTEXT, EGL_LINUX_DMA_BUF_EXT, NULL, attrs);
    close(fd);
    if (img == EGL_NO_IMAGE_KHR)
        return fail(why, len, "no EGLImage of a DMA-BUF (EGL error 0x%x)", eglGetError());
    EGLConfig cfg = EGL_NO_CONFIG_KHR;
    EGLint n = 0;
    if (!has_ext(ext, "EGL_KHR_no_config_context")) {
        const EGLint want[] = {EGL_SURFACE_TYPE, EGL_PBUFFER_BIT, EGL_RENDERABLE_TYPE, EGL_OPENGL_ES2_BIT, EGL_NONE};
        eglChooseConfig(dpy, want, &cfg, 1, &n);
    }
    const EGLint version[] = {EGL_CONTEXT_CLIENT_VERSION, 2, EGL_NONE};
    eglBindAPI(EGL_OPENGL_ES_API);
    EGLContext ctx = eglCreateContext(dpy, cfg, EGL_NO_CONTEXT, version);
    gboolean ok = FALSE;
    if (ctx == EGL_NO_CONTEXT || !eglMakeCurrent(dpy, EGL_NO_SURFACE, EGL_NO_SURFACE, ctx)) {
        fail(why, len, "no GLES context without a surface (EGL error 0x%x)", eglGetError());
    } else {
        GLuint rb, fb;
        glGenRenderbuffers(1, &rb);
        glBindRenderbuffer(GL_RENDERBUFFER, rb);
        image_storage(GL_RENDERBUFFER, img);
        glGenFramebuffers(1, &fb);
        glBindFramebuffer(GL_FRAMEBUFFER, fb);
        glFramebufferRenderbuffer(GL_FRAMEBUFFER, GL_COLOR_ATTACHMENT0, GL_RENDERBUFFER, rb);
        GLenum status = glCheckFramebufferStatus(GL_FRAMEBUFFER);
        if (status != GL_FRAMEBUFFER_COMPLETE) {
            fail(why, len, "a frame buffer of a DMA-BUF is not complete (0x%x)", status);
        } else {
            glViewport(0, 0, w, h);
            glEnable(GL_SCISSOR_TEST);
            glScissor(0, 0, w, h / 2);
            glClearColor(1, 0, 0, 1);
            glClear(GL_COLOR_BUFFER_BIT);
            glScissor(0, h / 2, w, h - h / 2);
            glClearColor(0, 0, 1, 1);
            glClear(GL_COLOR_BUFFER_BIT);
            glFinish();
            ok = glGetError() == GL_NO_ERROR || fail(why, len, "GLES failed drawing into a DMA-BUF");
        }
        glBindFramebuffer(GL_FRAMEBUFFER, 0);
        glDeleteFramebuffers(1, &fb);
        glDeleteRenderbuffers(1, &rb);
        eglMakeCurrent(dpy, EGL_NO_SURFACE, EGL_NO_SURFACE, EGL_NO_CONTEXT);
    }
    if (ctx != EGL_NO_CONTEXT)
        eglDestroyContext(dpy, ctx);
    destroy_image(dpy, img);
    return ok;
}

/* Whether the CPU sees bo's frame, GL's lower half red and its upper blue,
 * in a mapping of its DMA-BUF fd as a renderer maps a buffer handed over
 * (gpu_mapped); why says what it saw where not. */
static gboolean cpu_sees(struct gbm_bo *bo, int fd, int h, char *why, size_t len) {
    off_t size = lseek(fd, 0, SEEK_END);
    if (size <= 0)
        return fail(why, len, "a DMA-BUF tells no size (%s)", strerror(errno));
    uint8_t *p = mmap(NULL, (size_t)size, PROT_READ, MAP_SHARED, fd, 0);
    if (p == MAP_FAILED)
        return fail(why, len, "the CPU maps no DMA-BUF (%s)", strerror(errno));
    struct dma_buf_sync sync = {DMA_BUF_SYNC_START | DMA_BUF_SYNC_READ};
    gboolean ok;
    if (ioctl(fd, DMA_BUF_IOCTL_SYNC, &sync) < 0) {
        ok = fail(why, len, "DMA_BUF_IOCTL_SYNC refused (%s)", strerror(errno));
    } else {
        const uint8_t *first = p + gbm_bo_get_offset(bo, 0);
        uint32_t top = rgb_at(first), bottom = rgb_at(first + (size_t)(h - 1) * gbm_bo_get_stride(bo));
        sync.flags = DMA_BUF_SYNC_END | DMA_BUF_SYNC_READ;
        ioctl(fd, DMA_BUF_IOCTL_SYNC, &sync);
        ok = (top == 0xff0000 && bottom == 0x0000ff) ||
             fail(why, len, "a CPU mapping of a buffer shows #%06x and #%06x, not the red and blue the GPU drew", top,
                  bottom);
    }
    munmap(p, (size_t)size);
    return ok;
}

/* A test frame drawn into a buffer of ours as WebKit draws into a pool
 * buffer, then read back as views read theirs: the GPU's pixels reach the
 * CPU, and GL's lowest row is the buffer's first. WebKit paints pool
 * buffers mirrored, so that their first row is the page's top only then.
 * Before GBM reads it (which on virgl brings the host's pixels into the
 * buffer's memory), a plain mapping is read: gpu_mapped. */
static gboolean test_frame(EGLDisplay dpy, const char *ext, char *why, size_t len) {
    enum { W = 64, H = 32 };
    struct gbm_bo *bo = gbm_bo_create(gpu.gbm, W, H, GBM_FORMAT_XRGB8888, GBM_BO_USE_RENDERING | GBM_BO_USE_LINEAR);
    if (!bo)
        return fail(why, len, "GBM makes no %dx%d XR24 linear buffer (%s)", W, H, strerror(errno));
    int fd = gbm_bo_get_fd(bo);
    struct gbm_bo *rd = fd >= 0 ? reader_of(bo, fd) : NULL;
    gboolean ok = rd ? draw_test(dpy, ext, bo, W, H, why, len)
                     : fail(why, len, "GBM imports no buffer of its own (%s)", strerror(errno));
    if (ok)
        gpu.mapped = cpu_sees(bo, fd, H, gpu.unmapped, sizeof gpu.unmapped);
    if (fd >= 0)
        close(fd);
    if (ok) {
        uint32_t stride = 0;
        void *map = NULL;
        const uint8_t *px = gbm_bo_map(rd, 0, 0, W, H, GBM_BO_TRANSFER_READ, &stride, &map);
        if (!px) {
            ok = fail(why, len, "GBM maps no buffer for reading (%s)", strerror(errno));
        } else {
            uint32_t first = rgb_at(px), last = rgb_at(px + (size_t)(H - 1) * stride);
            gbm_bo_unmap(rd, map);
            if (first == 0x0000ff && last == 0xff0000)
                ok = fail(why, len, "a test frame read back upside down, as pages would be");
            else if (first != 0xff0000 || last != 0x0000ff)
                ok = fail(why, len, "a test frame read back as #%06x and #%06x, not red and blue", first, last);
        }
    }
    if (rd)
        gbm_bo_destroy(rd);
    gbm_bo_destroy(bo);
    return ok;
}

#ifdef POOL_KNOWN
static gboolean start_on(EGLDisplay dpy, const char *client, char *why, size_t len) {
    PFNEGLGETDISPLAYDRIVERNAMEPROC driver_name = (void *)eglGetProcAddress("eglGetDisplayDriverName");
    const char *driver = driver_name ? driver_name(dpy) : NULL;
    const char *found = render_node(dpy, client);
    if (!found)
        return fail(why, len, "Mesa renders on no GPU here (%s)", driver ? driver : "its software rasterizer");
    char node[64];
    snprintf(node, sizeof node, "%s", found);
    const char *ext = eglQueryString(dpy, EGL_EXTENSIONS);
    if (!has_ext(ext, "EGL_EXT_image_dma_buf_import") || !has_ext(ext, "EGL_EXT_image_dma_buf_import_modifiers"))
        return fail(why, len, "%s on %s imports no DMA-BUF with modifiers", driver ? driver : "Mesa", node);
    gpu.fd = open(node, O_RDWR | O_CLOEXEC);
    if (gpu.fd < 0)
        return fail(why, len, "%s: %s", node, strerror(errno));
    gpu.gbm = gbm_create_device(gpu.fd);
    if (!gpu.gbm)
        return fail(why, len, "GBM does not start on %s", node);
    if (!test_frame(dpy, ext, why, len))
        return FALSE;
    drmVersionPtr v = drmGetVersion(gpu.fd);
    snprintf(gpu.text, sizeof gpu.text, "%s on %s, frames by DMA-BUF (XR24, linear)", v ? v->name : "?", node);
    drmFreeVersion(v);
    return TRUE;
}
#endif

gboolean gpu_start(char *why, size_t len) {
#ifndef POOL_KNOWN
    return fail(why, len, "WPEBackend-fdo %d.%d's DMA-BUF pool is not known (1.16's is)", WPE_FDO_MAJOR_VERSION,
                WPE_FDO_MINOR_VERSION);
#else
    const char *client = eglQueryString(EGL_NO_DISPLAY, EGL_EXTENSIONS);
    PFNEGLGETPLATFORMDISPLAYEXTPROC get_display = (void *)eglGetProcAddress("eglGetPlatformDisplayEXT");
    if (!client || !has_ext(client, "EGL_MESA_platform_surfaceless") || !get_display)
        return fail(why, len, "EGL has no surfaceless platform");
    EGLDisplay dpy = get_display(EGL_PLATFORM_SURFACELESS_MESA, EGL_DEFAULT_DISPLAY, NULL);
    if (dpy == EGL_NO_DISPLAY || !eglInitialize(dpy, NULL, NULL))
        return fail(why, len, "EGL starts no surfaceless display (EGL error 0x%x)", eglGetError());
    gpu.on = start_on(dpy, client, why, len);
    eglTerminate(dpy);
    eglReleaseThread();
    if (!gpu.on) {
        if (gpu.gbm)
            gbm_device_destroy(gpu.gbm);
        if (gpu.fd >= 0)
            close(gpu.fd);
        gpu.gbm = NULL, gpu.fd = -1;
    }
    return gpu.on;
#endif
}

static struct wl_resource *entry_resource(struct wpe_dmabuf_pool_entry *e) { return *(struct wl_resource **)e; }

static void buf_free(struct gpu_buf *b) {
    if (b->watch)
        g_source_remove(b->watch);
    if (b->view)
        g_ptr_array_remove_fast(b->view->bufs, b);
    wpe_dmabuf_pool_entry_destroy(b->entry);
    close(b->fd);
    gbm_bo_destroy(b->read);
    gbm_bo_destroy(b->bo);
    g_free(b);
}

static gboolean buf_free_later(gpointer data) {
    buf_free(data);
    return G_SOURCE_REMOVE;
}

/* The web process destroyed the buffer. WPEBackend-fdo's destructor clears
 * the entry's resource after the listeners, so the entry goes later. */
static void buf_gone(struct wl_listener *l, void *data) {
    (void)data;
    struct gpu_buf *b = wl_container_of(l, b, gone);
    if (b->watch)
        g_source_remove(b->watch);
    if (b->view) {
        view_buf_gone(b->view, b);
        g_ptr_array_remove_fast(b->view->bufs, b);
    }
    b->watch = 0, b->view = NULL;
    g_idle_add(buf_free_later, b);
}

gboolean gpu_buf_alive(struct gpu_buf *b) {
    struct wl_resource *r = entry_resource(b->entry);
    if (r && !b->watched) {
        b->gone.notify = buf_gone;
        wl_resource_add_destroy_listener(r, &b->gone);
        b->watched = TRUE;
    }
    return r != NULL;
}

/* WPEBackend-fdo made the buffer's resource once the entry was made, or
 * failed to and posted the web process an error: then it is gone. */
static gboolean buf_watch(gpointer data) {
    struct gpu_buf *b = data;
    b->watch = 0;
    if (!gpu_buf_alive(b))
        buf_free(b);
    return G_SOURCE_REMOVE;
}

struct wpe_dmabuf_pool_entry *gpu_buf_new(struct view *v, int w, int h) {
    struct gbm_bo *bo = gbm_bo_create(gpu.gbm, w, h, GBM_FORMAT_XRGB8888, GBM_BO_USE_RENDERING | GBM_BO_USE_LINEAR);
    int fd = bo ? gbm_bo_get_fd(bo) : -1;
    struct gbm_bo *rd = fd >= 0 ? reader_of(bo, fd) : NULL;
    if (!rd) {
        fprintf(stderr, "phone-webview: view %d: no %dx%d buffer on the GPU (%s): its web process loses its connection\n",
                v->id, w, h, strerror(errno));
        if (fd >= 0)
            close(fd);
        if (bo)
            gbm_bo_destroy(bo);
        return NULL;
    }
    struct wpe_dmabuf_pool_entry_init init = {.width = w, .height = h, .format = GBM_FORMAT_XRGB8888, .num_planes = 1};
    init.fds[0] = fd;
    init.strides[0] = gbm_bo_get_stride(bo);
    init.offsets[0] = gbm_bo_get_offset(bo, 0);
    init.modifiers[0] = bo_modifier(bo);
    struct gpu_buf *b = g_new0(struct gpu_buf, 1);
    b->entry = wpe_dmabuf_pool_entry_create(&init);
    b->bo = bo, b->read = rd, b->fd = fd, b->w = w, b->h = h, b->view = v;
    b->stride = init.strides[0], b->offset = init.offsets[0], b->modifier = init.modifiers[0];
    off_t size = lseek(fd, 0, SEEK_END);
    b->size = size > 0 ? (uint64_t)size : 0;
    wpe_dmabuf_pool_entry_set_user_data(b->entry, b);
    g_ptr_array_add(v->bufs, b);
    b->watch = g_idle_add_full(G_PRIORITY_HIGH, buf_watch, b, NULL);
    return b->entry;
}

struct gpu_buf *gpu_buf_of(struct wpe_dmabuf_pool_entry *e) { return wpe_dmabuf_pool_entry_get_user_data(e); }

const uint8_t *gpu_buf_map(struct gpu_buf *b, uint32_t *stride, void **map, char *why, size_t len) {
    *map = NULL;
    const uint8_t *px = gbm_bo_map(b->read, 0, 0, b->w, b->h, GBM_BO_TRANSFER_READ, stride, map);
    if (!px)
        fail(why, len, "GBM maps no %dx%d buffer for reading (%s)", b->w, b->h, strerror(errno));
    return px;
}

void gpu_buf_unmap(struct gpu_buf *b, void *map) { gbm_bo_unmap(b->read, map); }

void gpu_view_closed(struct view *v) {
    for (guint i = 0; i < v->bufs->len; i++)
        ((struct gpu_buf *)g_ptr_array_index(v->bufs, i))->view = NULL;
    g_ptr_array_free(v->bufs, TRUE);
    v->bufs = NULL;
}

/* WPEBackend-fdo 1.16's wpe_view_backend_dmabuf_pool_fdo_destroy destroys
 * the view backend, then deletes the pool, whose destructor destroys the
 * backend again: the process dies at the first view that closes. Its
 * exportable's destroy is that delete alone, of a struct the same as the
 * pool's (src/view-backend-private.h: both a wpe_view_backend_private and
 * nothing more). */
void gpu_pool_destroy(void *pool) {
#ifdef POOL_KNOWN
    wpe_view_backend_exportable_fdo_destroy(pool);
#else
    wpe_view_backend_dmabuf_pool_fdo_destroy(pool);
#endif
}
