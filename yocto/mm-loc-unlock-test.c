/* ModemManager's loc_unlock_location_engine_ready (src/mm-shared-qmi.c, the
 * engine unlock at modem start of the layer's 0011), as mm-loc-unlock-test.py
 * cuts it out of the patched source, built with AddressSanitizer against
 * stand-ins for GLib, libqmi and the rest of ModemManager. The engine lock
 * request is answered:
 *
 *   transport      not at all: it timed out, or the transport failed (the
 *                  modem went away)
 *   unlocked       with the engine unlocked
 *   refused        with a protocol error
 *   no-permission  with "no permission", which is not worth a warning
 *
 * Each must warn as it should on the modem's log object, load the
 * capabilities once, free each error and output it was given, and never pass
 * libqmi a NULL output (a GLib critical there).
 */
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef int gboolean;
typedef unsigned int GQuark;
#define TRUE 1
#define FALSE 0

typedef struct {
	GQuark domain;
	int code;
	char *message;
} GError;

typedef struct _QmiClientLoc QmiClientLoc;
typedef struct _GAsyncResult GAsyncResult;
typedef struct _GTask GTask;
typedef struct _MMIfaceModemLocation MMIfaceModemLocation;
typedef struct {
	int error_code; /* 0: success */
} QmiMessageLocSetEngineLockOutput;

#define QMI_CORE_ERROR 1
#define QMI_PROTOCOL_ERROR 2
#define QMI_CORE_ERROR_TIMEOUT 4
#define QMI_PROTOCOL_ERROR_INTERNAL 3
#define QMI_PROTOCOL_ERROR_NO_PERMISSION 74

static char the_modem, the_client;
static QmiMessageLocSetEngineLockOutput *answer;
static int errors_alive, outputs_alive, criticals, loaded, warnings, wrong_object;
static char warning[256];

static void critical(const char *function, const char *what)
{
	criticals++;
	printf("GLib CRITICAL: %s: %s\n", function, what);
}

static GError *error_new(GQuark domain, int code, const char *message)
{
	GError *e = malloc(sizeof *e);

	e->domain = domain;
	e->code = code;
	e->message = strdup(message);
	errors_alive++;
	return e;
}

static void g_error_free(GError *error)
{
	free(error->message);
	free(error);
	errors_alive--;
}

static void g_clear_error(GError **error)
{
	if (error && *error) {
		g_error_free(*error);
		*error = NULL;
	}
}

static gboolean g_error_matches(const GError *error, GQuark domain, int code)
{
	return error && error->domain == domain && error->code == code;
}

static void *g_task_get_source_object(GTask *task)
{
	return &the_modem;
}

static QmiMessageLocSetEngineLockOutput *qmi_client_loc_set_engine_lock_finish(QmiClientLoc *client,
									       GAsyncResult *res, GError **error)
{
	if (!answer) {
		*error = error_new(QMI_CORE_ERROR, QMI_CORE_ERROR_TIMEOUT, "Transaction timed out");
		return NULL;
	}
	return answer;
}

/* libqmi's g_return_val_if_fail and g_set_error. */
static gboolean qmi_message_loc_set_engine_lock_output_get_result(QmiMessageLocSetEngineLockOutput *self,
								   GError **error)
{
	if (!self) {
		critical(__func__, "assertion 'self != NULL' failed");
		return FALSE;
	}
	if (self->error_code == 0)
		return TRUE;
	if (*error)
		critical(__func__, "GError set over the top of a previous GError");
	*error = error_new(QMI_PROTOCOL_ERROR, self->error_code, "QMI protocol error");
	return FALSE;
}

static void qmi_message_loc_set_engine_lock_output_unref(QmiMessageLocSetEngineLockOutput *self)
{
	if (!self) {
		critical(__func__, "assertion 'self != NULL' failed");
		return;
	}
	free(self);
	outputs_alive--;
}

static void warn(const void *object, const char *format, ...)
{
	va_list ap;

	if (object != &the_modem)
		wrong_object++;
	va_start(ap, format);
	vsnprintf(warning, sizeof warning, format, ap);
	va_end(ap);
	printf("warning: %s\n", warning);
	warnings++;
}

#define mm_obj_warn(object, ...) warn(object, __VA_ARGS__)

static void location_load_capabilities(MMIfaceModemLocation *self, GTask *task)
{
	if ((void *)self != &the_modem)
		wrong_object++;
	loaded++;
}

#include "loc-unlock.c"

static QmiMessageLocSetEngineLockOutput *output_new(int error_code)
{
	QmiMessageLocSetEngineLockOutput *o = malloc(sizeof *o);

	o->error_code = error_code;
	outputs_alive++;
	return o;
}

int main(int argc, char **argv)
{
	const char *scenario = argc > 1 ? argv[1] : "";
	const char *want = NULL;
	int failed = 0;

	setvbuf(stdout, NULL, _IONBF, 0);
	if (!strcmp(scenario, "transport"))
		want = "QMI operation failed: Transaction timed out";
	else if (!strcmp(scenario, "unlocked"))
		answer = output_new(0);
	else if (!strcmp(scenario, "refused")) {
		answer = output_new(QMI_PROTOCOL_ERROR_INTERNAL);
		want = "Couldn't unlock GPS engine: QMI protocol error";
	} else if (!strcmp(scenario, "no-permission"))
		answer = output_new(QMI_PROTOCOL_ERROR_NO_PERMISSION);
	else {
		fprintf(stderr, "usage: %s transport|unlocked|refused|no-permission\n", argv[0]);
		return 2;
	}

	loc_unlock_location_engine_ready((QmiClientLoc *)&the_client, NULL, NULL);

	if (want && (warnings != 1 || strcmp(warning, want))) {
		printf("FAIL: %d warnings, the last \"%s\", want one \"%s\"\n", warnings, warning, want);
		failed = 1;
	}
	if (!want && warnings) {
		printf("FAIL: %d warnings, want none\n", warnings);
		failed = 1;
	}
	if (loaded != 1) {
		printf("FAIL: capabilities loaded %d times, want once\n", loaded);
		failed = 1;
	}
	if (wrong_object) {
		printf("FAIL: %d warnings or loads on another object than the modem\n", wrong_object);
		failed = 1;
	}
	if (criticals) {
		printf("FAIL: %d GLib criticals\n", criticals);
		failed = 1;
	}
	if (errors_alive || outputs_alive) {
		printf("FAIL: %d errors and %d outputs never freed\n", errors_alive, outputs_alive);
		failed = 1;
	}
	if (!failed)
		printf("%s: capabilities loaded, %d warnings, nothing left\n", scenario, warnings);
	return failed;
}
