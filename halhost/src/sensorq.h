#ifndef KARIO_HAL_SENSORQ_H
#define KARIO_HAL_SENSORQ_H

#include "fmq.h"
#include "sensorhub.h"
#include "sensors.h"

#include <stdatomic.h>
#include <stddef.h>
#include <stdint.h>

/* Between the HAL's event queue and the hub: a futex cannot be polled, so
   a thread of its own waits on the queue and passes the events to the
   main loop through a pipe, whole SENSORS_EVENT_SIZE-byte records. */

/* The bit that wakes the reader to stop (the sensor service's
   INTERNAL_WAKE), beside the HAL's. */
#define SENSORQ_STOP (1u << 16)
/* Records a pipe write: at most PIPE_BUF bytes, so never split. */
#define SENSORQ_BATCH 32

/* The reader thread: waits for the HAL's events, reads them, tells the
   HAL so (EVENTS_READ) and writes them to fd, until *stop is set and
   SENSORQ_STOP woken, or fd's other end is closed. */
void sensorq_pump(struct fmq *evq, int fd, atomic_int *stop);

struct sensorq_in {
	uint8_t carry[SENSORS_EVENT_SIZE];
	size_t len;
};

/* The main loop's end of the pipe, when fd is readable: the events to the
   hub, then the count of the phone-waking ones among them to the
   wake-lock queue, which lets the HAL release its wake lock. 0, or -1 at
   the end of the pipe. */
int sensorq_take(struct sensorq_in *in, int fd, struct hub *h, struct fmq *wlq);

#endif
