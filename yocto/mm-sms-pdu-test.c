/* ModemManager's side of a text on its way out, with the layer's patches
 * (yocto/mm-sms-pdu-test.py builds it around ModemManager's own files): the
 * parts MMBaseSms makes of a message telephonyd creates (a number, the text,
 * a delivery report asked for) and the submit PDU of each, as the QMI modem
 * is given them; and a received PDU as ModemManager reads it. iconv_open
 * stands for the phone's glibc: its built-in converters, and the UTF-16
 * gconv module or not.
 *
 *     mm-sms-pdu-test utf16|builtin submit NUMBER TEXT
 *     mm-sms-pdu-test utf16|builtin deliver HEXPDU
 *
 * submit prints a line "pdu HEX" for each part, deliver "text HEX" (the text
 * in UTF-8); what ModemManager refuses prints "error MESSAGE" and exits 2.
 */
#define _GNU_SOURCE
#include <dlfcn.h>
#include <errno.h>
#include <iconv.h>
#include <stdarg.h>
#include <stdio.h>
#include <string.h>

#include <glib.h>
#include <libmm-glib.h>

#include "mm-charsets.h"
#include "mm-log.h"
#include "mm-sms-part.h"
#include "mm-sms-part-3gpp.h"

/* glibc's built-in converters (iconv/gconv_builtin.h); every other one is a
 * gconv module, which an image has only when a package depends on it. */
static const char *const builtin[] = {
    "INTERNAL", "WCHAR_T", "ISO-10646/UCS4", "UCS4", "UCS-4", "UCS-4BE", "UCS-4LE", "CSUCS4", "ISO-10646",
    "10646-1:1993", "10646-1:1993/UCS4", "OSF00010104", "OSF00010105", "OSF00010106", "ISO-10646/UTF8",
    "ISO-10646/UTF-8", "UTF8", "UTF-8", "ISO-IR-193", "OSF05010001", "ISO-10646/UCS2", "UCS2", "UCS-2",
    "UCS-2BE", "UCS-2LE", "UNICODEBIG", "UNICODELITTLE", "OSF00010100", "OSF00010101", "OSF00010102",
    "ANSI_X3.4-1968", "ANSI_X3.4-1986", "ANSI_X3.4", "ISO-IR-6", "ISO_646.IRV:1991", "ASCII", "ISO646-US",
    "US-ASCII", "US", "IBM367", "CP367", "CSASCII", "OSF00010020", NULL,
};
/* glibc-gconv-utf-16 (UTF-16.so and its names in gconv-modules). */
static const char *const utf16_module[] = { "UTF-16", "UTF-16BE", "UTF-16LE", "UTF16", "UTF16BE", "UTF16LE", NULL };

static gboolean with_utf16;

static gboolean
listed (const char *const *names, const char *name)
{
    for (; *names; names++)
        if (!strcmp (*names, name))
            return TRUE;
    return FALSE;
}

static gboolean
converter (const char *code)
{
    char   name[64];
    size_t i;

    for (i = 0; code[i] && i < sizeof name - 1 && strncmp (&code[i], "//", 2); i++)
        name[i] = g_ascii_toupper (code[i]);
    while (i > 0 && name[i - 1] == '/')
        i--;
    name[i] = '\0';
    return listed (builtin, name) || (with_utf16 && listed (utf16_module, name));
}

iconv_t
iconv_open (const char *tocode, const char *fromcode)
{
    static iconv_t (*next) (const char *, const char *);

    if (!converter (tocode) || !converter (fromcode)) {
        errno = EINVAL;
        return (iconv_t) -1;
    }
    if (!next)
        next = (iconv_t (*) (const char *, const char *)) dlsym (RTLD_NEXT, "iconv_open");
    return next (tocode, fromcode);
}

/* libmm-glib's, as far as these files use them. */

guint8 *
mm_utils_hexstr2bin (const gchar *hex, gssize len, gsize *out_len, GError **error)
{
    g_autofree guint8 *bin = NULL;
    gsize              i;

    if (len < 0)
        len = strlen (hex);
    if (len % 2) {
        g_set_error (error, MM_CORE_ERROR, MM_CORE_ERROR_INVALID_ARGS, "odd hex length %zd", len);
        return NULL;
    }
    bin = g_malloc0 (len / 2 + 1);
    for (i = 0; i < (gsize) len; i += 2) {
        gint hi = g_ascii_xdigit_value (hex[i]);
        gint lo = g_ascii_xdigit_value (hex[i + 1]);

        if (hi < 0 || lo < 0) {
            g_set_error (error, MM_CORE_ERROR, MM_CORE_ERROR_INVALID_ARGS, "not hex at %zu", i);
            return NULL;
        }
        bin[i / 2] = (hi << 4) | lo;
    }
    *out_len = len / 2;
    return g_steal_pointer (&bin);
}

gchar *
mm_utils_bin2hexstr (const guint8 *bin, gsize len)
{
    GString *s = g_string_sized_new (len * 2 + 1);
    gsize    i;

    for (i = 0; i < len; i++)
        g_string_append_printf (s, "%02X", bin[i]);
    return g_string_free (s, FALSE);
}

gchar *
mm_new_iso8601_time (guint year, guint month, guint day, guint hour, guint minute, guint second,
                     gboolean have_offset, gint offset_minutes, GError **error)
{
    return g_strdup_printf ("%04u-%02u-%02uT%02u:%02u:%02u%+05d", year, month, day, hour, minute, second,
                            have_offset ? offset_minutes / 60 * 100 + offset_minutes % 60 : 0);
}

const gchar *
mm_sms_encoding_get_string (MMSmsEncoding val)
{
    switch (val) {
    case MM_SMS_ENCODING_GSM7:
        return "gsm7";
    case MM_SMS_ENCODING_8BIT:
        return "8bit";
    case MM_SMS_ENCODING_UCS2:
        return "ucs2";
    default:
        return "unknown";
    }
}

const gchar *
mm_sms_pdu_type_get_string (MMSmsPduType val)
{
    return val == MM_SMS_PDU_TYPE_SUBMIT ? "submit" : val == MM_SMS_PDU_TYPE_DELIVER ? "deliver" : "other";
}

void
mm_test_dbg (gpointer obj, const gchar *fmt, ...)
{
    va_list args;

    va_start (args, fmt);
    vfprintf (stderr, fmt, args);
    va_end (args);
    fputc ('\n', stderr);
}

/* MMBaseSms as far as its PDU making goes, with the properties a message
 * gets from Messaging.Create with number, text and delivery-report-request
 * (mm_base_sms_new_from_properties: no SMSC, class -1, validity unknown). */

typedef struct {
    gboolean  is_multipart;
    guint     multipart_reference;
    guint     max_parts;
    GList    *parts;
    gboolean  is_assembled;
} MMBaseSmsPrivate;

typedef struct {
    MMBaseSmsPrivate *priv;
    const gchar      *number;
    const gchar      *text;
    GVariant         *validity;
} MMBaseSms;

#define MM_GDBUS_SMS(o) (o)

static const gchar *mm_gdbus_sms_get_text (MMBaseSms *self) { return self->text; }
static GVariant *mm_gdbus_sms_get_data (MMBaseSms *self) { return NULL; }
static const gchar *mm_gdbus_sms_get_number (MMBaseSms *self) { return self->number; }
static const gchar *mm_gdbus_sms_get_smsc (MMBaseSms *self) { return NULL; }
static GVariant *mm_gdbus_sms_get_validity (MMBaseSms *self) { return self->validity; }
static gint mm_gdbus_sms_get_class (MMBaseSms *self) { return -1; }
static gboolean mm_gdbus_sms_get_delivery_report_request (MMBaseSms *self) { return TRUE; }

static gboolean generate_submit_pdus (MMBaseSms *self, GError **error);

/* get_validity_relative, generate_3gpp_submit_pdus, prepare_sms_to_be_sent */
#include "mm-base-sms-cut.c"

/* A 3GPP modem's branch of it (the 6T's is). */
static gboolean
generate_submit_pdus (MMBaseSms *self, GError **error)
{
    return generate_3gpp_submit_pdus (self, error);
}

static int
refused (const GError *error)
{
    printf ("error %s\n", error ? error->message : "(no error set)");
    return 2;
}

static int
submit (const gchar *number, const gchar *text)
{
    MMBaseSmsPrivate  priv = { 0 };
    MMBaseSms         sms = { &priv, number, text, NULL };
    g_autoptr(GError) error = NULL;
    GList            *l;

    sms.validity = g_variant_ref_sink (g_variant_new ("(uv)", MM_SMS_VALIDITY_TYPE_UNKNOWN,
                                                      g_variant_new_boolean (FALSE)));
    if (!prepare_sms_to_be_sent (&sms, &error))
        return refused (error);
    for (l = priv.parts; l; l = l->next) {
        g_autofree guint8 *pdu = NULL;
        g_autofree gchar  *hex = NULL;
        guint              len = 0;
        guint              msgstart = 0;

        pdu = mm_sms_part_3gpp_get_submit_pdu (l->data, &len, &msgstart, &sms, &error);
        if (!pdu)
            return refused (error);
        hex = mm_utils_bin2hexstr (pdu, len);
        printf ("pdu %s\n", hex);
    }
    g_list_free_full (priv.parts, (GDestroyNotify) mm_sms_part_free);
    g_variant_unref (sms.validity);
    return 0;
}

static int
deliver (const gchar *hexpdu)
{
    g_autoptr(GError)    error = NULL;
    g_autoptr(MMSmsPart) part = NULL;
    g_autofree gchar    *hex = NULL;
    const gchar         *text;

    part = mm_sms_part_3gpp_new_from_pdu (0, hexpdu, NULL, &error);
    if (!part)
        return refused (error);
    text = mm_sms_part_get_text (part);
    if (!text)
        return refused (NULL);
    hex = mm_utils_bin2hexstr ((const guint8 *) text, strlen (text));
    printf ("text %s\n", hex);
    return 0;
}

int
main (int argc, char **argv)
{
    if (argc >= 4 && (!strcmp (argv[1], "utf16") || !strcmp (argv[1], "builtin"))) {
        with_utf16 = !strcmp (argv[1], "utf16");
        if (argc == 5 && !strcmp (argv[2], "submit"))
            return submit (argv[3], argv[4]);
        if (argc == 4 && !strcmp (argv[2], "deliver"))
            return deliver (argv[3]);
    }
    fprintf (stderr, "usage: %s utf16|builtin submit NUMBER TEXT | deliver HEXPDU\n", argv[0]);
    return 64;
}
