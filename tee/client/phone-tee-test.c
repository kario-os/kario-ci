/* phone-tee-test: Kario's TA (tee/ta/kario) from the REE through the GP
   TEE Client API, one command a run, each in a session of its own
   (31-lock-and-biometrics.md §12.7):
     phone-tee-test version              -> "protocol <hex> algs <hex>"
     phone-tee-test generate ALG KEY     -> the new public key, hex
     phone-tee-test public ALG KEY       -> the public key, hex
     phone-tee-test sign ALG KEY MSGHEX  -> the message's signature, hex
     phone-tee-test delete ALG KEY       -> "deleted"
   ALG is p256 or ed25519, KEY device or selftest. A failure prints
   "phone-tee-test: <command>: TEEC error 0x<code> (origin <n>)" and exits
   1, a wrong command line exits 2. It checks nothing itself: the
   selftest's tee-ta step verifies what it prints (shell/tee_headless.go). */
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <tee_client_api.h>

#include "kario_ta.h"

static const TEEC_UUID ta_uuid = KARIO_TA_UUID;

static int usage(void)
{
	fprintf(stderr, "usage: phone-tee-test version | generate|public|delete p256|ed25519 device|selftest | "
			"sign p256|ed25519 device|selftest MSGHEX\n");
	return 2;
}

static int fail(const char *what, TEEC_Result res, uint32_t origin)
{
	fprintf(stderr, "phone-tee-test: %s: TEEC error 0x%08x (origin %u)\n", what, res, origin);
	return 1;
}

static void hex_out(const uint8_t *b, size_t n)
{
	size_t i;

	for (i = 0; i < n; i++)
		printf("%02x", b[i]);
	printf("\n");
}

static int nibble(char c)
{
	if (c >= '0' && c <= '9')
		return c - '0';
	if (c >= 'a' && c <= 'f')
		return c - 'a' + 10;
	if (c >= 'A' && c <= 'F')
		return c - 'A' + 10;
	return -1;
}

static int hex_in(const char *s, uint8_t *out, size_t cap, size_t *n)
{
	size_t len = strlen(s), i;

	if (len % 2 || len / 2 > cap)
		return -1;
	for (i = 0; i < len / 2; i++) {
		int hi = nibble(s[2 * i]), lo = nibble(s[2 * i + 1]);

		if (hi < 0 || lo < 0)
			return -1;
		out[i] = (uint8_t)(hi << 4 | lo);
	}
	*n = len / 2;
	return 0;
}

int main(int argc, char **argv)
{
	static uint8_t msg[KARIO_TA_MSG_MAX];
	uint8_t out[KARIO_TA_P256_PUB_LEN > KARIO_TA_SIG_LEN ? KARIO_TA_P256_PUB_LEN : KARIO_TA_SIG_LEN];
	TEEC_Context ctx;
	TEEC_Session sess;
	TEEC_Operation op;
	TEEC_Result res;
	uint32_t origin = TEEC_ORIGIN_API, cmd, alg = 0, key = 0;
	size_t msg_len = 0;
	const char *verb;

	if (argc < 2)
		return usage();
	verb = argv[1];
	if (!strcmp(verb, "version") && argc == 2) {
		cmd = KARIO_TA_CMD_VERSION;
	} else if (argc >= 4) {
		if (!strcmp(argv[2], "p256"))
			alg = KARIO_TA_ALG_P256;
		else if (!strcmp(argv[2], "ed25519"))
			alg = KARIO_TA_ALG_ED25519;
		else
			return usage();
		if (!strcmp(argv[3], "device"))
			key = KARIO_TA_KEY_DEVICE;
		else if (!strcmp(argv[3], "selftest"))
			key = KARIO_TA_KEY_SELFTEST;
		else
			return usage();
		if (!strcmp(verb, "generate") && argc == 4)
			cmd = KARIO_TA_CMD_GENERATE;
		else if (!strcmp(verb, "public") && argc == 4)
			cmd = KARIO_TA_CMD_PUBLIC_KEY;
		else if (!strcmp(verb, "delete") && argc == 4)
			cmd = KARIO_TA_CMD_DELETE;
		else if (!strcmp(verb, "sign") && argc == 5 && !hex_in(argv[4], msg, sizeof(msg), &msg_len))
			cmd = KARIO_TA_CMD_SIGN;
		else
			return usage();
	} else {
		return usage();
	}

	res = TEEC_InitializeContext(NULL, &ctx);
	if (res != TEEC_SUCCESS)
		return fail("initialize context", res, origin);
	res = TEEC_OpenSession(&ctx, &sess, &ta_uuid, TEEC_LOGIN_USER, NULL, NULL, &origin);
	if (res != TEEC_SUCCESS) {
		TEEC_FinalizeContext(&ctx);
		return fail("open session", res, origin);
	}
	memset(&op, 0, sizeof(op));
	op.params[0].value.a = alg;
	op.params[0].value.b = key;
	switch (cmd) {
	case KARIO_TA_CMD_VERSION:
		op.paramTypes = TEEC_PARAM_TYPES(TEEC_VALUE_OUTPUT, TEEC_NONE, TEEC_NONE, TEEC_NONE);
		break;
	case KARIO_TA_CMD_GENERATE:
	case KARIO_TA_CMD_PUBLIC_KEY:
		op.paramTypes = TEEC_PARAM_TYPES(TEEC_VALUE_INPUT, TEEC_MEMREF_TEMP_OUTPUT, TEEC_NONE, TEEC_NONE);
		op.params[1].tmpref.buffer = out;
		op.params[1].tmpref.size = sizeof(out);
		break;
	case KARIO_TA_CMD_SIGN:
		op.paramTypes = TEEC_PARAM_TYPES(TEEC_VALUE_INPUT, TEEC_MEMREF_TEMP_INPUT, TEEC_MEMREF_TEMP_OUTPUT,
						 TEEC_NONE);
		op.params[1].tmpref.buffer = msg;
		op.params[1].tmpref.size = msg_len;
		op.params[2].tmpref.buffer = out;
		op.params[2].tmpref.size = sizeof(out);
		break;
	default:
		op.paramTypes = TEEC_PARAM_TYPES(TEEC_VALUE_INPUT, TEEC_NONE, TEEC_NONE, TEEC_NONE);
		break;
	}
	res = TEEC_InvokeCommand(&sess, cmd, &op, &origin);
	TEEC_CloseSession(&sess);
	TEEC_FinalizeContext(&ctx);
	if (res != TEEC_SUCCESS)
		return fail(verb, res, origin);
	switch (cmd) {
	case KARIO_TA_CMD_VERSION:
		printf("protocol %08x algs %08x\n", op.params[0].value.a, op.params[0].value.b);
		break;
	case KARIO_TA_CMD_GENERATE:
	case KARIO_TA_CMD_PUBLIC_KEY:
		hex_out(out, op.params[1].tmpref.size);
		break;
	case KARIO_TA_CMD_SIGN:
		hex_out(out, op.params[2].tmpref.size);
		break;
	default:
		printf("deleted\n");
		break;
	}
	return 0;
}
