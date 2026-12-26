/*
 * bounds.h without WebKit (the Shell's TestWebViewBounds builds and runs it):
 *   bounds_test              checks the edges
 *   bounds_test W H SCALE    exits 0 if phone-webview opens such a view, 1 if not
 */
#include <stdio.h>
#include <stdlib.h>

#include "bounds.h"

static const struct {
    int w, h;
    double scale;
    int ok;
} cases[] = {
    {1026, 1892, 4.5, 1}, /* the OnePlus 6T's body */
    {456, 512, 2, 1},
    {VIEW_SIDE_MIN, VIEW_SIDE_MIN, VIEW_SCALE_MIN, 1},
    {VIEW_SIDE_MAX, VIEW_SIDE_MAX, VIEW_SCALE_MAX, 1},
    {VIEW_SIDE_MIN - 1, 512, 2, 0},
    {456, VIEW_SIDE_MAX + 1, 2, 0},
    {456, 512, VIEW_SCALE_MAX + 0.01, 0},
    {456, 512, 0.5, 0},
    {0, 0, 0, 0},
    {-456, 512, 2, 0},
    {456, 512, -2, 0},
    {100000, 100000, 2, 0},
};

int main(int argc, char **argv) {
    if (argc == 4)
        return view_size_ok(atoi(argv[1]), atoi(argv[2]), atof(argv[3])) ? 0 : 1;
    int bad = 0;
    for (size_t i = 0; i < sizeof cases / sizeof cases[0]; i++)
        if (view_size_ok(cases[i].w, cases[i].h, cases[i].scale) != cases[i].ok) {
            fprintf(stderr, "bounds_test: %dx%d at %g: want %s\n", cases[i].w, cases[i].h, cases[i].scale,
                    cases[i].ok ? "opened" : "refused");
            bad = 1;
        }
    return bad;
}
