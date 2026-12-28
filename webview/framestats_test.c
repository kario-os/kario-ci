/*
 * framestats.h without WebKit (the Shell's TestWebFrameStats builds and runs
 * it), reading standard input:
 *   framestats_test stats        a line "from to t1 t2 ..." (microseconds) a
 *                                case: "n fps within p50 p95 worst" for each
 *   framestats_test burst        a line an event, as view.c takes them: "i T"
 *                                input, "f T C" a frame copied in C ("f T 0
 *                                h": handed over), "t T" the source that
 *                                ends a burst, "e" the view freed, "d" the
 *                                open burst's end: each line the view would
 *                                write (a burst's with a handed-over frame
 *                                followed by "way" and frame_way_text's),
 *                                and each end asked
 *   framestats_test gpu PROC PID what composes the pages of PID's children,
 *     [WAY]                      PROC being /proc's place; WAY: their
 *                                frames come by DMA-BUF, so (copied, handed
 *                                over)
 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "framestats.h"

static int64_t ts[FRAME_BURST_MAX * 2], gaps[FRAME_BURST_MAX * 2];
static struct frame_burst b;

static void stats(void) {
    static char line[1 << 17];
    while (fgets(line, sizeof line, stdin)) {
        char *p = line, *end;
        int64_t from = strtoll(p, &p, 10), to = strtoll(p, &p, 10);
        int n = 0;
        for (int64_t t = strtoll(p, &end, 10); end != p && n < FRAME_BURST_MAX * 2; t = strtoll(p, &end, 10))
            ts[n++] = t, p = end;
        struct frame_stats s = frame_stats_of(ts, n, from, to, gaps);
        printf("%d %.17g %.17g %lld %lld %lld\n", s.n, s.fps, s.within, (long long)s.p50, (long long)s.p95,
               (long long)s.worst);
    }
}

static void write_burst(void) {
    char text[1024], way[64];
    if (frame_burst_text(&b, text, sizeof text)) {
        printf("%s\n", text);
        if (b.handed) {
            frame_way_text(&b, way, sizeof way);
            printf("way %s\n", way);
        }
    }
    frame_burst_reset(&b);
}

static void burst(void) {
    char line[256];
    while (fgets(line, sizeof line, stdin)) {
        long long t = 0, c = 0;
        char h = 0;
        switch (line[0]) {
        case 'i':
            sscanf(line + 1, "%lld", &t);
            if (frame_burst_input(&b, t)) {
                write_burst();
                frame_burst_input(&b, t);
            }
            break;
        case 'f':
            sscanf(line + 1, "%lld %lld %c", &t, &c, &h);
            if (frame_burst_frame(&b, t, c, h == 'h'))
                write_burst();
            break;
        case 't':
            sscanf(line + 1, "%lld", &t);
            if (frame_burst_due(&b, t))
                write_burst();
            break;
        case 'e':
            write_burst();
            break;
        case 'd':
            if (b.open)
                printf("end %lld\n", (long long)frame_burst_deadline(&b));
            else
                printf("none\n");
            break;
        }
    }
}

int main(int argc, char **argv) {
    if (argc == 2 && !strcmp(argv[1], "stats"))
        stats();
    else if (argc == 2 && !strcmp(argv[1], "burst"))
        burst();
    else if ((argc == 4 || argc == 5) && !strcmp(argv[1], "gpu")) {
        char out[2048];
        frame_gpu_text(out, sizeof out, argv[2], atoi(argv[3]), argc == 5 ? argv[4] : NULL);
        printf("%s\n", out);
    } else {
        fprintf(stderr, "usage: framestats_test stats | burst | gpu PROC PID [WAY]\n");
        return 2;
    }
    return 0;
}
