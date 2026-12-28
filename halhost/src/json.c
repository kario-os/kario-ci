#include "json.h"

#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define MAX_DEPTH 32

static const char *blank(const char *s)
{
	while (*s == ' ' || *s == '\t' || *s == '\n' || *s == '\r')
		s++;
	return s;
}

static int hex4(const char *s, unsigned *v)
{
	*v = 0;
	for (int i = 0; i < 4; i++) {
		char c = s[i];
		*v <<= 4;
		if (c >= '0' && c <= '9')
			*v |= (unsigned)(c - '0');
		else if (c >= 'a' && c <= 'f')
			*v |= (unsigned)(c - 'a' + 10);
		else if (c >= 'A' && c <= 'F')
			*v |= (unsigned)(c - 'A' + 10);
		else
			return -1;
	}
	return 0;
}

/* The string at s (its opening quote): past its closing quote, the text
   unescaped into out when out is not NULL; NULL when malformed or longer
   than cap - 1 bytes. */
static const char *string(const char *s, char *out, size_t cap)
{
	size_t n = 0;
	if (*s++ != '"')
		return NULL;
	for (;;) {
		unsigned c = (unsigned char)*s++;
		char enc[4];
		size_t len = 1;
		if (c == '"')
			break;
		if (c < 0x20)
			return NULL;
		enc[0] = (char)c;
		if (c == '\\') {
			unsigned u;
			switch (*s++) {
			case '"': enc[0] = '"'; break;
			case '\\': enc[0] = '\\'; break;
			case '/': enc[0] = '/'; break;
			case 'b': enc[0] = '\b'; break;
			case 'f': enc[0] = '\f'; break;
			case 'n': enc[0] = '\n'; break;
			case 'r': enc[0] = '\r'; break;
			case 't': enc[0] = '\t'; break;
			case 'u':
				if (hex4(s, &u) < 0)
					return NULL;
				s += 4;
				if (u >= 0xd800 && u < 0xdc00) {
					unsigned lo;
					if (s[0] != '\\' || s[1] != 'u' || hex4(s + 2, &lo) < 0 || lo < 0xdc00 || lo > 0xdfff)
						return NULL;
					s += 6;
					u = 0x10000 + ((u - 0xd800) << 10) + (lo - 0xdc00);
				} else if (u >= 0xdc00 && u <= 0xdfff) {
					return NULL;
				}
				if (u < 0x80) {
					enc[0] = (char)u;
				} else if (u < 0x800) {
					enc[0] = (char)(0xc0 | (u >> 6));
					enc[1] = (char)(0x80 | (u & 0x3f));
					len = 2;
				} else if (u < 0x10000) {
					enc[0] = (char)(0xe0 | (u >> 12));
					enc[1] = (char)(0x80 | ((u >> 6) & 0x3f));
					enc[2] = (char)(0x80 | (u & 0x3f));
					len = 3;
				} else {
					enc[0] = (char)(0xf0 | (u >> 18));
					enc[1] = (char)(0x80 | ((u >> 12) & 0x3f));
					enc[2] = (char)(0x80 | ((u >> 6) & 0x3f));
					enc[3] = (char)(0x80 | (u & 0x3f));
					len = 4;
				}
				break;
			default:
				return NULL;
			}
		}
		if (out) {
			if (n + len >= cap)
				return NULL;
			memcpy(out + n, enc, len);
		}
		n += len;
	}
	if (out)
		out[n] = 0;
	return s;
}

static const char *skip(const char *s, int depth)
{
	s = blank(s);
	if (depth > MAX_DEPTH)
		return NULL;
	switch (*s) {
	case '"':
		return string(s, NULL, SIZE_MAX);
	case '{':
	case '[': {
		char end = *s == '{' ? '}' : ']';
		s = blank(s + 1);
		if (*s == end)
			return s + 1;
		for (;;) {
			if (end == '}') {
				if (!(s = string(blank(s), NULL, SIZE_MAX)))
					return NULL;
				s = blank(s);
				if (*s++ != ':')
					return NULL;
			}
			if (!(s = skip(s, depth + 1)))
				return NULL;
			s = blank(s);
			if (*s == end)
				return s + 1;
			if (*s++ != ',')
				return NULL;
		}
	}
	case 't':
		return strncmp(s, "true", 4) ? NULL : s + 4;
	case 'f':
		return strncmp(s, "false", 5) ? NULL : s + 5;
	case 'n':
		return strncmp(s, "null", 4) ? NULL : s + 4;
	default: {
		const char *start = s;
		if (*s == '-')
			s++;
		while ((*s >= '0' && *s <= '9') || *s == '.' || *s == 'e' || *s == 'E' || *s == '+' || *s == '-')
			s++;
		return s == start ? NULL : s;
	}
	}
}

const char *json_skip(const char *s)
{
	return skip(s, 0);
}

const char *json_find(const char *s, const char *key)
{
	char name[64];
	s = blank(s);
	if (*s++ != '{')
		return NULL;
	s = blank(s);
	if (*s == '}')
		return NULL;
	for (;;) {
		const char *k = blank(s);
		const char *after = string(k, name, sizeof name);
		int match = after != NULL && !strcmp(name, key);
		if (!after && !(after = string(k, NULL, SIZE_MAX)))
			return NULL;
		s = blank(after);
		if (*s++ != ':')
			return NULL;
		s = blank(s);
		if (match)
			return s;
		if (!(s = json_skip(s)))
			return NULL;
		s = blank(s);
		if (*s == '}' || *s++ != ',')
			return NULL;
	}
}

int json_string(const char *s, char *out, size_t cap)
{
	return string(blank(s), out, cap) ? 0 : -1;
}

int json_int(const char *s, long long *v)
{
	char *end;
	s = blank(s);
	if (!((*s >= '0' && *s <= '9') || *s == '-'))
		return -1;
	*v = strtoll(s, &end, 10);
	return end == s || *end == '.' || *end == 'e' || *end == 'E' ? -1 : 0;
}

/* strtod takes more than JSON's numbers (hex, inf, nan): only these. */
int json_number(const char *s, double *v)
{
	char *end;
	s = blank(s);
	const char *after = json_skip(s);
	if (!after || !((*s >= '0' && *s <= '9') || *s == '-'))
		return -1;
	*v = strtod(s, &end);
	return end == after ? 0 : -1;
}

void jbuf_put(struct jbuf *b, const char *s, size_t n)
{
	if (b->failed)
		return;
	if (b->len + n + 1 > b->cap) {
		size_t cap = b->cap ? b->cap * 2 : 256;
		while (cap < b->len + n + 1)
			cap *= 2;
		char *d = realloc(b->data, cap);
		if (!d) {
			b->failed = 1;
			return;
		}
		b->data = d;
		b->cap = cap;
	}
	memcpy(b->data + b->len, s, n);
	b->len += n;
	b->data[b->len] = 0;
}

void jbuf_printf(struct jbuf *b, const char *fmt, ...)
{
	char small[256];
	va_list ap;
	va_start(ap, fmt);
	int n = vsnprintf(small, sizeof small, fmt, ap);
	va_end(ap);
	if (n < 0) {
		b->failed = 1;
		return;
	}
	if ((size_t)n < sizeof small) {
		jbuf_put(b, small, (size_t)n);
		return;
	}
	char *big = malloc((size_t)n + 1);
	if (!big) {
		b->failed = 1;
		return;
	}
	va_start(ap, fmt);
	vsnprintf(big, (size_t)n + 1, fmt, ap);
	va_end(ap);
	jbuf_put(b, big, (size_t)n);
	free(big);
}

void jbuf_put_string(struct jbuf *b, const char *s)
{
	jbuf_put(b, "\"", 1);
	for (; *s; s++) {
		unsigned char c = (unsigned char)*s;
		if (c == '"' || c == '\\') {
			char esc[2] = {'\\', (char)c};
			jbuf_put(b, esc, 2);
		} else if (c < 0x20) {
			jbuf_printf(b, "\\u%04x", c);
		} else {
			jbuf_put(b, (const char *)&c, 1);
		}
	}
	jbuf_put(b, "\"", 1);
}

void jbuf_free(struct jbuf *b)
{
	free(b->data);
	memset(b, 0, sizeof *b);
}
