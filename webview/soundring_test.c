/*
 * soundring.h without GStreamer (the Shell's TestWebSoundRing builds it
 * and checks it against audio/ring.go). fd 3 is a socket to the test,
 * which plays phone-webview; each line of standard input is a command,
 * each answered with a line:
 *   ask                     asks for a ring and maps it as kariosink does: "ring CAP" or "refused WHY"
 *   write N FIRST [AHEAD]   writes N samples FIRST, FIRST+1, ... into it, at most AHEAD
 *                           frames waiting (default: its capacity): how many it took
 *   delay                   frames written less frames read
 *   drop                    takes back what waits as kariosink's reset does: the delay after it
 *   finish                  the producer has finished: "ok"
 *   close                   gives it back: unmapped, "close" sent: "ok"
 *   give CAP                makes a ring of CAP frames as phone-audiod does, sends it as
 *                           phone-webview does ("ring" and the memfd) and reads it: "ok"
 *   read N                  reads up to N samples of that ring: the count, then each sample
 *   finished                whether that ring's producer has finished: 1 or 0
 *   pair DIR                listens on the sound socket in DIR, connects to it and passes a
 *                           message: "ok", or what failed
 */
#define _GNU_SOURCE
#include <stdlib.h>

#include "soundring.h"

static struct sound_ring writer, reader;

static void pair(const char *dir) {
    int l = sound_listen(dir);
    if (l < 0) {
        printf("listen: %s\n", strerror(errno));
        return;
    }
    int c = sound_connect(dir), a = c < 0 ? -1 : accept4(l, NULL, NULL, SOCK_CLOEXEC);
    char buf[16];
    int fd = -1;
    if (c < 0)
        printf("connect: %s\n", strerror(errno));
    else if (a < 0)
        printf("accept: %s\n", strerror(errno));
    else if (sound_send(c, "open", -1) < 0 || sound_recv(a, buf, sizeof buf, &fd, 1000) != 4 || strcmp(buf, "open") || fd >= 0)
        printf("the message did not pass\n");
    else
        printf("ok\n");
    if (c >= 0)
        close(c);
    if (a >= 0)
        close(a);
    close(l);
}

int main(void) {
    setvbuf(stdout, NULL, _IOLBF, 0);
    char line[4096];
    static int16_t samples[1 << 20];
    while (fgets(line, sizeof line, stdin)) {
        char cmd[16] = "", arg[4000] = "";
        long long n = 0, first = 0, ahead = -1;
        sscanf(line, "%15s %3999s", cmd, arg);
        sscanf(line, "%*s %lld %lld %lld", &n, &first, &ahead);
        if (n < 0 || n > (long long)(sizeof samples / sizeof samples[0]))
            n = 0;
        if (!strcmp(cmd, "ask")) {
            const char *why = "";
            if (sound_ring_ask(3, &writer, 5000, &why) == 0)
                printf("ring %llu\n", (unsigned long long)writer.cap);
            else
                printf("refused %s\n", why);
        } else if (!strcmp(cmd, "write")) {
            for (long long i = 0; i < n; i++)
                samples[i] = (int16_t)(first + i);
            printf("%llu\n", (unsigned long long)sound_ring_write(&writer, samples, (uint64_t)n,
                                                                    ahead < 0 ? writer.cap : (uint64_t)ahead));
        } else if (!strcmp(cmd, "delay")) {
            printf("%llu\n", (unsigned long long)sound_ring_delay(&writer));
        } else if (!strcmp(cmd, "drop")) {
            sound_ring_drop(&writer);
            printf("%llu\n", (unsigned long long)sound_ring_delay(&writer));
        } else if (!strcmp(cmd, "finish")) {
            sound_ring_finish(&writer);
            printf("ok\n");
        } else if (!strcmp(cmd, "close")) {
            sound_ring_unmap(&writer);
            printf(sound_send(3, "close", -1) == 0 ? "ok\n" : "close not sent\n");
        } else if (!strcmp(cmd, "give")) {
            const char *why = "";
            int fd = sound_ring_new("phone-audio-test", (uint32_t)n);
            if (fd < 0)
                printf("no ring: %s\n", strerror(errno));
            else if (sound_ring_map(&reader, fd, &why) < 0)
                printf("not mapped: %s\n", why);
            else
                printf(sound_send(3, "ring", fd) == 0 ? "ok\n" : "not sent\n");
            if (fd >= 0)
                close(fd);
        } else if (!strcmp(cmd, "read")) {
            uint64_t k = sound_ring_read(&reader, samples, (uint64_t)n);
            printf("%llu", (unsigned long long)k);
            for (uint64_t i = 0; i < k; i++)
                printf(" %d", samples[i]);
            printf("\n");
        } else if (!strcmp(cmd, "finished")) {
            printf("%d\n", sound_ring_finished(&reader));
        } else if (!strcmp(cmd, "pair")) {
            pair(arg);
        } else {
            printf("unknown command %s\n", cmd);
        }
    }
    return 0;
}
