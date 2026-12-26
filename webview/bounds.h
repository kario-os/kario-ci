/* The views phone-webview opens: the body the Shell lays a page out in
 * (shell/webview.go webSize) on any SKU's panel, up to VIEW_SIDE_MAX pixels
 * a side (tools/sku.py PANEL_MAX), at any scale the Shell gives a page (1
 * to 8 of those pixels a CSS pixel, shell/webview.go webPageScale). The
 * Shell's webSide and webScale constants are the same values; its
 * TestWebViewBounds compares them and runs bounds_test.c on every SKU's
 * view. */
#pragma once

#define VIEW_SIDE_MIN 64
#define VIEW_SIDE_MAX 4096
#define VIEW_SCALE_MIN 1
#define VIEW_SCALE_MAX 8

static inline int view_size_ok(int w, int h, double scale) {
    return w >= VIEW_SIDE_MIN && h >= VIEW_SIDE_MIN && w <= VIEW_SIDE_MAX && h <= VIEW_SIDE_MAX &&
           scale >= VIEW_SCALE_MIN && scale <= VIEW_SCALE_MAX;
}
