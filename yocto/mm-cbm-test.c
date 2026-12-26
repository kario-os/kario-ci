/* ModemManager's cell broadcast receive path on QMI modems
 * (src/mm-broadband-modem-qmi.c: the CellBroadcast interface's WMS event
 * report handler next to Messaging's, the load and the setting of the
 * channels and the activation at enable, with the layer's 0032 to 0041), as
 * mm-cbm-test.py cuts it out of the patched source, built with
 * AddressSanitizer against stand-ins for GLib, libqmi and the rest of
 * ModemManager. The modem:
 *
 *   broadcast             a page handed over, waiting for its
 *                         acknowledgement: acknowledged once, taken by
 *                         CellBroadcast alone
 *   broadcast-unparsable  one whose PDU does not parse
 *   message-ims           a message handed over over IMS, CellBroadcast's
 *                         handler first (as after a disable): acknowledged
 *                         once, over IMS, taken by Messaging alone
 *   channels              its channel list: two ranges selected, one not
 *   channels-refused      the list refused
 *   channels-none         the answer without the list
 *   channels-reversed     a selected range that ends before it starts
 *   channels-enabled      enabled (broadcasts activated) and registered,
 *                         then SetChannels: Set Broadcast Config, then once
 *                         it is answered Set Broadcast Activation, the call
 *                         ending with the activation's answer
 *   channels-activation-refused
 *                         enabled, the activation refused: the call fails
 *                         with the modem's error
 *   channels-disabled     SetChannels before the modem is enabled: the
 *                         config alone (enabling activates)
 *   channels-config-refused
 *                         enabled, the config refused: the call fails,
 *                         nothing activated
 *
 * Each must say what happened at the default level (a message or a warning:
 * a debug line alone is not seen), on the modem's log object, end the load
 * it was given, and free each error, input and output it was given or made,
 * holding no reference after.
 */
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef int gboolean;
typedef unsigned int guint;
typedef unsigned int guint32;
typedef unsigned short guint16;
typedef unsigned char guint8;
typedef unsigned long gsize;
typedef void *gpointer;
typedef unsigned int GQuark;
typedef void (*GDestroyNotify)(gpointer data);
#define TRUE 1
#define FALSE 0
#define G_MAXUINT 0xffffffffU
#define G_MAXUINT16 0xffff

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
	gboolean done;
	GError *error;
	gboolean value;
	gpointer pointer;
	GDestroyNotify destroy;
} GTask;

typedef enum { QMI_WMS_STORAGE_TYPE_UIM = 0, QMI_WMS_STORAGE_TYPE_NV = 1, QMI_WMS_STORAGE_TYPE_NONE = -1 } QmiWmsStorageType;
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
typedef enum {
	MM_CBM_STATE_UNKNOWN,
	MM_CBM_STATE_RECEIVING,
	MM_CBM_STATE_RECEIVED,
} MMCbmState;
typedef enum {
	MM_MODEM_STATE_FAILED = -1,
	MM_MODEM_STATE_UNKNOWN = 0,
	MM_MODEM_STATE_INITIALIZING = 1,
	MM_MODEM_STATE_LOCKED = 2,
	MM_MODEM_STATE_DISABLED = 3,
	MM_MODEM_STATE_DISABLING = 4,
	MM_MODEM_STATE_ENABLING = 5,
	MM_MODEM_STATE_ENABLED = 6,
	MM_MODEM_STATE_SEARCHING = 7,
	MM_MODEM_STATE_REGISTERED = 8,
} MMModemState;
#define MM_IFACE_MODEM_STATE "iface-modem-state"
#define SMS_PART_INVALID_INDEX G_MAXUINT
#define MM_BASE_SMS_DEFAULT_SEND_TIMEOUT (5 * 60)
#define MM_CORE_ERROR 2
#define MM_CORE_ERROR_FAILED 0

typedef struct _QmiClient QmiClient;
typedef struct _QmiClientWms QmiClientWms;
typedef struct _QmiClientNas QmiClientNas;
typedef struct _MMSharedQmi MMSharedQmi;
typedef enum { QMI_SERVICE_WMS = 5 } QmiService;
typedef struct _MMIfaceModemMessaging MMIfaceModemMessaging;
typedef struct _MMIfaceModemCellBroadcast MMIfaceModemCellBroadcast;
typedef struct {
	gboolean cell_broadcast_fallback_at_only;
} MMBroadbandModemQmiPrivate;
typedef struct {
	MMBroadbandModemQmiPrivate *priv;
} MMBroadbandModemQmi;
typedef struct {
	int unused;
} MMSmsPart;
typedef struct {
	int unused;
} MMCbmPart;
typedef struct {
	guint start;
	guint end;
} MMCellBroadcastChannels;

#define MM_BROADBAND_MODEM_QMI(o) ((MMBroadbandModemQmi *)(o))
#define MM_IFACE_MODEM_MESSAGING(o) ((MMIfaceModemMessaging *)(o))
#define MM_IFACE_MODEM_CELL_BROADCAST(o) ((MMIfaceModemCellBroadcast *)(o))
#define QMI_CLIENT_WMS(o) ((QmiClientWms *)(o))
#define MM_SHARED_QMI(o) ((MMSharedQmi *)(o))
#define G_TASK(o) ((GTask *)(o))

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
static MMModemState modem_state;

static void critical(const char *function, const char *what)
{
	criticals++;
	printf("GLib CRITICAL: %s: %s\n", function, what);
}

/* ---- GLib */

static GError *error_new(int code, const char *message)
{
	GError *e = malloc(sizeof *e);

	e->domain = 1;
	e->code = code;
	e->message = strdup(message);
	errors_alive++;
	return e;
}

static void set_error(GError **error, int code, const char *message)
{
	if (!error)
		return;
	if (*error)
		critical("g_set_error", "GError set over the top of a previous GError");
	*error = error_new(code, message);
}

static GError *g_error_new(GQuark domain, int code, const char *format, ...)
{
	char message[256];
	va_list ap;

	va_start(ap, format);
	vsnprintf(message, sizeof message, format, ap);
	va_end(ap);
	return error_new(code, message);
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

#define g_array_new(zero_terminated, clear, elt_size) g_array_sized_new(zero_terminated, clear, elt_size, 0)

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

#define g_steal_pointer(pp)                    \
	({                                     \
		__typeof__(*(pp)) _p = *(pp);  \
		*(pp) = NULL;                  \
		_p;                            \
	})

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

static void g_object_get(void *object, const char *first_property, ...)
{
	const char *name;
	va_list ap;

	if (object != &the_modem)
		wrong_object++;
	va_start(ap, first_property);
	for (name = first_property; name; name = va_arg(ap, const char *)) {
		if (strcmp(name, MM_IFACE_MODEM_STATE)) {
			critical(__func__, "a property the stand-in does not have");
			break;
		}
		*va_arg(ap, MMModemState *) = modem_state;
	}
	va_end(ap);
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

static void task_return(GTask *task, const char *function)
{
	if (task->done)
		critical(function, "the task returned twice");
	task->done = TRUE;
}

static void g_task_return_error(GTask *task, GError *error)
{
	if (!error) {
		critical(__func__, "assertion 'error != NULL' failed");
		return;
	}
	task_return(task, __func__);
	task->error = error;
}

static void g_task_return_new_error(GTask *task, GQuark domain, int code, const char *format, ...)
{
	char message[256];
	va_list ap;

	va_start(ap, format);
	vsnprintf(message, sizeof message, format, ap);
	va_end(ap);
	task_return(task, __func__);
	task->error = error_new(code, message);
}

static void g_task_return_pointer(GTask *task, gpointer result, GDestroyNotify destroy)
{
	task_return(task, __func__);
	task->pointer = result;
	task->destroy = destroy;
}

static gpointer g_task_propagate_pointer(GTask *task, GError **error)
{
	gpointer p = task->pointer;

	if (task->error) {
		*error = task->error;
		task->error = NULL;
		return NULL;
	}
	task->pointer = NULL;
	return p;
}

static void g_task_return_boolean(GTask *task, gboolean result)
{
	task_return(task, __func__);
	task->value = result;
}

static gboolean g_task_propagate_boolean(GTask *task, GError **error)
{
	if (task->error) {
		*error = task->error;
		task->error = NULL;
		return FALSE;
	}
	return task->value;
}

static gpointer g_task_get_source_object(GTask *task)
{
	return task->source;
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
	GArray *(*load_channels_finish)(MMIfaceModemCellBroadcast *self, GAsyncResult *res, GError **error);
	void (*set_channels)(MMIfaceModemCellBroadcast *self, GArray *channels, GAsyncReadyCallback callback,
			     gpointer user_data);
	gboolean (*set_channels_finish)(MMIfaceModemCellBroadcast *self, GAsyncResult *res, GError **error);
} MMIfaceModemCellBroadcastInterface;

static GArray *parent_load_channels_finish(MMIfaceModemCellBroadcast *self, GAsyncResult *res, GError **error)
{
	parent_used++;
	return NULL;
}

static void parent_set_channels(MMIfaceModemCellBroadcast *self, GArray *channels, GAsyncReadyCallback callback,
				gpointer user_data)
{
	parent_used++;
}

static gboolean parent_set_channels_finish(MMIfaceModemCellBroadcast *self, GAsyncResult *res, GError **error)
{
	parent_used++;
	return FALSE;
}

static MMIfaceModemCellBroadcastInterface parent = {
	.load_channels_finish = parent_load_channels_finish,
	.set_channels = parent_set_channels,
	.set_channels_finish = parent_set_channels_finish,
};
static MMIfaceModemCellBroadcastInterface *iface_modem_cell_broadcast_parent = &parent;

static gboolean mm_shared_qmi_ensure_client(MMSharedQmi *self, QmiService service, QmiClient **o_client,
					    GAsyncReadyCallback callback, gpointer user_data)
{
	if ((void *)self != &the_modem)
		wrong_object++;
	*o_client = (QmiClient *)&the_client;
	return TRUE;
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

static MMCbmState mm_cbm_state_from_qmi_message_tag(QmiWmsMessageTagType tag)
{
	switch (tag) {
	case QMI_WMS_MESSAGE_TAG_TYPE_MT_READ:
	case QMI_WMS_MESSAGE_TAG_TYPE_MT_NOT_READ:
		return MM_CBM_STATE_RECEIVED;
	default:
		return MM_CBM_STATE_UNKNOWN;
	}
}

static gboolean unparsable;
static int sms_taken, cbm_taken;
static MMCbmState cbm_taken_state;

static MMSmsPart *mm_sms_part_3gpp_new_from_binary_pdu(guint index, const guint8 *pdu, gsize pdu_len, gpointer log_object,
						       gboolean transfer_route, GError **error)
{
	if (log_object != &the_modem)
		wrong_object++;
	parts_alive++;
	return calloc(1, sizeof(MMSmsPart));
}

static MMSmsPart *mm_sms_part_cdma_new_from_binary_pdu(guint index, const guint8 *pdu, gsize pdu_len, gpointer log_object,
						       GError **error)
{
	parts_alive++;
	return calloc(1, sizeof(MMSmsPart));
}

static gboolean mm_iface_modem_messaging_take_part(MMIfaceModemMessaging *self, MMSmsPart *part, MMSmsState state,
						   MMSmsStorage storage)
{
	sms_taken++;
	free(part);
	parts_alive--;
	return TRUE;
}

static MMCbmPart *mm_cbm_part_new_from_binary_pdu(const guint8 *pdu, gsize pdu_len, gpointer log_object, GError **error)
{
	if (log_object != &the_modem)
		wrong_object++;
	if (unparsable) {
		set_error(error, MM_CORE_ERROR_FAILED, "Unhandled cbm message encoding: 0x54");
		return NULL;
	}
	parts_alive++;
	return calloc(1, sizeof(MMCbmPart));
}

static gboolean mm_iface_modem_cell_broadcast_take_part(MMIfaceModemCellBroadcast *self, MMCbmPart *part,
							MMCbmState state)
{
	cbm_taken++;
	cbm_taken_state = state;
	free(part);
	parts_alive--;
	return TRUE;
}

/* ---- libqmi: the requests, which the modem answers later (answer()) */

enum { SEND_ACK, RAW_READ, SET_BROADCAST_CONFIG, SET_BROADCAST_ACTIVATION };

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
	guint16 start;
	guint16 end;
	gboolean selected;
} QmiMessageWmsSetBroadcastConfigInputChannelsElement;

typedef struct {
	gboolean has_mode;
	QmiWmsMessageMode mode;
	guint nchannels;
	QmiMessageWmsSetBroadcastConfigInputChannelsElement channels[4];
} QmiMessageWmsSetBroadcastConfigInput;

typedef struct {
	gboolean has_activation;
	QmiWmsMessageMode mode;
	gboolean activate;
} QmiMessageWmsSetBroadcastActivationInput;

typedef struct {
	int kind;
	GAsyncReadyCallback callback;
	gpointer user_data;
	QmiMessageWmsSendAckInput ack;
	QmiMessageWmsRawReadInput read;
	QmiMessageWmsSetBroadcastConfigInput config;
	QmiMessageWmsSetBroadcastActivationInput activation;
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

typedef struct {
	int error_code;
} QmiMessageWmsSendAckOutput;

static QmiMessageWmsSendAckOutput *qmi_client_wms_send_ack_finish(QmiClientWms *client, GAsyncResult *res,
								  GError **error)
{
	QmiMessageWmsSendAckOutput *o;

	if (answer_code == TRANSPORT) {
		set_error(error, 4, "Transaction timed out");
		return NULL;
	}
	o = calloc(1, sizeof *o);
	o->error_code = answer_code;
	outputs_alive++;
	return o;
}

static gboolean qmi_message_wms_send_ack_output_get_result(QmiMessageWmsSendAckOutput *self, GError **error)
{
	if (!self->error_code)
		return TRUE;
	set_error(error, self->error_code, "QMI protocol error (3): 'Internal'");
	return FALSE;
}

static void qmi_message_wms_send_ack_output_unref(QmiMessageWmsSendAckOutput *self)
{
	free(self);
	outputs_alive--;
}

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
	guint16 start;
	guint16 end;
	gboolean selected;
} QmiMessageWmsGetBroadcastConfigOutputConfigChannelsElement;

typedef struct {
	int error_code;
	GArray *config;
} QmiMessageWmsGetBroadcastConfigOutput;

/* The ranges the modem answers with, none for an answer without them. */
static QmiMessageWmsGetBroadcastConfigOutputConfigChannelsElement config[4];
static int nconfig;

static QmiMessageWmsGetBroadcastConfigOutput *qmi_client_wms_get_broadcast_config_finish(QmiClientWms *client,
											GAsyncResult *res,
											GError **error)
{
	QmiMessageWmsGetBroadcastConfigOutput *o;

	if (answer_code == TRANSPORT) {
		set_error(error, 4, "Transaction timed out");
		return NULL;
	}
	o = calloc(1, sizeof *o);
	o->error_code = answer_code;
	if (!answer_code && nconfig) {
		o->config = g_array_sized_new(FALSE, FALSE, sizeof config[0], nconfig);
		g_array_append_vals(o->config, config, nconfig);
	}
	outputs_alive++;
	return o;
}

static gboolean qmi_message_wms_get_broadcast_config_output_get_result(QmiMessageWmsGetBroadcastConfigOutput *self,
									GError **error)
{
	if (!self->error_code)
		return TRUE;
	set_error(error, self->error_code, "QMI protocol error (3): 'Internal'");
	return FALSE;
}

static gboolean qmi_message_wms_get_broadcast_config_output_get_config(QmiMessageWmsGetBroadcastConfigOutput *self,
									gboolean *activated, GArray **channels,
									GError **error)
{
	if (!self->config) {
		set_error(error, 1, "Field 'Config' was not found in the message");
		return FALSE;
	}
	*activated = TRUE;
	*channels = self->config;
	return TRUE;
}

static void qmi_message_wms_get_broadcast_config_output_unref(QmiMessageWmsGetBroadcastConfigOutput *self)
{
	if (self->config)
		g_array_unref(self->config);
	free(self);
	outputs_alive--;
}

static QmiMessageWmsSetBroadcastConfigInput *qmi_message_wms_set_broadcast_config_input_new(void)
{
	return input_new(sizeof(QmiMessageWmsSetBroadcastConfigInput));
}

static gboolean qmi_message_wms_set_broadcast_config_input_set_message_mode(QmiMessageWmsSetBroadcastConfigInput *self,
									     QmiWmsMessageMode mode, GError **error)
{
	self->has_mode = TRUE;
	self->mode = mode;
	return TRUE;
}

static gboolean qmi_message_wms_set_broadcast_config_input_set_channels(QmiMessageWmsSetBroadcastConfigInput *self,
									 GArray *channels, GError **error)
{
	guint i;

	self->nchannels = channels->len;
	for (i = 0; i < channels->len && i < 4; i++)
		self->channels[i] =
			g_array_index(channels, QmiMessageWmsSetBroadcastConfigInputChannelsElement, i);
	return TRUE;
}

static void qmi_message_wms_set_broadcast_config_input_unref(QmiMessageWmsSetBroadcastConfigInput *self)
{
	input_unref(self, __func__);
}

static void qmi_client_wms_set_broadcast_config(QmiClientWms *client, QmiMessageWmsSetBroadcastConfigInput *input,
						guint timeout, GCancellable *cancellable, GAsyncReadyCallback callback,
						gpointer user_data)
{
	request(SET_BROADCAST_CONFIG, callback, user_data)->config = *input;
}

typedef struct {
	int error_code;
} QmiMessageWmsSetBroadcastConfigOutput;

static QmiMessageWmsSetBroadcastConfigOutput *qmi_client_wms_set_broadcast_config_finish(QmiClientWms *client,
											GAsyncResult *res,
											GError **error)
{
	QmiMessageWmsSetBroadcastConfigOutput *o;

	if (answer_code == TRANSPORT) {
		set_error(error, 4, "Transaction timed out");
		return NULL;
	}
	o = calloc(1, sizeof *o);
	o->error_code = answer_code;
	outputs_alive++;
	return o;
}

static gboolean qmi_message_wms_set_broadcast_config_output_get_result(QmiMessageWmsSetBroadcastConfigOutput *self,
									GError **error)
{
	if (!self->error_code)
		return TRUE;
	set_error(error, self->error_code, "QMI protocol error (3): 'Internal'");
	return FALSE;
}

static void qmi_message_wms_set_broadcast_config_output_unref(QmiMessageWmsSetBroadcastConfigOutput *self)
{
	free(self);
	outputs_alive--;
}

static QmiMessageWmsSetBroadcastActivationInput *qmi_message_wms_set_broadcast_activation_input_new(void)
{
	return input_new(sizeof(QmiMessageWmsSetBroadcastActivationInput));
}

static gboolean
qmi_message_wms_set_broadcast_activation_input_set_activation(QmiMessageWmsSetBroadcastActivationInput *self,
							      QmiWmsMessageMode mode, gboolean activate, GError **error)
{
	self->has_activation = TRUE;
	self->mode = mode;
	self->activate = activate;
	return TRUE;
}

static void qmi_message_wms_set_broadcast_activation_input_unref(QmiMessageWmsSetBroadcastActivationInput *self)
{
	input_unref(self, __func__);
}

static void qmi_client_wms_set_broadcast_activation(QmiClientWms *client,
						    QmiMessageWmsSetBroadcastActivationInput *input, guint timeout,
						    GCancellable *cancellable, GAsyncReadyCallback callback,
						    gpointer user_data)
{
	request(SET_BROADCAST_ACTIVATION, callback, user_data)->activation = *input;
}

typedef struct {
	int error_code;
} QmiMessageWmsSetBroadcastActivationOutput;

static QmiMessageWmsSetBroadcastActivationOutput *
qmi_client_wms_set_broadcast_activation_finish(QmiClientWms *client, GAsyncResult *res, GError **error)
{
	QmiMessageWmsSetBroadcastActivationOutput *o;

	if (answer_code == TRANSPORT) {
		set_error(error, 4, "Transaction timed out");
		return NULL;
	}
	o = calloc(1, sizeof *o);
	o->error_code = answer_code;
	outputs_alive++;
	return o;
}

static gboolean
qmi_message_wms_set_broadcast_activation_output_get_result(QmiMessageWmsSetBroadcastActivationOutput *self,
							   GError **error)
{
	if (!self->error_code)
		return TRUE;
	set_error(error, self->error_code, "QMI protocol error (3): 'Internal'");
	return FALSE;
}

static void qmi_message_wms_set_broadcast_activation_output_unref(QmiMessageWmsSetBroadcastActivationOutput *self)
{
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

static void GArray_autoptr_cleanup(GArray **p)
{
	if (*p)
		g_array_unref(*p);
}

static void GTask_autoptr_cleanup(GTask **p)
{
	if (*p)
		g_object_unref(*p);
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

static void QmiMessageWmsGetBroadcastConfigOutput_autoptr_cleanup(QmiMessageWmsGetBroadcastConfigOutput **p)
{
	if (*p)
		qmi_message_wms_get_broadcast_config_output_unref(*p);
}

static void QmiMessageWmsSetBroadcastConfigInput_autoptr_cleanup(QmiMessageWmsSetBroadcastConfigInput **p)
{
	if (*p)
		qmi_message_wms_set_broadcast_config_input_unref(*p);
}

static void QmiMessageWmsSetBroadcastConfigOutput_autoptr_cleanup(QmiMessageWmsSetBroadcastConfigOutput **p)
{
	if (*p)
		qmi_message_wms_set_broadcast_config_output_unref(*p);
}

static void QmiMessageWmsSetBroadcastActivationInput_autoptr_cleanup(QmiMessageWmsSetBroadcastActivationInput **p)
{
	if (*p)
		qmi_message_wms_set_broadcast_activation_input_unref(*p);
}

static void QmiMessageWmsSetBroadcastActivationOutput_autoptr_cleanup(QmiMessageWmsSetBroadcastActivationOutput **p)
{
	if (*p)
		qmi_message_wms_set_broadcast_activation_output_unref(*p);
}

#include "cbm.c"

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

static void not_said(const char *start)
{
	int i;

	for (i = 0; i < nsaid; i++)
		check(strncmp(said[i], start, strlen(start)), "said \"%s\"", said[i]);
}

static void no_warning(void)
{
	int i;

	for (i = 0; i < nsaid; i++)
		check(levels[i] != 'w', "warned \"%s\"", said[i]);
}

/* An event report as both handlers get it, CellBroadcast's first: its
 * handler stays connected across a disable, Messaging's is connected again
 * as the modem is enabled. */
static void event_report(QmiIndicationWmsEventReportOutput *ind)
{
	cell_broadcast_event_report_indication_cb((QmiClientNas *)&the_client, ind, &the_modem);
	messaging_event_report_indication_cb((QmiClientNas *)&the_client, ind, &the_modem);
}

static void broadcast(const char *s)
{
	QmiIndicationWmsEventReportOutput ind = { 0 };
	int i;

	unparsable = !strcmp(s, "broadcast-unparsable");
	ind.transfer = TRUE;
	ind.ack = unparsable ? QMI_WMS_ACK_INDICATOR_DO_NOT_SEND : QMI_WMS_ACK_INDICATOR_SEND;
	ind.transaction_id = 9;
	ind.format = QMI_WMS_MESSAGE_FORMAT_GSM_WCDMA_BROADCAST;
	ind.raw = pdu(88);
	event_report(&ind);
	not_said("new MT message");
	if (unparsable) {
		want_said('m', "new cell broadcast page (88 bytes, no acknowledgement needed)");
		want_said('w', "couldn't parse cell broadcast page: Unhandled cbm message encoding: 0x54");
		check(!nrequests, "%d requests for a page that needs no acknowledgement", nrequests);
		check(!cbm_taken, "an unparsable page taken");
	} else {
		want_said('m', "new cell broadcast page (88 bytes, acknowledgement needed)");
		no_warning();
		check(nrequests == 1 && requests[0].kind == SEND_ACK, "%d requests, want one Send Ack", nrequests);
		if (nrequests > 0 && requests[0].kind == SEND_ACK) {
			const QmiMessageWmsSendAckInput *a = &requests[0].ack;

			check(a->information && a->transaction_id == 9 && a->protocol == QMI_WMS_MESSAGE_PROTOCOL_WCDMA &&
				      a->success && !a->sms_on_ims,
			      "Send Ack: transaction %u, protocol %d, success %d, SMS on IMS %d", a->transaction_id,
			      a->protocol, a->success, a->sms_on_ims);
		}
		check(cbm_taken == 1 && cbm_taken_state == MM_CBM_STATE_RECEIVED,
		      "the page not taken as received (taken %d, state %d)", cbm_taken, cbm_taken_state);
	}
	check(!sms_taken, "the page taken as an SMS too");
	for (i = 0; i < nrequests; i++)
		answer(i, 0);
	g_array_unref(ind.raw);
}

static void message_ims(void)
{
	QmiIndicationWmsEventReportOutput ind = { 0 };
	int i;

	ind.transfer = TRUE;
	ind.ack = QMI_WMS_ACK_INDICATOR_SEND;
	ind.transaction_id = 7;
	ind.format = QMI_WMS_MESSAGE_FORMAT_GSM_WCDMA_POINT_TO_POINT;
	ind.raw = pdu(23);
	ind.has_ims = TRUE;
	ind.ims = TRUE;
	event_report(&ind);
	want_said('m', "new MT message handed over unstored over IMS (3GPP, 23 bytes, acknowledgement needed)");
	not_said("new cell broadcast page");
	check(nrequests == 1 && requests[0].kind == SEND_ACK, "%d requests, want one Send Ack", nrequests);
	for (i = 0; i < nrequests; i++) {
		const QmiMessageWmsSendAckInput *a = &requests[i].ack;

		check(requests[i].kind == SEND_ACK && a->transaction_id == 7 && a->sms_on_ims,
		      "request %d: Send Ack of transaction %u, SMS on IMS %d, want 7 over IMS", i, a->transaction_id,
		      a->sms_on_ims);
	}
	for (i = 0; i < nrequests; i++)
		answer(i, 0);
	want_said('m', "MT message acknowledged");
	check(sms_taken == 1, "the message taken %d times, want once", sms_taken);
	check(!cbm_taken, "the message taken as a cell broadcast");
	g_array_unref(ind.raw);
}

static void channels(const char *s)
{
	QmiMessageWmsGetBroadcastConfigOutputConfigChannelsElement ranges[] = {
		{ 4352, 4354, TRUE }, { 1000, 1999, FALSE }, { 4370, 4370, TRUE }, { 4400, 4370, TRUE },
	};
	GTask *task = g_task_new(&the_modem, NULL, NULL, NULL);
	GError *error = NULL;
	GArray *got = NULL;

	answer_code = !strcmp(s, "channels-refused") ? QMI_PROTOCOL_ERROR_INTERNAL : 0;
	nconfig = !strcmp(s, "channels-none") ? 0 : !strcmp(s, "channels-reversed") ? 4 : 3;
	memcpy(config, ranges, sizeof ranges);
	cell_broadcast_get_broadcast_config_ready((QmiClientWms *)&the_client, NULL, (gpointer *)task);
	check(task->done, "the load never ended (the modem never ends enabling)");
	if (!task->done)
		return;
	got = cell_broadcast_load_channels_finish((MMIfaceModemCellBroadcast *)&the_modem, (GAsyncResult *)task, &error);
	if (!strcmp(s, "channels")) {
		check(got && got->len == 2, "%u channel ranges, want 2", got ? got->len : 0);
		if (got && got->len == 2) {
			MMCellBroadcastChannels a = g_array_index(got, MMCellBroadcastChannels, 0);
			MMCellBroadcastChannels b = g_array_index(got, MMCellBroadcastChannels, 1);

			check(a.start == 4352 && a.end == 4354 && b.start == 4370 && b.end == 4370,
			      "channels %u-%u, %u-%u, want 4352-4354, 4370-4370", a.start, a.end, b.start, b.end);
		}
	} else {
		const char *want = !strcmp(s, "channels-refused") ? "Couldn't get cbs channels: QMI protocol error" :
				   !strcmp(s, "channels-none") ? "Couldn't get retrieve cbs channels: Field 'Config'" :
								 "Couldn't parse channel interval '4400-4370'";

		check(!got, "channels loaded");
		check(error && !strncmp(error->message, want, strlen(want)), "the load's error \"%s\", want \"%s...\"",
		      error ? error->message : "(none)", want);
	}
	if (got)
		g_array_unref(got);
	if (error)
		g_error_free(error);
}

/* SetChannels as phone-telephonyd asks for it: ETWS and CMAS / EU-Alert. */
static void set_channels(const char *s)
{
	MMCellBroadcastChannels ranges[] = { { 4352, 4359 }, { 4370, 4400 } };
	gboolean enabled = strcmp(s, "channels-disabled") != 0;
	gboolean activated = !strcmp(s, "channels-enabled") || !strcmp(s, "channels-activation-refused");
	const char *want = !strcmp(s, "channels-config-refused")     ? "Couldn't set cbs channels: QMI protocol error" :
			   !strcmp(s, "channels-activation-refused") ? "Couldn't enable Cell Broadcasts: QMI protocol error" :
								       NULL;
	GArray *channels = g_array_new(FALSE, FALSE, sizeof(MMCellBroadcastChannels));
	GError *error = NULL;
	GTask *task;
	gboolean ok;
	int first;

	g_array_append_vals(channels, ranges, 2);
	modem_state = MM_MODEM_STATE_DISABLED;
	if (enabled) {
		modem_state = MM_MODEM_STATE_ENABLING;
		cell_broadcast_enable_unsolicited_events((MMIfaceModemCellBroadcast *)&the_modem, NULL, NULL);
		task = &tasks[ntasks - 1];
		check(nrequests == 1 && requests[0].kind == SET_BROADCAST_ACTIVATION,
		      "enabling: %d requests, want one Set Broadcast Activation", nrequests);
		if (nrequests > 0)
			answer(0, 0);
		ok = task->done &&
		     cell_broadcast_enable_unsolicited_events_finish((MMIfaceModemCellBroadcast *)&the_modem,
								     (GAsyncResult *)task, &error);
		check(ok, "enabling did not activate broadcasts: %s", error ? error->message : "(no error)");
		if (error)
			g_error_free(error);
		error = NULL;
		modem_state = !strcmp(s, "channels-enabled") ? MM_MODEM_STATE_REGISTERED : MM_MODEM_STATE_ENABLED;
	}

	first = nrequests;
	cell_broadcast_set_channels((MMIfaceModemCellBroadcast *)&the_modem, channels, NULL, NULL);
	task = &tasks[ntasks - 1];
	check(nrequests == first + 1 && requests[first].kind == SET_BROADCAST_CONFIG,
	      "%d requests, want one Set Broadcast Config", nrequests - first);
	if (nrequests != first + 1 || requests[first].kind != SET_BROADCAST_CONFIG) {
		g_array_unref(channels);
		return;
	}
	{
		const QmiMessageWmsSetBroadcastConfigInput *c = &requests[first].config;

		check(c->has_mode && c->mode == QMI_WMS_MESSAGE_MODE_GSM_WCDMA && c->nchannels == 2 &&
			      c->channels[0].start == 4352 && c->channels[0].end == 4359 && c->channels[0].selected &&
			      c->channels[1].start == 4370 && c->channels[1].end == 4400 && c->channels[1].selected,
		      "Set Broadcast Config: mode %d, %u ranges, want 3GPP 4352-4359, 4370-4400 selected", c->mode,
		      c->nchannels);
	}
	answer(first, !strcmp(s, "channels-config-refused") ? QMI_PROTOCOL_ERROR_INTERNAL : 0);
	if (activated) {
		check(nrequests == first + 2 && requests[first + 1].kind == SET_BROADCAST_ACTIVATION,
		      "%d requests after Set Broadcast Config, want one Set Broadcast Activation", nrequests - first - 1);
		check(!task->done, "SetChannels ended before broadcasts were activated");
		if (nrequests == first + 2 && requests[first + 1].kind == SET_BROADCAST_ACTIVATION) {
			const QmiMessageWmsSetBroadcastActivationInput *a = &requests[first + 1].activation;

			check(a->has_activation && a->mode == QMI_WMS_MESSAGE_MODE_GSM_WCDMA && a->activate,
			      "Set Broadcast Activation: mode %d, activate %d, want 3GPP activated", a->mode, a->activate);
			answer(first + 1, !strcmp(s, "channels-activation-refused") ? QMI_PROTOCOL_ERROR_INTERNAL : 0);
		}
	}
	check(nrequests == first + 1 + activated, "%d requests in all, want %d", nrequests - first, 1 + activated);
	check(task->done, "SetChannels never ended");
	if (task->done) {
		ok = cell_broadcast_set_channels_finish((MMIfaceModemCellBroadcast *)&the_modem, (GAsyncResult *)task,
							&error);
		if (want)
			check(!ok && error && !strncmp(error->message, want, strlen(want)),
			      "SetChannels %s (\"%s\"), want it to fail with \"%s...\"", ok ? "succeeded" : "failed",
			      error ? error->message : "no error", want);
		else
			check(ok && !error, "SetChannels failed: %s", error ? error->message : "(no error)");
		if (error)
			g_error_free(error);
	}
	g_array_unref(channels);
}

int main(int argc, char **argv)
{
	const char *s = argc > 1 ? argv[1] : "";
	int i;

	setvbuf(stdout, NULL, _IONBF, 0);
	if (!strncmp(s, "broadcast", 9))
		broadcast(s);
	else if (!strcmp(s, "message-ims"))
		message_ims();
	else if (!strcmp(s, "channels-enabled") || !strcmp(s, "channels-activation-refused") ||
		 !strcmp(s, "channels-disabled") || !strcmp(s, "channels-config-refused"))
		set_channels(s);
	else if (!strncmp(s, "channels", 8))
		channels(s);
	else {
		fprintf(stderr, "usage: %s broadcast|broadcast-unparsable|message-ims|channels|channels-refused|"
				"channels-none|channels-reversed|channels-enabled|channels-activation-refused|"
				"channels-disabled|channels-config-refused\n",
			argv[0]);
		return 2;
	}

	for (i = 0; i < ntasks; i++) {
		if (tasks[i].error)
			g_error_free(tasks[i].error);
		if (tasks[i].pointer)
			tasks[i].destroy(tasks[i].pointer);
	}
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
