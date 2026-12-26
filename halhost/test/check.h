#ifndef KARIO_HAL_TEST_CHECK_H
#define KARIO_HAL_TEST_CHECK_H

#include <stdio.h>

extern int failures;

#define CHECK(cond)                                                                                        \
	do {                                                                                               \
		if (!(cond)) {                                                                             \
			fprintf(stderr, "%s:%d: CHECK(%s) failed\n", __FILE__, __LINE__, #cond);           \
			failures++;                                                                        \
		}                                                                                          \
	} while (0)

/* sensors_test.c: the sensors bridge's queues, codec and protocol. */
void sensors_tests(void);

#endif
