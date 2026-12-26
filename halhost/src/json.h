#ifndef KARIO_HAL_JSON_H
#define KARIO_HAL_JSON_H

#include <stddef.h>

/* What the bridge reads and writes of the services' wire RPC
   (wire/wire.go): one JSON object a line. */

/* The value of key in the object at s, or NULL (none, or malformed). */
const char *json_find(const char *s, const char *key);
/* Past the value at s (and the blanks before it), or NULL when malformed. */
const char *json_skip(const char *s);
/* The string at s, unescaped to UTF-8 into out: 0, or -1 when it is no
   string or does not fit in cap bytes with its 0. */
int json_string(const char *s, char *out, size_t cap);
int json_int(const char *s, long long *v);
int json_number(const char *s, double *v);

struct jbuf {
	char *data;
	size_t len, cap;
	int failed;
};

void jbuf_put(struct jbuf *b, const char *s, size_t n);
void jbuf_printf(struct jbuf *b, const char *fmt, ...) __attribute__((format(printf, 2, 3)));
/* s as a JSON string, quotes included. */
void jbuf_put_string(struct jbuf *b, const char *s);
void jbuf_free(struct jbuf *b);

#endif
