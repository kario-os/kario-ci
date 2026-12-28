/* How ModemManager dials on a QMI modem (src/mm-call-qmi.c: call_start and
 * Dial Call's answer, with the layer's 0042) and the emergency numbers it
 * goes by (src/mm-iface-modem-voice.c: authorize_outgoing_call, with 0017's
 * file), as mm-emergency-dial-test.py cuts them out of the patched sources,
 * built with AddressSanitizer against stand-ins for GLib, libqmi and the
 * rest of ModemManager. A call is started as ModemManager starts it, already
 * dialing (src/mm-base-call.c), on a modem registered or not (Voice's
 * EmergencyOnly), with or without a SIM and the numbers of its EF_ECC, the
 * file MM_EMERGENCY_NUMBERS_FILE names listing 112, 911, 15, 17 and 18 (in
 * France; mm-emergency-dial-test.py writes it and names it in
 * DIAL_TEST_LIST) or missing; the modem answers each Dial Call as the
 * scenario says.
 *
 *   112-not-registered       112 without a SIM, the modem not registered:
 *                            Dial Call with the call type emergency
 *   112-registered           the same, registered: the number alone
 *   listed-not-registered    15, listed, with a SIM: emergency
 *   listed-registered        the same, registered: the number alone
 *   longer-than-listed       150, 15 being listed: the number alone
 *   ending-in-listed         115: the number alone
 *   sim-ecc                  122 in the SIM's EF_ECC, no file: emergency
 *   no-sim-number            110 without a SIM (3GPP TS 22.101): emergency
 *   no-sim-number-sim-in     110 with a SIM not listing it: the number alone
 *   no-file                  120 with the file missing: the number alone
 *   call-type-refused        the modem refuses Dial Call with the call type
 *                            (a protocol error): dialed again with the
 *                            number alone, which it takes
 *   both-refused             it refuses both: the second refusal is the
 *                            start's error
 *   transport-error          Dial Call with the call type gets no answer:
 *                            not dialed again
 *   normal-call-refused      a registered modem refuses the number alone:
 *                            not dialed again
 *   hung-up-before-refusal   the call ended before the refusal came: not
 *                            dialed again
 *
 * Each checks the Dial Calls sent, the start's result (the index the modem
 * gave the call, or the error), the warnings, and that every reference,
 * message and error made was given back.
 */
#include <ctype.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef int gboolean;
typedef unsigned int guint;
typedef unsigned char guint8;
typedef char gchar;
typedef void *gpointer;
typedef unsigned long gsize;
typedef gchar **GStrv;
#define TRUE 1
#define FALSE 0
#define G_N_ELEMENTS(a) (sizeof(a) / sizeof((a)[0]))
#define GPOINTER_TO_UINT(p) ((guint)(unsigned long)(p))
#define GUINT_TO_POINTER(u) ((gpointer)(unsigned long)(u))

/* What happened, printed when a scenario fails. */
static char said[1 << 15];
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

	va_start(ap, format);
	sayv("  debug: ", format, ap);
	va_end(ap);
}

static void mm_obj_msg(const void *object, const char *format, ...)
{
	va_list ap;

	va_start(ap, format);
	sayv("  message: ", format, ap);
	va_end(ap);
}

static void mm_obj_warn(const void *object, const char *format, ...)
{
	va_list ap;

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

typedef struct Obj Obj;
struct Obj {
	int refs;
	void (*finalize)(Obj *object);
};

static gpointer g_object_ref(gpointer object)
{
	((Obj *)object)->refs++;
	return object;
}

static void g_object_unref(gpointer object)
{
	Obj *o = object;

	g_assert(o->refs > 0);
	if (--o->refs == 0 && o->finalize)
		o->finalize(o);
}

#define g_clear_object(pp)                      \
	do {                                    \
		if (*(pp)) {                    \
			g_object_unref(*(pp));  \
			*(pp) = NULL;           \
		}                               \
	} while (0)

enum { QMI_CORE_ERROR = 1, QMI_PROTOCOL_ERROR, MM_CORE_ERROR };
enum { QMI_CORE_ERROR_TIMEOUT = 1 };
enum { MM_CORE_ERROR_FAILED = 1, MM_CORE_ERROR_UNAUTHORIZED, MM_CORE_ERROR_INVALID_ARGS };

typedef struct {
	int domain;
	int code;
	gchar *message;
} GError;

static int errors_alive;

static GError *error_newv(int domain, int code, const char *format, va_list ap)
{
	GError *e = calloc(1, sizeof *e);
	char text[256];

	vsnprintf(text, sizeof text, format, ap);
	e->domain = domain;
	e->code = code;
	e->message = strdup(text);
	errors_alive++;
	return e;
}

static void g_error_free(GError *error)
{
	free(error->message);
	free(error);
	errors_alive--;
}

static void g_set_error(GError **error, int domain, int code, const char *format, ...)
{
	va_list ap;

	if (!error)
		return;
	g_assert(!*error);
	va_start(ap, format);
	*error = error_newv(domain, code, format, ap);
	va_end(ap);
}

static void g_propagate_error(GError **dest, GError *src)
{
	if (dest)
		*dest = src;
	else
		g_error_free(src);
}

static void g_prefix_error(GError **error, const char *format, ...)
{
	char prefix[256], *message;
	va_list ap;

	if (!error || !*error)
		return;
	va_start(ap, format);
	vsnprintf(prefix, sizeof prefix, format, ap);
	va_end(ap);
	message = malloc(strlen(prefix) + strlen((*error)->message) + 1);
	strcpy(message, prefix);
	strcat(message, (*error)->message);
	free((*error)->message);
	(*error)->message = message;
}

static int g_strcmp0(const char *a, const char *b)
{
	if (!a || !b)
		return a == b ? 0 : a ? 1 : -1;
	return strcmp(a, b);
}

static const gchar *g_getenv(const gchar *name)
{
	return getenv(name);
}

static gboolean g_file_get_contents(const gchar *path, gchar **contents, gsize *length, GError **error)
{
	FILE *f = fopen(path, "rb");
	char buffer[4096], *text = calloc(1, 1);
	size_t n = 0, got;

	g_assert(!length && !error);
	if (!f) {
		free(text);
		return FALSE;
	}
	while ((got = fread(buffer, 1, sizeof buffer, f)) > 0) {
		text = realloc(text, n + got + 1);
		memcpy(text + n, buffer, got);
		n += got;
		text[n] = '\0';
	}
	fclose(f);
	*contents = text;
	return TRUE;
}

static gchar **g_strsplit(const gchar *string, const gchar *delimiter, int max_tokens)
{
	size_t d = strlen(delimiter), count = 1, i = 0;
	const char *s, *p;
	gchar **v;

	g_assert(max_tokens < 1);
	for (s = string; (p = strstr(s, delimiter)); s = p + d)
		count++;
	v = calloc(count + 1, sizeof *v);
	for (s = string; (p = strstr(s, delimiter)); s = p + d)
		v[i++] = strndup(s, p - s);
	v[i] = strdup(s);
	return v;
}

static void g_strfreev(gchar **v)
{
	gchar **p;

	if (!v)
		return;
	for (p = v; *p; p++)
		free(*p);
	free(v);
}

static gchar *g_strstrip(gchar *s)
{
	char *start = s;
	size_t n;

	while (*start && isspace((unsigned char)*start))
		start++;
	memmove(s, start, strlen(start) + 1);
	n = strlen(s);
	while (n && isspace((unsigned char)s[n - 1]))
		s[--n] = '\0';
	return s;
}

static void g_autofree_free(void *p)
{
	free(*(void **)p);
}

static void g_auto_GStrv(GStrv *p)
{
	g_strfreev(*p);
}

#define g_autofree __attribute__((cleanup(g_autofree_free)))
#define g_auto(T) __attribute__((cleanup(g_auto_##T))) T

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

#define MM_BASE_CALL_MODEM "call-modem"
#define MM_IFACE_MODEM_VOICE_DBUS_SKELETON "iface-modem-voice-dbus-skeleton"
#define MM_IFACE_MODEM_SIM "iface-modem-sim"

typedef struct {
	Obj obj;
	gboolean emergency_only;
} MmGdbusModemVoice;

typedef struct {
	Obj obj;
	const char *const *ecc;
} MMBaseSim;

typedef struct {
	Obj obj;
	MmGdbusModemVoice *skeleton;
	MMBaseSim *sim;
} Modem;
typedef Modem MMBaseModem;
typedef Modem MMIfaceModemVoice;
#define MM_IFACE_MODEM_VOICE(o) ((MMIfaceModemVoice *)(o))

typedef struct {
	Obj obj;
	MMBaseModem *modem;
	const char *number;
	MMCallState state;
	guint index;
} MMBaseCall;
typedef MMBaseCall MmGdbusCall;
typedef MMBaseCall MMCallQmi;
#define MM_BASE_CALL(o) ((MMBaseCall *)(o))
#define MM_GDBUS_CALL(o) ((MmGdbusCall *)(o))
#define MM_CALL_QMI(o) ((MMCallQmi *)(o))

static gboolean mm_gdbus_modem_voice_get_emergency_only(MmGdbusModemVoice *skeleton)
{
	return skeleton->emergency_only;
}

static const gchar *mm_gdbus_call_get_number(MmGdbusCall *call)
{
	return call->number;
}

static MMCallState mm_gdbus_call_get_state(MmGdbusCall *call)
{
	return call->state;
}

static const gchar *mm_base_call_get_number(MMBaseCall *call)
{
	return call->number;
}

static MMCallDirection mm_base_call_get_direction(MMBaseCall *call)
{
	return MM_CALL_DIRECTION_OUTGOING;
}

static void mm_base_call_set_index(MMBaseCall *call, guint index)
{
	call->index = index;
}

static gboolean mm_base_sim_is_emergency_number(MMBaseSim *sim, const gchar *number)
{
	const char *const *n;

	for (n = sim->ecc; *n; n++)
		if (!strcmp(*n, number))
			return TRUE;
	return FALSE;
}

static void g_object_get(gpointer object, const char *first, ...)
{
	const char *name;
	va_list ap;

	va_start(ap, first);
	for (name = first; name; name = va_arg(ap, const char *)) {
		if (!strcmp(name, MM_BASE_CALL_MODEM)) {
			MMBaseModem **modem = va_arg(ap, MMBaseModem **);

			*modem = g_object_ref(((MMBaseCall *)object)->modem);
		} else if (!strcmp(name, MM_IFACE_MODEM_VOICE_DBUS_SKELETON)) {
			MmGdbusModemVoice **skeleton = va_arg(ap, MmGdbusModemVoice **);
			Modem *m = object;

			*skeleton = m->skeleton ? g_object_ref(m->skeleton) : NULL;
		} else if (!strcmp(name, MM_IFACE_MODEM_SIM)) {
			MMBaseSim **sim = va_arg(ap, MMBaseSim **);
			Modem *m = object;

			*sim = m->sim ? g_object_ref(m->sim) : NULL;
		} else if (!strcmp(name, "emergency-only")) {
			gboolean *emergency_only = va_arg(ap, gboolean *);

			*emergency_only = ((MmGdbusModemVoice *)object)->emergency_only;
		} else {
			g_assert(!"a property the stand-ins have");
		}
	}
	va_end(ap);
}

typedef struct _GAsyncResult GAsyncResult;
typedef struct _GCancellable GCancellable;
typedef void (*GAsyncReadyCallback)(gpointer source, GAsyncResult *res, gpointer user_data);
typedef void (*GDestroyNotify)(gpointer data);

typedef struct {
	Obj obj;
	gpointer source;
	gpointer data;
	GAsyncReadyCallback callback;
	gpointer user_data;
	int returned;
	GError *error;
	int finalized;
} GTask;

static GTask the_task;

static void task_finalize(Obj *object)
{
	GTask *task = (GTask *)object;

	g_assert(task->returned);
	g_object_unref(task->source);
	task->finalized = 1;
}

static GTask *g_task_new(gpointer source, GCancellable *cancellable, GAsyncReadyCallback callback, gpointer user_data)
{
	GTask *task = &the_task;

	g_assert(!task->obj.refs && !task->finalized);
	g_assert(!cancellable);
	task->obj.refs = 1;
	task->obj.finalize = task_finalize;
	task->source = g_object_ref(source);
	task->callback = callback;
	task->user_data = user_data;
	return task;
}

static gpointer g_task_get_source_object(GTask *task)
{
	return task->source;
}

static gpointer g_task_get_task_data(GTask *task)
{
	return task->data;
}

static void g_task_set_task_data(GTask *task, gpointer data, GDestroyNotify destroy)
{
	g_assert(!destroy);
	task->data = data;
}

static void task_return(GTask *task)
{
	g_assert(!task->returned);
	task->returned = 1;
	task->callback(task->source, (GAsyncResult *)task, task->user_data);
}

static void g_task_return_boolean(GTask *task, gboolean value)
{
	g_assert(value);
	task_return(task);
}

static void g_task_return_error(GTask *task, GError *error)
{
	task->error = error;
	task_return(task);
}

static void g_task_return_new_error(GTask *task, int domain, int code, const char *format, ...)
{
	va_list ap;

	va_start(ap, format);
	task->error = error_newv(domain, code, format, ap);
	va_end(ap);
	task_return(task);
}

typedef enum { QMI_SERVICE_VOICE = 0x09 } QmiService;
typedef enum { QMI_VOICE_CALL_TYPE_VOICE = 0x00, QMI_VOICE_CALL_TYPE_EMERGENCY = 0x09 } QmiVoiceCallType;

typedef struct {
	int unused;
} QmiClient;
typedef QmiClient QmiClientVoice;
#define QMI_CLIENT_VOICE(c) ((QmiClientVoice *)(c))

static QmiClient the_client;

static gboolean ensure_qmi_client(MMCallQmi *self, QmiService service, QmiClient **o_client,
				  GAsyncReadyCallback callback, gpointer user_data)
{
	g_assert(service == QMI_SERVICE_VOICE);
	*o_client = &the_client;
	return TRUE;
}

typedef struct {
	char number[64];
	int has_type;
	QmiVoiceCallType type;
	int has_category;
} QmiMessageVoiceDialCallInput;

typedef struct {
	int error;
	guint8 call_id;
} QmiMessageVoiceDialCallOutput;

static int messages_alive;

static QmiMessageVoiceDialCallInput *qmi_message_voice_dial_call_input_new(void)
{
	messages_alive++;
	return calloc(1, sizeof(QmiMessageVoiceDialCallInput));
}

static void qmi_message_voice_dial_call_input_unref(QmiMessageVoiceDialCallInput *input)
{
	messages_alive--;
	free(input);
}

static gboolean qmi_message_voice_dial_call_input_set_calling_number(QmiMessageVoiceDialCallInput *input,
								     const gchar *number, GError **error)
{
	g_assert(!error);
	snprintf(input->number, sizeof input->number, "%s", number);
	return TRUE;
}

static gboolean qmi_message_voice_dial_call_input_set_call_type(QmiMessageVoiceDialCallInput *input,
								QmiVoiceCallType type, GError **error)
{
	g_assert(!error);
	input->has_type = 1;
	input->type = type;
	return TRUE;
}

static gboolean qmi_message_voice_dial_call_input_set_emergency_category(QmiMessageVoiceDialCallInput *input,
									 guint8 category, GError **error)
{
	input->has_category = 1;
	return TRUE;
}

/* The Dial Calls sent, each as "emergency" (with the call type emergency),
 * "number" (the number alone) or "other", and the one waiting for its
 * answer. */
static const char *dialed;
static char sent[256];
static GAsyncReadyCallback pending;
static gpointer pending_data;

static void qmi_client_voice_dial_call(QmiClientVoice *client, QmiMessageVoiceDialCallInput *input, guint timeout,
				       GCancellable *cancellable, GAsyncReadyCallback callback, gpointer user_data)
{
	const char *what = !input->has_type ? "number" :
			   input->type == QMI_VOICE_CALL_TYPE_EMERGENCY && !input->has_category ? "emergency" : "other";
	size_t n = strlen(sent);

	g_assert(client == &the_client);
	g_assert(!cancellable);
	g_assert(!pending);
	g_assert(!strcmp(input->number, dialed));
	note("Dial Call %s: %s", input->number, what);
	snprintf(sent + n, sizeof sent - n, "%s%s", n ? " " : "", what);
	pending = callback;
	pending_data = user_data;
}

enum answer { NONE, TAKEN, REFUSED, NO_NETWORK, TIMED_OUT };
static const char *const answer_names[] = { "none", "call id 1", "InvalidArgument", "NoNetworkFound", "no answer" };

static QmiMessageVoiceDialCallOutput *qmi_client_voice_dial_call_finish(QmiClientVoice *client, GAsyncResult *res,
									GError **error)
{
	enum answer a = *(enum answer *)res;
	QmiMessageVoiceDialCallOutput *output;

	if (a == TIMED_OUT) {
		g_set_error(error, QMI_CORE_ERROR, QMI_CORE_ERROR_TIMEOUT, "Transaction timed out");
		return NULL;
	}
	output = calloc(1, sizeof *output);
	messages_alive++;
	if (a == REFUSED)
		output->error = 0x30;
	else if (a == NO_NETWORK)
		output->error = 0x0D;
	else
		output->call_id = 1;
	return output;
}

static gboolean qmi_message_voice_dial_call_output_get_result(QmiMessageVoiceDialCallOutput *output, GError **error)
{
	if (!output->error)
		return TRUE;
	g_set_error(error, QMI_PROTOCOL_ERROR, output->error, "QMI protocol error (%d): '%s'", output->error,
		    output->error == 0x30 ? "InvalidArgument" : "NoNetworkFound");
	return FALSE;
}

static gboolean qmi_message_voice_dial_call_output_get_call_id(QmiMessageVoiceDialCallOutput *output, guint8 *call_id,
							       GError **error)
{
	*call_id = output->call_id;
	return TRUE;
}

static void qmi_message_voice_dial_call_output_unref(QmiMessageVoiceDialCallOutput *output)
{
	messages_alive--;
	free(output);
}

#include "dial.c"

/* The start's result, as ModemManager's handle_start_ready takes it. */
static char outcome[256];

static void start_ready(MMBaseCall *call, GAsyncResult *res, gpointer user_data)
{
	GTask *task = (GTask *)res;

	if (task->error) {
		snprintf(outcome, sizeof outcome, "%s", task->error->message);
		g_error_free(task->error);
		task->error = NULL;
	} else {
		snprintf(outcome, sizeof outcome, "index %u", call->index);
	}
	note("start: %s", outcome);
}

static const char *const none[] = { NULL };
static const char *const ecc_122[] = { "122", NULL };

static const struct scenario {
	const char *name;
	gboolean registered;
	gboolean sim;
	const char *const *ecc;
	gboolean listed;
	const char *number;
	gboolean hang_up;
	enum answer answers[3];
	const char *sent;
	const char *outcome;
	int warnings;
} scenarios[] = {
	{ "112-not-registered", FALSE, FALSE, none, TRUE, "112", FALSE, { TAKEN }, "emergency", "index 1", 0 },
	{ "112-registered", TRUE, FALSE, none, TRUE, "112", FALSE, { TAKEN }, "number", "index 1", 0 },
	{ "listed-not-registered", FALSE, TRUE, none, TRUE, "15", FALSE, { TAKEN }, "emergency", "index 1", 0 },
	{ "listed-registered", TRUE, TRUE, none, TRUE, "15", FALSE, { TAKEN }, "number", "index 1", 0 },
	{ "longer-than-listed", FALSE, TRUE, none, TRUE, "150", FALSE, { TAKEN }, "number", "index 1", 0 },
	{ "ending-in-listed", FALSE, TRUE, none, TRUE, "115", FALSE, { TAKEN }, "number", "index 1", 0 },
	{ "sim-ecc", FALSE, TRUE, ecc_122, FALSE, "122", FALSE, { TAKEN }, "emergency", "index 1", 0 },
	{ "no-sim-number", FALSE, FALSE, none, FALSE, "110", FALSE, { TAKEN }, "emergency", "index 1", 0 },
	{ "no-sim-number-sim-in", FALSE, TRUE, none, FALSE, "110", FALSE, { TAKEN }, "number", "index 1", 0 },
	{ "no-file", FALSE, TRUE, none, FALSE, "120", FALSE, { TAKEN }, "number", "index 1", 0 },
	{ "call-type-refused", FALSE, FALSE, none, TRUE, "112", FALSE, { REFUSED, TAKEN }, "emergency number",
	  "index 1", 1 },
	{ "both-refused", FALSE, FALSE, none, TRUE, "112", FALSE, { REFUSED, NO_NETWORK }, "emergency number",
	  "Couldn't create call: QMI protocol error (13): 'NoNetworkFound'", 1 },
	{ "transport-error", FALSE, FALSE, none, TRUE, "112", FALSE, { TIMED_OUT }, "emergency",
	  "QMI operation failed: Transaction timed out", 0 },
	{ "normal-call-refused", TRUE, TRUE, none, TRUE, "0123456789", FALSE, { REFUSED }, "number",
	  "Couldn't create call: QMI protocol error (48): 'InvalidArgument'", 0 },
	{ "hung-up-before-refusal", FALSE, FALSE, none, TRUE, "112", TRUE, { REFUSED }, "emergency",
	  "Couldn't create call: QMI protocol error (48): 'InvalidArgument'", 0 },
};

int main(int argc, char **argv)
{
	const struct scenario *s = NULL;
	char missing[600];
	const char *list = getenv("DIAL_TEST_LIST");
	MmGdbusModemVoice skeleton = { { 1, NULL }, FALSE };
	MMBaseSim sim = { { 1, NULL }, NULL };
	Modem modem = { { 1, NULL }, &skeleton, NULL };
	MMBaseCall call = { { 1, NULL }, &modem, NULL, MM_CALL_STATE_DIALING, 0 };
	size_t i;

	for (i = 0; argc == 2 && i < G_N_ELEMENTS(scenarios); i++)
		if (!strcmp(argv[1], scenarios[i].name))
			s = &scenarios[i];
	if (!s) {
		fprintf(stderr, "usage: %s <scenario>\n", argv[0]);
		return 2;
	}
	g_assert(list);
	snprintf(missing, sizeof missing, "%s.missing", list);
	setenv("MM_EMERGENCY_NUMBERS_FILE", s->listed ? list : missing, 1);
	skeleton.emergency_only = !s->registered;
	sim.ecc = s->ecc;
	modem.sim = s->sim ? &sim : NULL;
	call.number = dialed = s->number;
	note("%s, %s, %s", s->registered ? "registered" : "not registered", s->sim ? "a SIM" : "no SIM",
	     s->listed ? "the file listing 112 911 15 17 18" : "no file");

	call_start(&call, NULL, (GAsyncReadyCallback)start_ready, NULL);
	for (i = 0; pending; i++) {
		GAsyncReadyCallback ready = pending;
		enum answer a;

		g_assert(i < G_N_ELEMENTS(s->answers) && s->answers[i] != NONE);
		a = s->answers[i];
		if (i == 0 && s->hang_up) {
			call.state = MM_CALL_STATE_TERMINATED;
			note("call hung up");
		}
		pending = NULL;
		note("answer: %s", answer_names[a]);
		ready(&the_client, (GAsyncResult *)&a, pending_data);
	}

	g_assert(!strcmp(sent, s->sent));
	g_assert(!strcmp(outcome, s->outcome));
	g_assert(warnings == s->warnings);
	g_assert(the_task.finalized);
	g_assert(call.obj.refs == 1 && modem.obj.refs == 1 && skeleton.obj.refs == 1 && sim.obj.refs == 1);
	g_assert(!messages_alive && !errors_alive);
	printf("%s: Dial Call %s, %s%s\n", s->name, sent, outcome, warnings ? " (warned)" : "");
	return 0;
}
