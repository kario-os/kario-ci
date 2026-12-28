/* ModemManager's matching of a modem's call reports to its call objects
 * (src/mm-iface-modem-voice.c: match_single_call_info and the single call
 * and full call list reports, with the layer's 0030 and 0031), as
 * mm-call-match-test.py cuts it out of the patched source, built with
 * AddressSanitizer against stand-ins for GLib and the rest of ModemManager.
 * Calls are placed and hung up as on a QMI modem (src/mm-base-call.c,
 * src/mm-call-qmi.c): Start sets a call dialing and sends Dial Call, whose
 * answer gives it the modem's call id as its index; Hangup sends End Call,
 * whose answer terminates the call; the modem's All Call Status indications
 * list each of its calls with its id, one being released as terminated
 * (mm-broadband-modem-qmi.c, all_call_status_indication_cb), in the order
 * given here. The call list is newest first (mm-call-list.c).
 *
 *   redial-listed-together     a call to a number hung up and the number
 *                              dialed again, Dial Call answered: the modem
 *                              lists the old call ended before the new one
 *   redial-before-dial-answer  the same before Dial Call is answered (the
 *                              new call has no index yet)
 *   redial-while-hanging-up    the same before End Call is answered
 *   callback-while-hanging-up  the number calling in, listed first, as the
 *                              call to it is being hung up
 *   dial-as-the-call-ends      another number dialed: the modem lists the
 *                              call hung up alone before it takes Dial Call
 *   created-not-started        a call created but not started as the modem
 *                              lists the call hung up alone
 *   ring-beside-a-call-not-started
 *                              a single report (an AT modem's ring with the
 *                              number) from the number of a call created but
 *                              not started
 *   ended-before-dial-answer   the modem lists a new call ended before it
 *                              answers Dial Call: the call ends at the next
 *                              list
 *   single-call                a call placed, answered and hung up
 *   started-call-gone          a started call missing from a list: ended
 *   listed-call-gone           a call being started that the modem listed
 *                              before, then missing from a list: ended, its
 *                              start cancelled
 *   incoming-call              a call ringing in, answered and ended
 *   held-and-new-call          a call held as another number is dialed
 *
 * Each call must end with the state and index the modem gave it, none may
 * be terminated while the modem dials it on (QMI's call_start gives Dial
 * Call no cancellable) or be refused its start, no report may be left
 * without its call (a warning), and every list node made must be freed.
 */
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef int gboolean;
typedef unsigned int guint;
typedef char gchar;
typedef void *gpointer;
#define TRUE 1
#define FALSE 0

typedef enum {
	MM_CALL_STATE_UNKNOWN,
	MM_CALL_STATE_DIALING,
	MM_CALL_STATE_RINGING_OUT,
	MM_CALL_STATE_RINGING_IN,
	MM_CALL_STATE_ACTIVE,
	MM_CALL_STATE_HELD,
	MM_CALL_STATE_WAITING,
	MM_CALL_STATE_TERMINATED,
} MMCallState;

typedef enum {
	MM_CALL_DIRECTION_UNKNOWN,
	MM_CALL_DIRECTION_INCOMING,
	MM_CALL_DIRECTION_OUTGOING,
} MMCallDirection;

typedef enum {
	MM_CALL_STATE_REASON_UNKNOWN,
	MM_CALL_STATE_REASON_OUTGOING_STARTED,
	MM_CALL_STATE_REASON_INCOMING_NEW,
	MM_CALL_STATE_REASON_ACCEPTED,
	MM_CALL_STATE_REASON_TERMINATED,
} MMCallStateReason;

static const char *const state_names[] = { "unknown", "dialing", "ringing-out", "ringing-in",
					   "active",  "held",    "waiting",     "terminated" };
static const char *const direction_names[] = { "unknown", "incoming", "outgoing" };

static const gchar *mm_call_state_get_string(MMCallState state)
{
	return state_names[state];
}

static const gchar *mm_call_direction_get_string(MMCallDirection direction)
{
	return direction_names[direction];
}

/* What happened, printed when a scenario fails. */
static char said[1 << 16];
static int warnings;

static void sayv(const char *kind, const char *format, va_list ap)
{
	char line[512];
	size_t n = strlen(said);

	vsnprintf(line, sizeof line, format, ap);
	snprintf(said + n, sizeof said - n, "  %s%s\n", kind, line);
}

static void note(const char *format, ...)
{
	va_list ap;

	va_start(ap, format);
	sayv("", format, ap);
	va_end(ap);
}

static void mm_obj_dbg(const void *object, const char *format, ...)
{
	va_list ap;

	(void)object;
	va_start(ap, format);
	sayv("  debug: ", format, ap);
	va_end(ap);
}

static void mm_obj_warn(const void *object, const char *format, ...)
{
	va_list ap;

	(void)object;
	warnings++;
	va_start(ap, format);
	sayv("  warning: ", format, ap);
	va_end(ap);
}

#define g_assert(expr)                                          \
	do {                                                    \
		if (!(expr)) {                                  \
			printf("%s", said);                     \
			printf("assertion failed: %s\n", #expr); \
			exit(3);                                \
		}                                               \
	} while (0)

typedef struct _GList GList;
struct _GList {
	gpointer data;
	GList *next;
	GList *prev;
};

static int nodes_alive;

#define g_list_next(list) ((list) ? (list)->next : NULL)

static GList *node(gpointer data)
{
	GList *l = calloc(1, sizeof *l);

	l->data = data;
	nodes_alive++;
	return l;
}

static GList *g_list_append(GList *list, gpointer data)
{
	GList *l = node(data), *last;

	if (!list)
		return l;
	for (last = list; last->next; last = last->next)
		;
	last->next = l;
	l->prev = last;
	return list;
}

static GList *g_list_prepend(GList *list, gpointer data)
{
	GList *l = node(data);

	l->next = list;
	if (list)
		list->prev = l;
	return l;
}

static GList *g_list_copy(GList *list)
{
	GList *copy = NULL;

	for (; list; list = list->next)
		copy = g_list_append(copy, list->data);
	return copy;
}

static GList *g_list_delete_link(GList *list, GList *link)
{
	if (link->prev)
		link->prev->next = link->next;
	else
		list = link->next;
	if (link->next)
		link->next->prev = link->prev;
	free(link);
	nodes_alive--;
	return list;
}

static void g_list_free(GList *list)
{
	while (list) {
		GList *next = list->next;

		free(list);
		nodes_alive--;
		list = next;
	}
}

static guint g_list_length(GList *list)
{
	guint n = 0;

	for (; list; list = list->next)
		n++;
	return n;
}

static int g_strcmp0(const char *a, const char *b)
{
	if (!a || !b)
		return a == b ? 0 : a ? 1 : -1;
	return strcmp(a, b);
}

typedef struct {
	int refs;
} Obj;

static gpointer g_object_ref(gpointer object)
{
	((Obj *)object)->refs++;
	return object;
}

static void g_object_unref(gpointer object)
{
	((Obj *)object)->refs--;
}

typedef struct _MMIfaceModemVoice MMIfaceModemVoice;
struct _MMIfaceModemVoice {
	int unused;
};

typedef struct {
	Obj obj;
	char path[32];
	MMCallDirection direction;
	MMCallState state;
	char *number;
	guint index;
	gboolean multiparty;
	/* mm-base-call.c's start_cancellable: Start not answered yet */
	gboolean starting;
	/* terminated while starting, which cancels the start */
	gboolean cancelled;
} MMBaseCall;

typedef struct {
	Obj obj;
	GList *list;
} MMCallList;

typedef void (*MMCallListForeachFunc)(MMBaseCall *call, gpointer user_data);

typedef struct {
	guint index;
	MMCallDirection direction;
	MMCallState state;
	gchar *number;
} MMCallInfo;

static MMIfaceModemVoice the_modem;
static MMCallList the_list = { { 1 }, NULL };
static int ncalls;

#define MM_BASE_MODEM(object) (object)
#define MM_IFACE_MODEM_VOICE_CALL_LIST "voice-call-list"

static void g_object_get(gpointer object, const char *property, ...)
{
	va_list ap;
	MMCallList **list;

	g_assert(object == &the_modem && !strcmp(property, MM_IFACE_MODEM_VOICE_CALL_LIST));
	va_start(ap, property);
	list = va_arg(ap, MMCallList **);
	g_assert(va_arg(ap, gpointer) == NULL);
	va_end(ap);
	*list = g_object_ref(&the_list);
}

static void mm_call_list_foreach(MMCallList *self, MMCallListForeachFunc callback, gpointer user_data)
{
	GList *l;

	for (l = self->list; l; l = g_list_next(l))
		callback(l->data, user_data);
}

static void mm_call_list_add_call(MMCallList *self, MMBaseCall *call)
{
	self->list = g_list_prepend(self->list, g_object_ref(call));
}

static const gchar *mm_base_call_get_path(MMBaseCall *self)
{
	return self->path;
}

static const gchar *mm_base_call_get_number(MMBaseCall *self)
{
	return self->number;
}

static MMCallDirection mm_base_call_get_direction(MMBaseCall *self)
{
	return self->direction;
}

static MMCallState mm_base_call_get_state(MMBaseCall *self)
{
	return self->state;
}

static guint mm_base_call_get_index(MMBaseCall *self)
{
	return self->index;
}

static gboolean mm_base_call_get_multiparty(MMBaseCall *self)
{
	return self->multiparty;
}

static gboolean mm_base_call_get_starting(MMBaseCall *self)
{
	return self->starting;
}

static void mm_base_call_set_number(MMBaseCall *self, const gchar *number)
{
	free(self->number);
	self->number = strdup(number);
}

static void mm_base_call_set_index(MMBaseCall *self, guint index)
{
	self->index = index;
}

static void mm_base_call_incoming_refresh(MMBaseCall *self)
{
	(void)self;
}

static void mm_base_call_export(MMBaseCall *self)
{
	(void)self;
}

/* As mm-base-call.c: terminating a call resets its index and cancels its
 * start, which on QMI stops nothing. */
static void mm_base_call_change_state(MMBaseCall *self, MMCallState new_state, MMCallStateReason reason)
{
	(void)reason;
	if (self->state == new_state)
		return;
	note("%s: %s -> %s", self->path, state_names[self->state], state_names[new_state]);
	if (new_state == MM_CALL_STATE_TERMINATED) {
		self->index = 0;
		if (self->starting)
			self->cancelled = TRUE;
	}
	self->state = new_state;
}

static MMBaseCall *new_call(MMCallDirection direction, const char *number)
{
	MMBaseCall *call = calloc(1, sizeof *call);

	call->obj.refs = 1;
	snprintf(call->path, sizeof call->path, "/call/%d", ++ncalls);
	call->direction = direction;
	call->number = number ? strdup(number) : NULL;
	return call;
}

static MMBaseCall *create_incoming_call(MMIfaceModemVoice *self, const gchar *number)
{
	(void)self;
	return new_call(MM_CALL_DIRECTION_INCOMING, number);
}

#include "voice.c"

/* ---- the scenarios */

#define OUT MM_CALL_DIRECTION_OUTGOING
#define IN MM_CALL_DIRECTION_INCOMING
#define UNKNOWN MM_CALL_STATE_UNKNOWN
#define DIALING MM_CALL_STATE_DIALING
#define RINGING_OUT MM_CALL_STATE_RINGING_OUT
#define RINGING_IN MM_CALL_STATE_RINGING_IN
#define ACTIVE MM_CALL_STATE_ACTIVE
#define HELD MM_CALL_STATE_HELD
#define TERMINATED MM_CALL_STATE_TERMINATED

static int failed;

static void check(int ok, const char *format, ...)
{
	va_list ap;

	if (ok)
		return;
	failed = 1;
	va_start(ap, format);
	sayv("FAIL: ", format, ap);
	va_end(ap);
}

typedef struct {
	guint index;
	MMCallDirection direction;
	MMCallState state;
	const char *number;
} Row;

static MMCallInfo *info(const Row *row)
{
	MMCallInfo *i = calloc(1, sizeof *i);

	i->index = row->index;
	i->direction = row->direction;
	i->state = row->state;
	i->number = row->number ? strdup(row->number) : NULL;
	return i;
}

static void info_free(MMCallInfo *i)
{
	free(i->number);
	free(i);
}

/* An All Call Status indication: the modem's calls, in its order. */
static void listed(const Row *rows, size_t n)
{
	char text[256] = "";
	GList *list = NULL, *l;
	size_t i;

	for (i = 0; i < n; i++) {
		size_t len = strlen(text);

		list = g_list_append(list, info(&rows[i]));
		snprintf(text + len, sizeof text - len, "%s[%u %s %s %s]", i ? " " : "", rows[i].index,
			 direction_names[rows[i].direction], state_names[rows[i].state], rows[i].number);
	}
	note("the modem lists %s", n ? text : "no call");
	mm_iface_modem_voice_report_all_calls(&the_modem, list);
	for (l = list; l; l = l->next)
		info_free(l->data);
	g_list_free(list);
}

#define LIST(...) listed((const Row[]){ __VA_ARGS__ }, sizeof((const Row[]){ __VA_ARGS__ }) / sizeof(Row))

/* A single call report, as an AT modem's unsolicited ones. */
static void reported(Row row)
{
	MMCallInfo *i = info(&row);

	note("the modem reports [%u %s %s %s]", row.index, direction_names[row.direction], state_names[row.state],
	     row.number);
	mm_iface_modem_voice_report_call(&the_modem, i);
	info_free(i);
}

/* CreateCall: a call not started (state unknown), exported and listed. */
static MMBaseCall *create(const char *number)
{
	MMBaseCall *call = new_call(OUT, number);

	note("CreateCall %s: %s", number, call->path);
	mm_call_list_add_call(&the_list, call);
	g_object_unref(call);
	return call;
}

/* Start (handle_start_auth_ready): dialing, Dial Call sent. */
static void start(MMBaseCall *call)
{
	note("Start %s", call->path);
	check(call->state == UNKNOWN, "%s: Start refused, the call is %s (\"not in unknown state\")", call->path,
	      state_names[call->state]);
	if (call->state != UNKNOWN)
		return;
	mm_base_call_change_state(call, DIALING, MM_CALL_STATE_REASON_OUTGOING_STARTED);
	call->starting = TRUE;
}

/* Dial Call answered with the modem's call id (voice_dial_call_ready), the
 * start done (handle_start_ready: the state stays, QMI having
 * supports_dialing_to_ringing). */
static void dial_answered(MMBaseCall *call, guint id)
{
	note("Dial Call answered: %s is call %u", call->path, id);
	mm_base_call_set_index(call, id);
	call->starting = FALSE;
}

static void hangup_sent(MMBaseCall *call)
{
	note("Hangup %s: End Call sent", call->path);
}

/* End Call answered: terminated whatever the answer (handle_hangup_ready). */
static void hangup_answered(MMBaseCall *call)
{
	note("End Call answered for %s", call->path);
	mm_base_call_change_state(call, TERMINATED, MM_CALL_STATE_REASON_TERMINATED);
}

static MMBaseCall *connected(const char *number, guint id)
{
	MMBaseCall *call = create(number);

	start(call);
	dial_answered(call, id);
	LIST({ id, OUT, ACTIVE, number });
	return call;
}

static MMBaseCall *newest(void)
{
	return the_list.list ? the_list.list->data : NULL;
}

static void want(MMBaseCall *call, MMCallState state, guint index)
{
	check(call->state == state && call->index == index, "%s (%s %s): %s with index %u, want %s with index %u",
	      call->path, direction_names[call->direction], call->number, state_names[call->state], call->index,
	      state_names[state], index);
}

static void dialled_on(MMBaseCall *call)
{
	check(!call->cancelled, "%s terminated while the modem dials it on", call->path);
}

static void redial_listed_together(void)
{
	MMBaseCall *old = connected("10010", 1), *redial;

	hangup_sent(old);
	hangup_answered(old);
	redial = create("10010");
	start(redial);
	dial_answered(redial, 2);
	LIST({ 1, OUT, TERMINATED, "10010" }, { 2, OUT, DIALING, "10010" });
	want(redial, DIALING, 2);
	LIST({ 2, OUT, RINGING_OUT, "10010" });
	want(redial, RINGING_OUT, 2);
	want(old, TERMINATED, 0);
}

static void redial_before_dial_answer(void)
{
	MMBaseCall *old = connected("10010", 1), *redial;

	hangup_sent(old);
	hangup_answered(old);
	redial = create("10010");
	start(redial);
	LIST({ 1, OUT, TERMINATED, "10010" }, { 2, OUT, DIALING, "10010" });
	want(redial, DIALING, 2);
	dial_answered(redial, 2);
	LIST({ 2, OUT, RINGING_OUT, "10010" });
	want(redial, RINGING_OUT, 2);
	dialled_on(redial);
}

static void redial_while_hanging_up(void)
{
	MMBaseCall *old = connected("10010", 1), *redial;

	hangup_sent(old);
	redial = create("10010");
	start(redial);
	dial_answered(redial, 2);
	LIST({ 1, OUT, TERMINATED, "10010" }, { 2, OUT, DIALING, "10010" });
	want(old, TERMINATED, 0);
	want(redial, DIALING, 2);
	hangup_answered(old);
	LIST({ 2, OUT, RINGING_OUT, "10010" });
	want(redial, RINGING_OUT, 2);
	want(old, TERMINATED, 0);
}

static void callback_while_hanging_up(void)
{
	MMBaseCall *old = connected("10010", 1), *ringing;

	hangup_sent(old);
	LIST({ 2, IN, RINGING_IN, "10010" }, { 1, OUT, TERMINATED, "10010" });
	want(old, TERMINATED, 0);
	ringing = newest();
	check(ringing != old, "no call made for the one ringing in");
	if (ringing != old)
		want(ringing, RINGING_IN, 2);
	hangup_answered(old);
}

static void dial_as_the_call_ends(void)
{
	MMBaseCall *old = connected("10010", 1), *call;

	hangup_sent(old);
	hangup_answered(old);
	call = create("10086");
	start(call);
	LIST({ 1, OUT, TERMINATED, "10010" });
	want(call, DIALING, 0);
	dial_answered(call, 2);
	LIST({ 1, OUT, TERMINATED, "10010" }, { 2, OUT, DIALING, "10086" });
	want(call, DIALING, 2);
	LIST({ 2, OUT, RINGING_OUT, "10086" });
	want(call, RINGING_OUT, 2);
	dialled_on(call);
}

static void created_not_started(void)
{
	MMBaseCall *old = connected("10010", 1), *call;

	hangup_sent(old);
	hangup_answered(old);
	call = create("10086");
	LIST({ 1, OUT, TERMINATED, "10010" });
	want(call, UNKNOWN, 0);
	start(call);
	LIST({ 2, OUT, DIALING, "10086" });
	dial_answered(call, 2);
	want(call, DIALING, 2);
}

static void ring_beside_a_call_not_started(void)
{
	MMBaseCall *placed = create("10010"), *ringing;

	reported((Row){ 0, IN, RINGING_IN, "10010" });
	want(placed, UNKNOWN, 0);
	ringing = newest();
	check(ringing != placed, "no call made for the one ringing in");
	if (ringing != placed)
		want(ringing, RINGING_IN, 0);
}

static void ended_before_dial_answer(void)
{
	MMBaseCall *call = create("10010");

	start(call);
	LIST({ 1, OUT, TERMINATED, "10010" });
	want(call, DIALING, 0);
	dial_answered(call, 1);
	LIST({ 2, IN, RINGING_IN, "10086" });
	want(call, TERMINATED, 0);
}

static void single_call(void)
{
	MMBaseCall *call = create("10010");

	start(call);
	LIST({ 1, OUT, DIALING, "10010" });
	want(call, DIALING, 1);
	dial_answered(call, 1);
	LIST({ 1, OUT, RINGING_OUT, "10010" });
	want(call, RINGING_OUT, 1);
	LIST({ 1, OUT, ACTIVE, "10010" });
	want(call, ACTIVE, 1);
	hangup_sent(call);
	LIST({ 1, OUT, TERMINATED, "10010" });
	want(call, TERMINATED, 0);
	hangup_answered(call);
	dialled_on(call);
}

static void started_call_gone(void)
{
	MMBaseCall *call = create("10010");

	start(call);
	dial_answered(call, 1);
	LIST({ 1, OUT, RINGING_OUT, "10010" });
	LIST({ 2, IN, RINGING_IN, "10086" });
	want(call, TERMINATED, 0);
	want(newest(), RINGING_IN, 2);
}

static void listed_call_gone(void)
{
	MMBaseCall *call = create("10010");

	start(call);
	LIST({ 1, OUT, DIALING, "10010" });
	want(call, DIALING, 1);
	LIST({ 2, IN, RINGING_IN, "10086" });
	want(call, TERMINATED, 0);
	check(call->cancelled, "%s: its start not cancelled", call->path);
}

static void incoming_call(void)
{
	MMBaseCall *ringing;

	LIST({ 1, IN, RINGING_IN, "10086" });
	ringing = newest();
	check(ringing != NULL, "no call made for the one ringing in");
	if (!ringing)
		return;
	want(ringing, RINGING_IN, 1);
	LIST({ 1, IN, ACTIVE, "10086" });
	want(ringing, ACTIVE, 1);
	LIST({ 1, IN, TERMINATED, "10086" });
	want(ringing, TERMINATED, 0);
}

static void held_and_new_call(void)
{
	MMBaseCall *held = connected("10010", 1), *call;

	call = create("10086");
	start(call);
	LIST({ 1, OUT, HELD, "10010" }, { 2, OUT, DIALING, "10086" });
	want(held, HELD, 1);
	want(call, DIALING, 2);
	dial_answered(call, 2);
	LIST({ 1, OUT, HELD, "10010" }, { 2, OUT, RINGING_OUT, "10086" });
	want(held, HELD, 1);
	want(call, RINGING_OUT, 2);
}

static const struct {
	const char *name;
	void (*run)(void);
	const char *what;
} scenarios[] = {
	{ "redial-listed-together", redial_listed_together, "the redial rings out, the call hung up ended" },
	{ "redial-before-dial-answer", redial_before_dial_answer, "the redial takes its index and rings out" },
	{ "redial-while-hanging-up", redial_while_hanging_up, "the call being hung up ends, the redial rings out" },
	{ "callback-while-hanging-up", callback_while_hanging_up, "the call hung up ends, the callback rings in" },
	{ "dial-as-the-call-ends", dial_as_the_call_ends, "the new call waits for its listing and rings out" },
	{ "created-not-started", created_not_started, "the call not started is left alone, then starts" },
	{ "ring-beside-a-call-not-started", ring_beside_a_call_not_started, "a call of its own rings in" },
	{ "ended-before-dial-answer", ended_before_dial_answer, "the call ends at the next list" },
	{ "single-call", single_call, "dialing, ringing out, active, ended" },
	{ "started-call-gone", started_call_gone, "ended as missing from the list" },
	{ "listed-call-gone", listed_call_gone, "ended as missing from the list, its start cancelled" },
	{ "incoming-call", incoming_call, "ringing in, active, ended" },
	{ "held-and-new-call", held_and_new_call, "the first held, the second rings out" },
};

int main(int argc, char **argv)
{
	const char *s = argc > 1 ? argv[1] : "";
	size_t i, n = sizeof scenarios / sizeof scenarios[0];
	GList *l;
	int calls = 0;

	setvbuf(stdout, NULL, _IONBF, 0);
	for (i = 0; i < n && strcmp(s, scenarios[i].name); i++)
		;
	if (i == n) {
		fprintf(stderr, "usage: %s SCENARIO, one of:", argv[0]);
		for (i = 0; i < n; i++)
			fprintf(stderr, " %s", scenarios[i].name);
		fprintf(stderr, "\n");
		return 2;
	}
	scenarios[i].run();
	check(!warnings, "%d warnings", warnings);
	for (l = the_list.list; l; l = l->next) {
		MMBaseCall *call = l->data;

		check(call->obj.refs == 1, "%s: %d references, want the call list's alone", call->path, call->obj.refs);
		calls++;
	}
	check(the_list.obj.refs == 1, "the call list: %d references, want 1", the_list.obj.refs);
	check(nodes_alive == calls, "%d list nodes left for %d calls", nodes_alive, calls);
	for (l = the_list.list; l; l = l->next) {
		MMBaseCall *call = l->data;

		free(call->number);
		free(call);
	}
	g_list_free(the_list.list);
	if (failed)
		printf("%s", said);
	else
		printf("%s: %d call%s, %s\n", s, calls, calls == 1 ? "" : "s", scenarios[i].what);
	return failed;
}
