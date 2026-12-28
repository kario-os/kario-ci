#ifndef KARIO_HAL_SENSORHUB_H
#define KARIO_HAL_SENSORHUB_H

#include "json.h"
#include "sensors.h"

#include <stddef.h>
#include <stdint.h>

/* The sensor program's side of Kario's protocol (docs/24-sku-framework.md
   section 8.6.1, hal/sensor/hub.go) in front of a sensors HAL: wire's
   framing, one JSON object a line, on non-blocking sockets.
     "subscribe"                  -> {"ok":true}; then each reading as
                                     {"event":"sample","name","values","time_ns"}
     "list"                       -> {"sensors":[{"name","type","unit","min","max",
                                     "resolution","rate_max_hz"}]}
     "start" {"name","rate_hz"}   -> {}  (no rate_hz: HUB_DEFAULT_RATE)
     "stop" {"name"}              -> {}
   A sensor runs while a client has started it, at the fastest rate they
   asked for; a client that goes stops its own. The HAL's light and
   proximity sensors are listed, those that do not wake the phone first,
   under their names (made unique). */

#define HUB_MAX_SENSORS 16
#define HUB_MAX_ALL 128
#define HUB_MAX_CLIENTS 16
#define HUB_MAX_LINE 4096
/* Android's SENSOR_DELAY_NORMAL. */
#define HUB_DEFAULT_RATE 5.0

/* The HAL's calls: 0, or a negative errno (kario_hal_call's). */
struct hub_ops {
	int (*batch)(void *hal, int32_t handle, int64_t period_ns);
	int (*activate)(void *hal, int32_t handle, int on);
	const char *(*error)(int ret);
};

struct hub_sensor {
	struct sensor_info info;
	char name[SENSOR_NAME_MAX + 16]; /* as listed */
	const char *type, *unit;
	int64_t period_ns; /* as batched while active; 0: off */
};

struct hub_client {
	int fd;
	int subscribed;
	int64_t period_ns[HUB_MAX_SENSORS]; /* what it started; 0: not */
	char buf[HUB_MAX_LINE];
	size_t len;
};

struct hub {
	const struct hub_ops *ops;
	void *hal;
	int up;
	struct sensor_info all[HUB_MAX_ALL]; /* every sensor of the HAL's */
	int nall;
	struct hub_sensor sensors[HUB_MAX_SENSORS];
	int nsensors;
	struct hub_client *clients[HUB_MAX_CLIENTS];
};

void hub_init(struct hub *h, const struct hub_ops *ops, void *hal);
/* The HAL came with these sensors (after initialize). */
void hub_up(struct hub *h, const struct sensor_info *infos, int n);
/* The HAL went: its sensors are forgotten, every client is dropped. */
void hub_down(struct hub *h);
/* A client on fd: 0, or -1 when there are HUB_MAX_CLIENTS (fd closed). */
int hub_add(struct hub *h, int fd);
/* Reads what came on c and answers its whole lines: 0, or -1 when c went
   and was dropped. */
int hub_serve(struct hub *h, struct hub_client *c);
/* Answers one request of c's into out. */
void hub_request(struct hub *h, struct hub_client *c, const char *line, struct jbuf *out);
/* c goes: what only it had started stops. */
void hub_drop(struct hub *h, struct hub_client *c);
/* What the HAL sent: each reading of a running sensor to every subscriber.
   Returns how many of them came from sensors that wake the phone, which
   the wake-lock queue is to be told once they are handled. */
int hub_events(struct hub *h, const struct sensor_event *ev, int n);
/* The listening socket at path, made anew, 0660: whom it lets in is the
   process's group. -1 with errno set when it cannot be made. */
int hub_listen(const char *path);

#endif
