/* ModemManager's SMS receive path on QMI modems (src/mm-broadband-modem-qmi.c:
 * the routes of the default storage, the WMS event report, the
 * acknowledgement and the read of a stored message, with the layer's 0013,
 * 0025 and 0026), as mm-sms-test.py cuts it out of the patched source, built
 * with AddressSanitizer against stand-ins for GLib, libqmi and the rest of
 * ModemManager. The modem:
 *
 *   routes                the default storage set to me: classes 0 and 1,
 *                         then 3 and none, stored in nv and announced
 *   routes-refused        the second request refused: a warning, and the
 *                         default storage set all the same
 *   routes-sim            the default storage sm: both requests for uim
 *   transfer-ims          a message handed over unstored over IMS, waiting
 *                         for its acknowledgement: acknowledged over IMS
 *   transfer-ack-refused  that acknowledgement refused
 *   transfer-unparsable   one handed over whose PDU does not parse
 *   stored                one stored in nv at index 3: read and taken
 *   stored-unreadable     its read refused
 *   no-mt                 an event report with no message in it
 *   indications           new message indications enabled
 *   indications-refused   their request refused
 *
 * Each must say what happened at the default level (a message or a warning:
 * a debug line alone is not seen), on the modem's log object, and free each
 * error, input and output it was given or made, holding no reference after.
 */
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef int gboolean;
typedef unsigned int guint;
typedef unsigned int guint32;
typedef unsigned char guint8;
typedef unsigned long gsize;
typedef void *gpointer;
typedef unsigned int GQuark;
#define TRUE 1
#define FALSE 0
#define G_MAXUINT 0xffffffffU

typedef struct {
	GQuark domain;
	int code;
	char *message;
} GError;

typedef struct {
	char *data;
	guint len;
	guint elt_size;
} GArray;

typedef struct _GAsyncResult GAsyncResult;
typedef struct _GCancellable GCancellable;
typedef void (*GAsyncReadyCallback)(void *source, GAsyncResult *res, gpointer user_data);

typedef struct {
	void *source;
	void *data;
	gboolean done;
	gboolean ok;
	GError *error;
} GTask;

typedef enum { QMI_SERVICE_WMS = 5 } QmiService;
typedef enum { QMI_WMS_STORAGE_TYPE_UIM = 0, QMI_WMS_STORAGE_TYPE_NV = 1, QMI_WMS_STORAGE_TYPE_NONE = -1 } QmiWmsStorageType;
typedef enum { QMI_WMS_MESSAGE_TYPE_POINT_TO_POINT = 0 } QmiWmsMessageType;
typedef enum {
	QMI_WMS_MESSAGE_CLASS_0,
	QMI_WMS_MESSAGE_CLASS_1,
	QMI_WMS_MESSAGE_CLASS_2,
	QMI_WMS_MESSAGE_CLASS_3,
	QMI_WMS_MESSAGE_CLASS_NONE,
	QMI_WMS_MESSAGE_CLASS_CDMA,
} QmiWmsMessageClass;
typedef enum {
	QMI_WMS_RECEIPT_ACTION_DISCARD,
	QMI_WMS_RECEIPT_ACTION_STORE_AND_NOTIFY,
	QMI_WMS_RECEIPT_ACTION_TRANSFER_ONLY,
	QMI_WMS_RECEIPT_ACTION_TRANSFER_AND_ACK,
} QmiWmsReceiptAction;
typedef enum { QMI_WMS_ACK_INDICATOR_SEND = 0, QMI_WMS_ACK_INDICATOR_DO_NOT_SEND = 1 } QmiWmsAckIndicator;
typedef enum {
	QMI_WMS_MESSAGE_FORMAT_CDMA = 0,
	QMI_WMS_MESSAGE_FORMAT_GSM_WCDMA_POINT_TO_POINT = 6,
	QMI_WMS_MESSAGE_FORMAT_GSM_WCDMA_BROADCAST = 7,
	QMI_WMS_MESSAGE_FORMAT_MWI = 8,
} QmiWmsMessageFormat;
typedef enum { QMI_WMS_MESSAGE_PROTOCOL_CDMA = 0, QMI_WMS_MESSAGE_PROTOCOL_WCDMA = 1 } QmiWmsMessageProtocol;
typedef enum { QMI_WMS_MESSAGE_MODE_CDMA = 0, QMI_WMS_MESSAGE_MODE_GSM_WCDMA = 1 } QmiWmsMessageMode;
typedef enum {
	QMI_WMS_MESSAGE_TAG_TYPE_MT_READ,
	QMI_WMS_MESSAGE_TAG_TYPE_MT_NOT_READ,
	QMI_WMS_MESSAGE_TAG_TYPE_MO_SENT,
	QMI_WMS_MESSAGE_TAG_TYPE_MO_NOT_SENT,
} QmiWmsMessageTagType;

typedef struct {
	QmiWmsMessageType message_type;
	QmiWmsMessageClass message_class;
	QmiWmsStorageType storage;
	QmiWmsReceiptAction receipt_action;
} QmiMessageWmsSetRoutesInputRouteListElement;

typedef enum {
	MM_SMS_STORAGE_UNKNOWN,
	MM_SMS_STORAGE_SM,
	MM_SMS_STORAGE_ME,
	MM_SMS_STORAGE_MT,
	MM_SMS_STORAGE_SR,
	MM_SMS_STORAGE_BM,
	MM_SMS_STORAGE_TA,
} MMSmsStorage;
typedef enum {
	MM_SMS_STATE_UNKNOWN,
	MM_SMS_STATE_STORED,
	MM_SMS_STATE_RECEIVING,
	MM_SMS_STATE_RECEIVED,
	MM_SMS_STATE_SENDING,
	MM_SMS_STATE_SENT,
} MMSmsState;
#define SMS_PART_INVALID_INDEX G_MAXUINT
#define MM_BASE_SMS_DEFAULT_SEND_TIMEOUT (5 * 60)

typedef struct _QmiClient QmiClient;
typedef struct _QmiClientWms QmiClientWms;
typedef struct _QmiClientNas QmiClientNas;
typedef struct _MMIfaceModemMessaging MMIfaceModemMessaging;
typedef struct {
	gboolean messaging_fallback_at_only;
	gboolean messaging_unsolicited_events_enabled;
} MMBroadbandModemQmiPrivate;
typedef struct {
	MMBroadbandModemQmiPrivate *priv;
} MMBroadbandModemQmi;
typedef struct {
	int unused;
} MMSmsPart;

#define MM_BROADBAND_MODEM_QMI(o) ((MMBroadbandModemQmi *)(o))
#define MM_IFACE_MODEM_MESSAGING(o) ((MMIfaceModemMessaging *)(o))
#define MM_SHARED_QMI(o) ((void *)(o))
#define QMI_CLIENT_WMS(o) ((QmiClientWms *)(o))

#define QMI_PROTOCOL_ERROR_INTERNAL 3
#define TRANSPORT (-1)

static MMBroadbandModemQmiPrivate the_priv;
static MMBroadbandModemQmi the_modem = { &the_priv };
static char the_client;
static int criticals, wrong_object, refs, parent_used;
static int errors_alive, inputs_alive, outputs_alive, arrays_alive, slices_alive, parts_alive;
/* How the modem answers the request a _finish reads: TRANSPORT (no
 * answer), 0 (done) or a protocol error. */
static int answer_code;

static void critical(const char *function, const char *what)
{
	criticals++;
	printf("GLib CRITICAL: %s: %s\n", function, what);
}

/* ---- GLib */

static void set_error(GError **error, int code, const char *message)
{
	GError *e;

	if (!error)
		return;
	if (*error)
		critical("g_set_error", "GError set over the top of a previous GError");
	e = malloc(sizeof *e);
	e->domain = 1;
	e->code = code;
	e->message = strdup(message);
	errors_alive++;
	*error = e;
}

static void g_error_free(GError *error)
{
	free(error->message);
	free(error);
	errors_alive--;
}

static void g_prefix_error(GError **error, const char *format, ...)
{
	char prefix[256], *joined;
	va_list ap;

	if (!error || !*error)
		return;
	va_start(ap, format);
	vsnprintf(prefix, sizeof prefix, format, ap);
	va_end(ap);
	joined = malloc(strlen(prefix) + strlen((*error)->message) + 1);
	strcpy(joined, prefix);
	strcat(joined, (*error)->message);
	free((*error)->message);
	(*error)->message = joined;
}

static GArray *g_array_sized_new(gboolean zero_terminated, gboolean clear, guint elt_size, guint reserved)
{
	GArray *a = calloc(1, sizeof *a);

	a->elt_size = elt_size;
	arrays_alive++;
	return a;
}

static void g_array_append_vals(GArray *a, const void *v, guint n)
{
	a->data = realloc(a->data, (a->len + n) * a->elt_size);
	memcpy(a->data + a->len * a->elt_size, v, n * a->elt_size);
	a->len += n;
}

#define g_array_append_val(a, v) g_array_append_vals(a, &(v), 1)
#define g_array_index(a, t, i) (((t *)(void *)(a)->data)[(i)])

static void g_array_unref(GArray *a)
{
	free(a->data);
	free(a);
	arrays_alive--;
}

static void *slice_alloc(gsize size)
{
	slices_alive++;
	return calloc(1, size);
}

static void slice_free(void *p)
{
	free(p);
	slices_alive--;
}

#define g_slice_new(t) ((t *)slice_alloc(sizeof(t)))
#define g_slice_free(t, p) slice_free(p)

static void *g_object_ref(void *object)
{
	refs++;
	return object;
}

static void g_object_unref(void *object)
{
	refs--;
}

static GTask tasks[4];
static int ntasks;

static GTask *g_task_new(void *source, GCancellable *cancellable, GAsyncReadyCallback callback, gpointer user_data)
{
	GTask *t = &tasks[ntasks++];

	t->source = source;
	refs++;
	return t;
}

static void *g_task_get_source_object(GTask *task)
{
	return task->source;
}

static void *g_task_get_task_data(GTask *task)
{
	return task->data;
}

static void g_task_return_boolean(GTask *task, gboolean result)
{
	if (task->done)
		critical(__func__, "the task returned twice");
	task->done = TRUE;
	task->ok = result;
}

static void g_task_return_error(GTask *task, GError *error)
{
	if (task->done)
		critical(__func__, "the task returned twice");
	task->done = TRUE;
	task->error = error;
}

/* ---- ModemManager */

static char said[16][256];
static char levels[16];
static int nsaid;

static void say(char level, const void *object, const char *format, ...)
{
	va_list ap;

	if (object != &the_modem)
		wrong_object++;
	if (nsaid == 16)
		return;
	va_start(ap, format);
	vsnprintf(said[nsaid], sizeof said[nsaid], format, ap);
	va_end(ap);
	levels[nsaid] = level;
	printf("%c: %s\n", level, said[nsaid]);
	nsaid++;
}

#define mm_obj_dbg(o, ...) say('d', o, __VA_ARGS__)
#define mm_obj_info(o, ...) say('i', o, __VA_ARGS__)
#define mm_obj_msg(o, ...) say('m', o, __VA_ARGS__)
#define mm_obj_warn(o, ...) say('w', o, __VA_ARGS__)

typedef struct {
	void (*set_default_storage)(MMIfaceModemMessaging *self, MMSmsStorage storage, GAsyncReadyCallback callback,
				    gpointer user_data);
} MMIfaceModemMessagingParent;

static void parent_set_default_storage(MMIfaceModemMessaging *self, MMSmsStorage storage, GAsyncReadyCallback callback,
				       gpointer user_data)
{
	parent_used++;
}

static MMIfaceModemMessagingParent parent = { parent_set_default_storage };
static MMIfaceModemMessagingParent *iface_modem_messaging_parent = &parent;

static gboolean mm_shared_qmi_ensure_client(void *self, QmiService service, QmiClient **client,
					    GAsyncReadyCallback callback, gpointer user_data)
{
	*client = (QmiClient *)&the_client;
	return TRUE;
}

static QmiWmsStorageType mm_sms_storage_to_qmi_storage_type(MMSmsStorage storage)
{
	return storage == MM_SMS_STORAGE_SM ? QMI_WMS_STORAGE_TYPE_UIM :
	       storage == MM_SMS_STORAGE_ME ? QMI_WMS_STORAGE_TYPE_NV : QMI_WMS_STORAGE_TYPE_NONE;
}

static MMSmsStorage mm_sms_storage_from_qmi_storage_type(QmiWmsStorageType storage)
{
	return storage == QMI_WMS_STORAGE_TYPE_UIM ? MM_SMS_STORAGE_SM :
	       storage == QMI_WMS_STORAGE_TYPE_NV ? MM_SMS_STORAGE_ME : MM_SMS_STORAGE_UNKNOWN;
}

static const char *mm_sms_storage_get_string(MMSmsStorage storage)
{
	return storage == MM_SMS_STORAGE_SM ? "sm" : storage == MM_SMS_STORAGE_ME ? "me" : "unknown";
}

static MMSmsState mm_sms_state_from_qmi_message_tag(QmiWmsMessageTagType tag)
{
	switch (tag) {
	case QMI_WMS_MESSAGE_TAG_TYPE_MT_READ:
	case QMI_WMS_MESSAGE_TAG_TYPE_MT_NOT_READ:
		return MM_SMS_STATE_RECEIVED;
	case QMI_WMS_MESSAGE_TAG_TYPE_MO_SENT:
		return MM_SMS_STATE_SENT;
	default:
		return MM_SMS_STATE_STORED;
	}
}

static gboolean unparsable, parsed_transfer_route;
static int taken;
static MMSmsState taken_state;
static MMSmsStorage taken_storage;

static MMSmsPart *part_new(GError **error)
{
	if (unparsable) {
		set_error(error, 1, "cannot read TP-MTI");
		return NULL;
	}
	parts_alive++;
	return calloc(1, sizeof(MMSmsPart));
}

static MMSmsPart *mm_sms_part_3gpp_new_from_binary_pdu(guint index, const guint8 *pdu, gsize pdu_len, gpointer log_object,
						       gboolean transfer_route, GError **error)
{
	if (log_object != &the_modem)
		wrong_object++;
	parsed_transfer_route = transfer_route;
	return part_new(error);
}

static MMSmsPart *mm_sms_part_cdma_new_from_binary_pdu(guint index, const guint8 *pdu, gsize pdu_len, gpointer log_object,
						       GError **error)
{
	return part_new(error);
}

static gboolean mm_iface_modem_messaging_take_part(MMIfaceModemMessaging *self, MMSmsPart *part, MMSmsState state,
						   MMSmsStorage storage)
{
	taken++;
	taken_state = state;
	taken_storage = storage;
	free(part);
	parts_alive--;
	return TRUE;
}

/* ---- libqmi: the requests, which the modem answers later (answer()) */

enum { SET_ROUTES, SEND_ACK, RAW_READ };

typedef struct {
	QmiMessageWmsSetRoutesInputRouteListElement routes[4];
	guint n;
} QmiMessageWmsSetRoutesInput;

typedef struct {
	guint32 transaction_id;
	QmiWmsMessageProtocol protocol;
	gboolean success;
	gboolean information;
	gboolean sms_on_ims;
} QmiMessageWmsSendAckInput;

typedef struct {
	QmiWmsStorageType storage;
	guint32 index;
	gboolean has_mode;
	QmiWmsMessageMode mode;
} QmiMessageWmsRawReadInput;

typedef struct {
	int kind;
	GAsyncReadyCallback callback;
	gpointer user_data;
	QmiMessageWmsSetRoutesInput routes;
	QmiMessageWmsSendAckInput ack;
	QmiMessageWmsRawReadInput read;
} Request;

static Request requests[8];
static int nrequests;

static Request *request(int kind, GAsyncReadyCallback callback, gpointer user_data)
{
	Request *r = &requests[nrequests++];

	r->kind = kind;
	r->callback = callback;
	r->user_data = user_data;
	return r;
}

static void answer(int i, int code)
{
	answer_code = code;
	requests[i].callback(&the_client, (GAsyncResult *)&requests[i], requests[i].user_data);
}

#define OUTPUT(type, finish, get_result, unref)                                                   \
	typedef struct {                                                                          \
		int error_code;                                                                   \
	} type;                                                                                   \
	static type *finish(QmiClientWms *client, GAsyncResult *res, GError **error)              \
	{                                                                                         \
		type *o;                                                                          \
		if (answer_code == TRANSPORT) {                                                   \
			set_error(error, 4, "Transaction timed out");                             \
			return NULL;                                                              \
		}                                                                                 \
		o = calloc(1, sizeof *o);                                                         \
		o->error_code = answer_code;                                                      \
		outputs_alive++;                                                                  \
		return o;                                                                         \
	}                                                                                         \
	static gboolean get_result(type *self, GError **error)                                    \
	{                                                                                         \
		if (!self) {                                                                      \
			critical(#get_result, "assertion 'self != NULL' failed");                 \
			return FALSE;                                                             \
		}                                                                                 \
		if (!self->error_code)                                                            \
			return TRUE;                                                              \
		set_error(error, self->error_code, "QMI protocol error (3): 'Internal'");         \
		return FALSE;                                                                     \
	}                                                                                         \
	static void unref(type *self)                                                             \
	{                                                                                         \
		if (!self) {                                                                      \
			critical(#unref, "assertion 'self != NULL' failed");                      \
			return;                                                                   \
		}                                                                                 \
		free(self);                                                                       \
		outputs_alive--;                                                                  \
	}

OUTPUT(QmiMessageWmsSetRoutesOutput, qmi_client_wms_set_routes_finish, qmi_message_wms_set_routes_output_get_result,
       qmi_message_wms_set_routes_output_unref)
OUTPUT(QmiMessageWmsSendAckOutput, qmi_client_wms_send_ack_finish, qmi_message_wms_send_ack_output_get_result,
       qmi_message_wms_send_ack_output_unref)
OUTPUT(QmiMessageWmsSetEventReportOutput, qmi_client_wms_set_event_report_finish,
       qmi_message_wms_set_event_report_output_get_result, qmi_message_wms_set_event_report_output_unref)

static void *input_new(gsize size)
{
	inputs_alive++;
	return calloc(1, size);
}

static void input_unref(void *input, const char *function)
{
	if (!input) {
		critical(function, "assertion 'self != NULL' failed");
		return;
	}
	free(input);
	inputs_alive--;
}

static QmiMessageWmsSetRoutesInput *qmi_message_wms_set_routes_input_new(void)
{
	return input_new(sizeof(QmiMessageWmsSetRoutesInput));
}

static gboolean qmi_message_wms_set_routes_input_set_route_list(QmiMessageWmsSetRoutesInput *self, GArray *routes,
								 GError **error)
{
	self->n = routes->len < 4 ? routes->len : 4;
	memcpy(self->routes, routes->data, self->n * sizeof self->routes[0]);
	return TRUE;
}

static void qmi_message_wms_set_routes_input_unref(QmiMessageWmsSetRoutesInput *self)
{
	input_unref(self, __func__);
}

static void qmi_client_wms_set_routes(QmiClientWms *client, QmiMessageWmsSetRoutesInput *input, guint timeout,
				      GCancellable *cancellable, GAsyncReadyCallback callback, gpointer user_data)
{
	request(SET_ROUTES, callback, user_data)->routes = *input;
}

static QmiMessageWmsSendAckInput *qmi_message_wms_send_ack_input_new(void)
{
	return input_new(sizeof(QmiMessageWmsSendAckInput));
}

static gboolean qmi_message_wms_send_ack_input_set_information(QmiMessageWmsSendAckInput *self, guint32 transaction_id,
								QmiWmsMessageProtocol message_protocol, gboolean success,
								GError **error)
{
	self->information = TRUE;
	self->transaction_id = transaction_id;
	self->protocol = message_protocol;
	self->success = success;
	return TRUE;
}

static gboolean qmi_message_wms_send_ack_input_set_sms_on_ims(QmiMessageWmsSendAckInput *self, gboolean value,
							       GError **error)
{
	self->sms_on_ims = value;
	return TRUE;
}

static void qmi_message_wms_send_ack_input_unref(QmiMessageWmsSendAckInput *self)
{
	input_unref(self, __func__);
}

static void qmi_client_wms_send_ack(QmiClientWms *client, QmiMessageWmsSendAckInput *input, guint timeout,
				    GCancellable *cancellable, GAsyncReadyCallback callback, gpointer user_data)
{
	request(SEND_ACK, callback, user_data)->ack = *input;
}

static QmiMessageWmsRawReadInput *qmi_message_wms_raw_read_input_new(void)
{
	return input_new(sizeof(QmiMessageWmsRawReadInput));
}

static gboolean qmi_message_wms_raw_read_input_set_message_memory_storage_id(QmiMessageWmsRawReadInput *self,
									      QmiWmsStorageType storage,
									      guint32 memory_index, GError **error)
{
	self->storage = storage;
	self->index = memory_index;
	return TRUE;
}

static gboolean qmi_message_wms_raw_read_input_set_message_mode(QmiMessageWmsRawReadInput *self, QmiWmsMessageMode mode,
								 GError **error)
{
	self->has_mode = TRUE;
	self->mode = mode;
	return TRUE;
}

static void qmi_message_wms_raw_read_input_unref(QmiMessageWmsRawReadInput *self)
{
	input_unref(self, __func__);
}

static void qmi_client_wms_raw_read(QmiClientWms *client, QmiMessageWmsRawReadInput *input, guint timeout,
				    GCancellable *cancellable, GAsyncReadyCallback callback, gpointer user_data)
{
	request(RAW_READ, callback, user_data)->read = *input;
}

typedef struct {
	int error_code;
	GArray *data;
} QmiMessageWmsRawReadOutput;

static GArray *pdu(guint len)
{
	GArray *a = g_array_sized_new(FALSE, FALSE, 1, len);
	guint8 b = 0x04;
	guint i;

	for (i = 0; i < len; i++)
		g_array_append_val(a, b);
	return a;
}

static QmiMessageWmsRawReadOutput *qmi_client_wms_raw_read_finish(QmiClientWms *client, GAsyncResult *res,
								  GError **error)
{
	QmiMessageWmsRawReadOutput *o;

	if (answer_code == TRANSPORT) {
		set_error(error, 4, "Transaction timed out");
		return NULL;
	}
	o = calloc(1, sizeof *o);
	o->error_code = answer_code;
	if (!answer_code)
		o->data = pdu(20);
	outputs_alive++;
	return o;
}

static gboolean qmi_message_wms_raw_read_output_get_result(QmiMessageWmsRawReadOutput *self, GError **error)
{
	if (!self->error_code)
		return TRUE;
	set_error(error, self->error_code, "QMI protocol error (3): 'Internal'");
	return FALSE;
}

static gboolean qmi_message_wms_raw_read_output_get_raw_message_data(QmiMessageWmsRawReadOutput *self,
								      QmiWmsMessageTagType *tag,
								      QmiWmsMessageFormat *format, GArray **data,
								      GError **error)
{
	*tag = QMI_WMS_MESSAGE_TAG_TYPE_MT_NOT_READ;
	*format = QMI_WMS_MESSAGE_FORMAT_GSM_WCDMA_POINT_TO_POINT;
	*data = self->data;
	return self->data != NULL;
}

static void qmi_message_wms_raw_read_output_unref(QmiMessageWmsRawReadOutput *self)
{
	if (self->data)
		g_array_unref(self->data);
	free(self);
	outputs_alive--;
}

typedef struct {
	gboolean transfer;
	QmiWmsAckIndicator ack;
	guint32 transaction_id;
	QmiWmsMessageFormat format;
	GArray *raw;
	gboolean has_ims;
	gboolean ims;
	gboolean stored;
	QmiWmsStorageType storage;
	guint32 index;
} QmiIndicationWmsEventReportOutput;

static gboolean qmi_indication_wms_event_report_output_get_transfer_route_mt_message(
	QmiIndicationWmsEventReportOutput *self, QmiWmsAckIndicator *ack, guint32 *transaction_id,
	QmiWmsMessageFormat *format, GArray **raw, GError **error)
{
	*ack = self->ack;
	*transaction_id = self->transaction_id;
	*format = self->format;
	*raw = self->raw;
	return self->transfer;
}

static gboolean qmi_indication_wms_event_report_output_get_sms_on_ims(QmiIndicationWmsEventReportOutput *self,
								       gboolean *value, GError **error)
{
	if (!self->has_ims)
		return FALSE;
	*value = self->ims;
	return TRUE;
}

static gboolean qmi_indication_wms_event_report_output_get_mt_message(QmiIndicationWmsEventReportOutput *self,
								       QmiWmsStorageType *storage, guint32 *index,
								       GError **error)
{
	*storage = self->storage;
	*index = self->index;
	return self->stored;
}

static gboolean qmi_indication_wms_event_report_output_get_message_mode(QmiIndicationWmsEventReportOutput *self,
									 QmiWmsMessageMode *mode, GError **error)
{
	return FALSE;
}

#define g_autoptr(t) __attribute__((cleanup(t##_autoptr_cleanup))) t *

static void GError_autoptr_cleanup(GError **p)
{
	if (*p)
		g_error_free(*p);
}

static void QmiMessageWmsSendAckInput_autoptr_cleanup(QmiMessageWmsSendAckInput **p)
{
	if (*p)
		qmi_message_wms_send_ack_input_unref(*p);
}

static void QmiMessageWmsSendAckOutput_autoptr_cleanup(QmiMessageWmsSendAckOutput **p)
{
	if (*p)
		qmi_message_wms_send_ack_output_unref(*p);
}

#include "sms.c"

/* ---- the scenarios */

static int failed;

static void check(int ok, const char *format, ...)
{
	va_list ap;

	if (ok)
		return;
	failed = 1;
	printf("FAIL: ");
	va_start(ap, format);
	vprintf(format, ap);
	va_end(ap);
	printf("\n");
}

/* A line said at the default level (m: message, w: warning) starting so. */
static void want_said(char level, const char *start)
{
	int i;

	for (i = 0; i < nsaid; i++)
		if (levels[i] == level && !strncmp(said[i], start, strlen(start)))
			return;
	check(0, "no %s \"%s...\"", level == 'w' ? "warning" : "message", start);
}

static void check_routes(int i, QmiWmsMessageClass first, QmiWmsMessageClass second, QmiWmsStorageType storage)
{
	const QmiMessageWmsSetRoutesInput *in = &requests[i].routes;
	QmiWmsMessageClass want[2] = { first, second };
	guint j;

	check(requests[i].kind == SET_ROUTES && in->n == 2, "request %d: not Set Routes of two routes", i);
	for (j = 0; j < 2 && j < in->n; j++)
		check(in->routes[j].message_type == QMI_WMS_MESSAGE_TYPE_POINT_TO_POINT &&
		      in->routes[j].message_class == want[j] && in->routes[j].storage == storage &&
		      in->routes[j].receipt_action == QMI_WMS_RECEIPT_ACTION_STORE_AND_NOTIFY,
		      "request %d, route %u: class %d to storage %d (action %d), want class %d to %d, stored and announced", i,
		      j, in->routes[j].message_class, in->routes[j].storage, in->routes[j].receipt_action, want[j], storage);
}

static void routes(const char *s)
{
	gboolean sim = !strcmp(s, "routes-sim");
	QmiWmsStorageType storage = sim ? QMI_WMS_STORAGE_TYPE_UIM : QMI_WMS_STORAGE_TYPE_NV;
	int i;

	messaging_set_default_storage((MMIfaceModemMessaging *)&the_modem, sim ? MM_SMS_STORAGE_SM : MM_SMS_STORAGE_ME,
				      NULL, NULL);
	check(nrequests == 2, "%d Set Routes requests, want 2 (classes 0 and 1, then 3 and none)", nrequests);
	if (nrequests > 0)
		check_routes(0, QMI_WMS_MESSAGE_CLASS_0, QMI_WMS_MESSAGE_CLASS_1, storage);
	if (nrequests > 1)
		check_routes(1, QMI_WMS_MESSAGE_CLASS_3, QMI_WMS_MESSAGE_CLASS_NONE, storage);
	for (i = 0; i < nrequests; i++)
		answer(i, i == 1 && !strcmp(s, "routes-refused") ? QMI_PROTOCOL_ERROR_INTERNAL : 0);
	check(ntasks == 1 && tasks[0].done && tasks[0].ok, "the default storage not set");
	if (!strcmp(s, "routes-refused"))
		want_said('w', "couldn't store messages of class 3 and none: QMI protocol error");
	else
		want_said('m', "messages of class 3 and none are stored and announced");
}

static void transfer(const char *s)
{
	QmiIndicationWmsEventReportOutput ind = { 0 };
	gboolean ims = !strcmp(s, "transfer-ims") || !strcmp(s, "transfer-ack-refused");

	unparsable = !strcmp(s, "transfer-unparsable");
	ind.transfer = TRUE;
	ind.ack = QMI_WMS_ACK_INDICATOR_SEND;
	ind.transaction_id = 7;
	ind.format = QMI_WMS_MESSAGE_FORMAT_GSM_WCDMA_POINT_TO_POINT;
	ind.raw = pdu(23);
	ind.has_ims = ims;
	ind.ims = ims;
	messaging_event_report_indication_cb((QmiClientNas *)&the_client, &ind, &the_modem);
	want_said('m', ims ? "new MT message handed over unstored over IMS (3GPP, 23 bytes, acknowledgement needed)" :
			     "new MT message handed over unstored (3GPP, 23 bytes, acknowledgement needed)");
	check(nrequests == 1 && requests[0].kind == SEND_ACK, "%d requests, want one Send Ack", nrequests);
	if (nrequests == 1 && requests[0].kind == SEND_ACK) {
		const QmiMessageWmsSendAckInput *a = &requests[0].ack;

		check(a->information && a->transaction_id == 7 && a->protocol == QMI_WMS_MESSAGE_PROTOCOL_WCDMA && a->success,
		      "Send Ack: transaction %u, protocol %d, success %d", a->transaction_id, a->protocol, a->success);
		check(a->sms_on_ims == ims, "Send Ack: SMS on IMS %d, want %d", a->sms_on_ims, ims);
		answer(0, !strcmp(s, "transfer-ack-refused") ? QMI_PROTOCOL_ERROR_INTERNAL : 0);
		if (!strcmp(s, "transfer-ack-refused"))
			want_said('w', "couldn't acknowledge MT message: QMI protocol error");
		else
			want_said('m', "MT message acknowledged");
	}
	if (unparsable) {
		want_said('w', "error parsing PDU");
		check(!taken, "an unparsable message taken");
	} else
		check(taken == 1 && taken_state == MM_SMS_STATE_RECEIVED && taken_storage == MM_SMS_STORAGE_UNKNOWN &&
			      parsed_transfer_route,
		      "the message not taken as received and unstored (taken %d, state %d, storage %d)", taken, taken_state,
		      taken_storage);
	g_array_unref(ind.raw);
}

static void stored(const char *s)
{
	QmiIndicationWmsEventReportOutput ind = { 0 };

	ind.stored = TRUE;
	ind.storage = QMI_WMS_STORAGE_TYPE_NV;
	ind.index = 3;
	messaging_event_report_indication_cb((QmiClientNas *)&the_client, &ind, &the_modem);
	want_said('m', "new MT message stored in me at index 3");
	check(nrequests == 1 && requests[0].kind == RAW_READ, "%d requests, want one Raw Read", nrequests);
	if (nrequests != 1 || requests[0].kind != RAW_READ)
		return;
	check(requests[0].read.storage == QMI_WMS_STORAGE_TYPE_NV && requests[0].read.index == 3,
	      "Raw Read of storage %d index %u, want nv 3", requests[0].read.storage, requests[0].read.index);
	answer(0, !strcmp(s, "stored-unreadable") ? QMI_PROTOCOL_ERROR_INTERNAL : 0);
	if (!strcmp(s, "stored-unreadable")) {
		want_said('w', "couldn't read MT message: QMI protocol error");
		check(!taken, "a message taken");
	} else
		check(taken == 1 && taken_state == MM_SMS_STATE_RECEIVED && taken_storage == MM_SMS_STORAGE_ME &&
			      !parsed_transfer_route,
		      "the message not taken as received in me (taken %d, state %d, storage %d)", taken, taken_state,
		      taken_storage);
}

static void indications(const char *s)
{
	EnableMessagingUnsolicitedEventsContext ctx = { TRUE };
	GTask *task = g_task_new(&the_modem, NULL, NULL, NULL);
	gboolean refused = !strcmp(s, "indications-refused");

	task->data = &ctx;
	answer_code = refused ? QMI_PROTOCOL_ERROR_INTERNAL : 0;
	ser_messaging_indicator_ready((QmiClientWms *)&the_client, NULL, task);
	if (refused)
		want_said('w', "couldn't enable new MT message indications: QMI protocol error");
	else
		want_said('m', "new MT message indications enabled");
	check(task->done && task->ok, "the enabling of messaging failed");
}

int main(int argc, char **argv)
{
	const char *s = argc > 1 ? argv[1] : "";
	int i;

	setvbuf(stdout, NULL, _IONBF, 0);
	if (!strncmp(s, "routes", 6))
		routes(s);
	else if (!strncmp(s, "transfer-", 9))
		transfer(s);
	else if (!strncmp(s, "stored", 6))
		stored(s);
	else if (!strcmp(s, "no-mt")) {
		QmiIndicationWmsEventReportOutput ind = { 0 };

		messaging_event_report_indication_cb((QmiClientNas *)&the_client, &ind, &the_modem);
		want_said('m', "WMS event report without an MT message");
		check(!nrequests, "%d requests for an event report with no message", nrequests);
	} else if (!strncmp(s, "indications", 11))
		indications(s);
	else {
		fprintf(stderr, "usage: %s routes|routes-refused|routes-sim|transfer-ims|transfer-ack-refused|"
				"transfer-unparsable|stored|stored-unreadable|no-mt|indications|indications-refused\n",
			argv[0]);
		return 2;
	}

	for (i = 0; i < ntasks; i++)
		if (tasks[i].error)
			g_error_free(tasks[i].error);
	check(!parent_used, "the AT fallback taken");
	check(!wrong_object, "%d lines or parses on another object than the modem", wrong_object);
	check(!criticals, "%d GLib criticals", criticals);
	check(!refs, "%d references left (the modem, the client, a task)", refs);
	check(!errors_alive && !inputs_alive && !outputs_alive && !arrays_alive && !slices_alive && !parts_alive,
	      "never freed: %d errors, %d inputs, %d outputs, %d arrays, %d slices, %d parts", errors_alive, inputs_alive,
	      outputs_alive, arrays_alive, slices_alive, parts_alive);
	if (!failed)
		printf("%s: %d lines said, %d requests, nothing left\n", s, nsaid, nrequests);
	return failed;
}
