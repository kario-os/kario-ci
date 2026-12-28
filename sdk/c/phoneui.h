/*
 * phoneui: the phone.Ui protocol for C and C++ apps (22-developer-api.md §2).
 *
 * The shell starts an app with a Unix socket on fd 3 (PHONE_UI_FD); every
 * message is one line of JSON. This library opens the socket, says hello,
 * answers the shell's responsiveness pings, hands the app the rest of the
 * messages, sends screens, and calls capabilities synchronously. It is
 * plain C11 with no dependencies, so a vendor's existing C++ code links it
 * as is.
 *
 * Strings in a phoneui_msg are decoded (UTF-8) and stay valid until the next
 * phoneui_next() or phoneui_call() on the same connection. Not thread-safe:
 * use one connection from one thread.
 */
#ifndef PHONEUI_H
#define PHONEUI_H

#include <stddef.h>

#ifdef __cplusplus
extern "C" {
#endif

#define PHONEUI_PROTO "phone.ui/0"

typedef struct phoneui phoneui;

/* A message from the shell. Members absent from it are NULL (or 0). */
typedef struct {
	/* start, action, popped, lifecycle, event, notif_action, res; resync:
	 * a new Shell took over the connection after the previous one crashed
	 * or restarted, so send the pages again (reset, then push the rest).
	 * Calls the previous Shell had not answered get no answer. A resync
	 * before start (the previous Shell went after it read hello): the
	 * library has said hello again, and start follows. */
	const char *t;
	const char *screen; /* action, popped: the screen id */
	const char *node;   /* action: the node id */
	const char *action; /* action, notif_action: the action id */
	const char *value;  /* start: the deep link; action: the input's value; event: its value */
	const char *event;  /* event: its name */
	const char *state;  /* lifecycle: foreground | background */
	const char *fields; /* action: the screen's inputs, a JSON object (raw) */
	const char *line;   /* the whole message, raw JSON */
} phoneui_msg;

/* Opens the connection the shell handed over and says hello; NULL when the
 * process was not started by the shell. Given the forms of other majors
 * (PHONE_UI_TEST_FORMS, for tests: 22-developer-api.md §2.1) it offers
 * them too, holds what is sent until start names one, and turns messages
 * both ways for it. */
phoneui *phoneui_open(void);
void phoneui_close(phoneui *ui);

/* Waits for the next message. Returns 0, or -1 when the shell closed the
 * connection. Pings are answered here and never returned. */
int phoneui_next(phoneui *ui, phoneui_msg *msg);

/* For an event loop: the next message if one has arrived, without
 * blocking. Returns 1 with msg filled in, 0 when none is there yet (pings
 * are answered all the same), -1 when the shell closed the connection. */
int phoneui_try_next(phoneui *ui, phoneui_msg *msg);

/* Whether a whole message already waits inside the library (read along
 * with an earlier one, or kept during phoneui_call), which poll() on the
 * connection cannot see: the loop then takes it without polling. */
int phoneui_pending(const phoneui *ui);

/* Sends one message: a JSON object, without the newline. 0 or -1; -1 with
 * errno EMSGSIZE, and nothing sent, for a message that with its newline is
 * over 4 MB (a page with a very long list), which the shell would end the
 * app for (22-developer-api.md §8.1). */
int phoneui_send(phoneui *ui, const char *json);

/* Calls a capability (22-developer-api.md §4) and waits for the result.
 * args is a JSON value or NULL. On success returns 0 and, if result is not
 * NULL, the result's raw JSON; on failure -1 and, if err is not NULL, the
 * reason. Both strings are valid until the next call. Messages arriving
 * meanwhile are kept for phoneui_next(); a resync among them ends the call
 * with "the shell restarted", since the new Shell answers it only if the
 * previous one had not read it (that late answer comes as a "res"). A
 * request over 4 MB (its args) is not sent: "the message is over 4 MB". */
int phoneui_call(phoneui *ui, const char *cap, const char *args, const char **result, const char **err);

/* Calls version `version` of capability cap (22-developer-api.md §2.3),
 * with that version's arguments and result, as phoneui_call. Version 1
 * goes as the bare name, which systems before capability versions know
 * too; a later one as "cap@N", which a system of a lower platform level
 * answers with "unknown capability". */
int phoneui_call_version(phoneui *ui, const char *cap, int version, const char *args, const char **result, const char **err);

/* The system's platform level (PHONE_PLATFORM, 22-developer-api.md §2.2),
 * to see whether a capability version is there before calling it; 1 for a
 * system that does not say. */
int phoneui_platform(void);

/* The time as the system has it, in milliseconds since 1970 (UTC), as
 * Go's sdk.Now and JavaScript's Date.now(): the machine's clock moved by
 * the offset a selftest gives the Shell's (timeshift, clock-at;
 * 22-developer-api.md §5), PHONE_CLOCK_OFFSET_MS's at phoneui_open(), then
 * each "time.clock" event's, in force before phoneui_next() or
 * phoneui_try_next() hands the app the event; outside a selftest, the
 * machine's clock. Read the time of day from it (time_t t = phoneui_now() /
 * 1000, then localtime_r): today's date, an alarm's minute, a message's
 * time; measure durations with CLOCK_MONOTONIC. On "time.clock" the app
 * redraws what shows the time and the day, and sets again a timer it aimed
 * at a time of day (the next minute, midnight). Any thread may call it. */
long long phoneui_now(void);

/* Open files that came with the last message phoneui_next() or
 * phoneui_try_next() returned, or with phoneui_call()'s result, as its "fds"
 * member counts them (22-developer-api.md §7: media.pick's photo,
 * audio.stream's ring), at most PHONEUI_MAX_FDS. phoneui_take_fd() hands
 * the i-th to the app, which closes it when done (-1 when there is no such
 * file or it was taken); the files not taken are closed by the next of
 * those calls. */
#define PHONEUI_MAX_FDS 8
int phoneui_fds(const phoneui *ui);
int phoneui_take_fd(phoneui *ui, int i);

/* Files going the other way, with a request: the app's own picture for
 * image.put, its own video for video.open (22-developer-api.md §4.6), at
 * most PHONEUI_MAX_FDS. The system gets descriptors of its own as the
 * message goes; the app keeps its fds (close them when done). The files
 * reach the system with the message's first bytes (SCM_RIGHTS) and json
 * counts them in its "fds" member. phoneui_send_fds returns 0 or -1 (errno
 * EINVAL past PHONEUI_MAX_FDS; EAGAIN while what is sent waits for start,
 * PHONE_UI_TEST_FORMS: files go once start has come). phoneui_call_fds is
 * phoneui_call with them, "fds" written for the app. */
int phoneui_send_fds(phoneui *ui, const char *json, const int *fds, int nfds);
int phoneui_call_fds(phoneui *ui, const char *cap, const char *args, const int *fds, int nfds, const char **result, const char **err);

/* The decoded string member name of a JSON object (e.g. msg->fields), or
 * NULL. The returned string is malloc'd: free() it. */
char *phoneui_get_string(const char *object_json, const char *name);

/* A JSON writer for screens and capability arguments. Calls nest the way
 * the JSON does; commas and escaping are taken care of. */
typedef struct phoneui_json phoneui_json;
phoneui_json *phoneui_json_new(void);
void phoneui_json_free(phoneui_json *j);
void phoneui_json_begin_object(phoneui_json *j);
void phoneui_json_end_object(phoneui_json *j);
void phoneui_json_begin_array(phoneui_json *j);
void phoneui_json_end_array(phoneui_json *j);
void phoneui_json_key(phoneui_json *j, const char *key);
void phoneui_json_string(phoneui_json *j, const char *s);
void phoneui_json_int(phoneui_json *j, long long v);
void phoneui_json_bool(phoneui_json *j, int v);
/* The text written so far; owned by the writer. */
const char *phoneui_json_text(const phoneui_json *j);

#ifdef __cplusplus
}
#endif

#endif
