#include "sensorq.h"

#include <errno.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

static int write_all(int fd, const uint8_t *p, size_t n)
{
	while (n) {
		ssize_t k = write(fd, p, n);
		if (k < 0 && errno == EINTR)
			continue;
		if (k <= 0)
			return -1;
		p += k;
		n -= (size_t)k;
	}
	return 0;
}

void sensorq_pump(struct fmq *evq, int fd, atomic_int *stop)
{
	uint8_t buf[SENSORQ_BATCH * SENSORS_EVENT_SIZE];
	int told = 0;
	while (!atomic_load(stop)) {
		if (fmq_broken(evq)) {
			if (!told++)
				fprintf(stderr, "phone-hal-sensors: the HAL broke the event queue's counters: "
						"dropping its events\n");
			fmq_flush(evq);
		}
		size_t n = fmq_available_to_read(evq);
		if (!n) {
			uint32_t got;
			int ret = fmq_wait(evq, SENSORS_EVENTS_READ_AND_PROCESS | SENSORQ_STOP, -1, &got);
			if (ret < 0) {
				fprintf(stderr, "phone-hal-sensors: waiting on the event queue: %s\n", strerror(-ret));
				usleep(100000);
			}
			continue;
		}
		if (n > SENSORQ_BATCH)
			n = SENSORQ_BATCH;
		if (fmq_read(evq, buf, n) < 0)
			continue;
		fmq_wake(evq, SENSORS_EVENTS_READ);
		if (write_all(fd, buf, n * SENSORS_EVENT_SIZE) < 0)
			return;
	}
}

int sensorq_take(struct sensorq_in *in, int fd, struct hub *h, struct fmq *wlq)
{
	uint8_t buf[(SENSORQ_BATCH + 1) * SENSORS_EVENT_SIZE];
	struct sensor_event ev[SENSORQ_BATCH + 1];
	memcpy(buf, in->carry, in->len);
	ssize_t k = read(fd, buf + in->len, sizeof buf - in->len);
	if (k < 0 && (errno == EINTR || errno == EAGAIN))
		return 0;
	if (k <= 0)
		return -1;
	size_t len = in->len + (size_t)k, n = len / SENSORS_EVENT_SIZE;
	for (size_t i = 0; i < n; i++)
		sensors_event_decode(buf + i * SENSORS_EVENT_SIZE, &ev[i]);
	in->len = len - n * SENSORS_EVENT_SIZE;
	memcpy(in->carry, buf + n * SENSORS_EVENT_SIZE, in->len);
	int32_t woke = hub_events(h, ev, (int)n);
	/* A HAL that does not read its wake-lock queue loses the count; its
	   wake lock still times out (WAKE_LOCK_TIMEOUT_SECONDS). */
	if (woke && fmq_write(wlq, &woke, 1) == 0)
		fmq_wake(wlq, SENSORS_WAKE_LOCK_DATA_WRITTEN);
	return 0;
}
