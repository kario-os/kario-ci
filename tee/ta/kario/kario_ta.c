/* Kario's trusted application (31-lock-and-biometrics.md §12.7): the
   device key, ECDSA P-256 and Ed25519 where the TEE has it, generated here
   and kept in the TEE's private persistent storage; the REE gets its
   public half, signatures and the device key's statement, never the
   private half. The protocol is in kario_ta.h. Only the GP TEE Internal
   Core API (1.3). */
#include <tee_internal_api.h>

#include "kario_ta.h"

/* A key object's data stream: the object format's version. A later TA
   keeps reading this one; another format takes other object IDs. */
static const uint8_t key_format[4] = { 'K', 'T', 'A', 1 };

struct alg {
	uint32_t id;
	uint32_t type;
	uint32_t sign;
	uint32_t curve;
	size_t pub_len;
	/* The object IDs, by key. */
	const char *ids[2];
};

static const struct alg algs[] = {
	{ KARIO_TA_ALG_P256, TEE_TYPE_ECDSA_KEYPAIR, TEE_ALG_ECDSA_SHA256,
	  TEE_ECC_CURVE_NIST_P256, KARIO_TA_P256_PUB_LEN,
	  { "kario.key.p256.device", "kario.key.p256.selftest" } },
#ifdef TEE_ALG_ED25519
	{ KARIO_TA_ALG_ED25519, TEE_TYPE_ED25519_KEYPAIR, TEE_ALG_ED25519,
	  TEE_ECC_CURVE_25519, KARIO_TA_ED25519_PUB_LEN,
	  { "kario.key.ed25519.device", "kario.key.ed25519.selftest" } },
#endif
};

#define NALGS (sizeof(algs) / sizeof(algs[0]))
#define KEY_BITS 256

static size_t id_len(const char *s)
{
	size_t n = 0;

	while (s[n])
		n++;
	return n;
}

static int offered(const struct alg *a)
{
	return TEE_IsAlgorithmSupported(a->sign, a->curve) == TEE_SUCCESS;
}

static uint32_t offered_bits(void)
{
	uint32_t bits = 0;
	size_t i;

	for (i = 0; i < NALGS; i++)
		if (offered(&algs[i]))
			bits |= 1U << algs[i].id;
	return bits;
}

static const struct alg *find_alg(uint32_t id)
{
	size_t i;

	for (i = 0; i < NALGS; i++)
		if (algs[i].id == id && offered(&algs[i]))
			return &algs[i];
	return NULL;
}

/* The algorithm and key value parameter 0 names. */
static TEE_Result which(const TEE_Param *p, const struct alg **a,
			uint32_t *key)
{
	if (p->value.b > KARIO_TA_KEY_SELFTEST)
		return TEE_ERROR_BAD_PARAMETERS;
	*a = find_alg(p->value.a);
	if (!*a)
		return TEE_ERROR_NOT_SUPPORTED;
	*key = p->value.b;
	return TEE_SUCCESS;
}

static TEE_Result put(TEE_Param *p, const void *data, size_t n)
{
	if (p->memref.size < n) {
		p->memref.size = n;
		return TEE_ERROR_SHORT_BUFFER;
	}
	TEE_MemMove(p->memref.buffer, data, n);
	p->memref.size = n;
	return TEE_SUCCESS;
}

static TEE_Result open_key(const struct alg *a, uint32_t key, uint32_t flags,
			   TEE_ObjectHandle *obj)
{
	const char *id = a->ids[key];
	TEE_ObjectInfo info;
	uint8_t head[sizeof(key_format)];
	size_t n = 0;
	TEE_Result res;

	res = TEE_OpenPersistentObject(TEE_STORAGE_PRIVATE, id, id_len(id),
				       flags | TEE_DATA_FLAG_ACCESS_READ, obj);
	if (res != TEE_SUCCESS)
		return res;
	res = TEE_GetObjectInfo1(*obj, &info);
	if (res == TEE_SUCCESS)
		res = TEE_ReadObjectData(*obj, head, sizeof(head), &n);
	if (res == TEE_SUCCESS &&
	    (info.objectType != a->type || n != sizeof(head) ||
	     TEE_MemCompare(head, key_format, sizeof(head)) != 0))
		res = TEE_ERROR_CORRUPT_OBJECT;
	if (res != TEE_SUCCESS) {
		TEE_CloseObject(*obj);
		*obj = TEE_HANDLE_NULL;
	}
	return res;
}

/* A big-endian coordinate, left-padded: the TEE leaves out leading
   zeros. */
static TEE_Result coordinate(TEE_ObjectHandle obj, uint32_t attr,
			     uint8_t out[32])
{
	uint8_t c[32];
	size_t n = sizeof(c);
	TEE_Result res;

	res = TEE_GetObjectBufferAttribute(obj, attr, c, &n);
	if (res != TEE_SUCCESS)
		return res;
	TEE_MemFill(out, 0, 32 - n);
	TEE_MemMove(out + 32 - n, c, n);
	return TEE_SUCCESS;
}

static TEE_Result public_half(const struct alg *a, TEE_ObjectHandle obj,
			      uint8_t *out, size_t *len)
{
	TEE_Result res = TEE_ERROR_NOT_SUPPORTED;
	size_t n = KARIO_TA_ED25519_PUB_LEN;

	if (a->id == KARIO_TA_ALG_P256) {
		out[0] = 0x04;
		res = coordinate(obj, TEE_ATTR_ECC_PUBLIC_VALUE_X, out + 1);
		if (res == TEE_SUCCESS)
			res = coordinate(obj, TEE_ATTR_ECC_PUBLIC_VALUE_Y,
					 out + 33);
		n = KARIO_TA_P256_PUB_LEN;
	}
#ifdef TEE_ALG_ED25519
	if (a->id == KARIO_TA_ALG_ED25519) {
		res = TEE_GetObjectBufferAttribute(obj,
						   TEE_ATTR_ED25519_PUBLIC_VALUE,
						   out, &n);
		if (res == TEE_SUCCESS && n != KARIO_TA_ED25519_PUB_LEN)
			res = TEE_ERROR_GENERIC;
	}
#endif
	*len = n;
	return res;
}

static TEE_Result generate(const struct alg *a, uint32_t key, TEE_Param *out)
{
	TEE_ObjectHandle k = TEE_HANDLE_NULL, obj = TEE_HANDLE_NULL;
	TEE_Attribute curve;
	uint8_t pub[KARIO_TA_P256_PUB_LEN];
	size_t n = 0;
	const char *id = a->ids[key];
	TEE_Result res;

	if (out->memref.size < a->pub_len) {
		out->memref.size = a->pub_len;
		return TEE_ERROR_SHORT_BUFFER;
	}
	res = TEE_AllocateTransientObject(a->type, KEY_BITS, &k);
	if (res != TEE_SUCCESS)
		return res;
	if (a->id == KARIO_TA_ALG_P256) {
		TEE_InitValueAttribute(&curve, TEE_ATTR_ECC_CURVE, a->curve, 0);
		res = TEE_GenerateKey(k, KEY_BITS, &curve, 1);
	} else {
		res = TEE_GenerateKey(k, KEY_BITS, NULL, 0);
	}
	/* Not extractable: the private half never leaves the TEE, not even
	   to this TA's own code. */
	if (res == TEE_SUCCESS)
		res = TEE_RestrictObjectUsage1(k, TEE_USAGE_SIGN |
						      TEE_USAGE_VERIFY);
	if (res == TEE_SUCCESS)
		res = TEE_CreatePersistentObject(TEE_STORAGE_PRIVATE, id,
						 id_len(id),
						 TEE_DATA_FLAG_ACCESS_READ |
						 TEE_DATA_FLAG_ACCESS_WRITE_META,
						 k, key_format,
						 sizeof(key_format), &obj);
	TEE_FreeTransientObject(k);
	if (res != TEE_SUCCESS)
		return res;
	res = public_half(a, obj, pub, &n);
	TEE_CloseObject(obj);
	if (res != TEE_SUCCESS)
		return res;
	return put(out, pub, n);
}

static TEE_Result public_key(const struct alg *a, uint32_t key,
			     TEE_Param *out)
{
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	uint8_t pub[KARIO_TA_P256_PUB_LEN];
	size_t n = 0;
	TEE_Result res;

	res = open_key(a, key, 0, &obj);
	if (res != TEE_SUCCESS)
		return res;
	res = public_half(a, obj, pub, &n);
	TEE_CloseObject(obj);
	if (res != TEE_SUCCESS)
		return res;
	return put(out, pub, n);
}

/* sig: KARIO_TA_SIG_LEN bytes. m is in the TA's own memory, not shared
   memory, which the REE can change. */
static TEE_Result sign_bytes(const struct alg *a, uint32_t key, const void *m,
			     size_t len, uint8_t *sig, size_t *slen)
{
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	TEE_OperationHandle op = TEE_HANDLE_NULL, h = TEE_HANDLE_NULL;
	uint8_t digest[32];
	size_t dlen = sizeof(digest);
	const void *in = m;
	size_t in_len = len;
	TEE_Result res;

	res = open_key(a, key, 0, &obj);
	if (res == TEE_SUCCESS)
		res = TEE_AllocateOperation(&op, a->sign, TEE_MODE_SIGN,
					    KEY_BITS);
	if (res == TEE_SUCCESS)
		res = TEE_SetOperationKey(op, obj);
	if (res == TEE_SUCCESS && a->id == KARIO_TA_ALG_P256) {
		res = TEE_AllocateOperation(&h, TEE_ALG_SHA256,
					    TEE_MODE_DIGEST, 0);
		if (res == TEE_SUCCESS)
			res = TEE_DigestDoFinal(h, m, len, digest, &dlen);
		in = digest;
		in_len = dlen;
	}
	if (res == TEE_SUCCESS)
		res = TEE_AsymmetricSignDigest(op, NULL, 0, in, in_len, sig,
					       slen);
	if (h != TEE_HANDLE_NULL)
		TEE_FreeOperation(h);
	if (op != TEE_HANDLE_NULL)
		TEE_FreeOperation(op);
	if (obj != TEE_HANDLE_NULL)
		TEE_CloseObject(obj);
	return res;
}

static TEE_Result sign(const struct alg *a, uint32_t key, const TEE_Param *msg,
		       TEE_Param *out)
{
	static const char tag[] = KARIO_TA_STATEMENT_TAG;
	uint8_t sig[KARIO_TA_SIG_LEN];
	size_t len = msg->memref.size, slen = sizeof(sig);
	void *m;
	TEE_Result res;

	if (len > KARIO_TA_MSG_MAX)
		return TEE_ERROR_BAD_PARAMETERS;
	if (out->memref.size < KARIO_TA_SIG_LEN) {
		out->memref.size = KARIO_TA_SIG_LEN;
		return TEE_ERROR_SHORT_BUFFER;
	}
	m = TEE_Malloc(len ? len : 1, TEE_MALLOC_FILL_ZERO);
	if (!m)
		return TEE_ERROR_OUT_OF_MEMORY;
	TEE_MemMove(m, msg->memref.buffer, len);
	/* Only STATEMENT makes a statement: the REE chooses no key or UUID
	   in one. */
	if (len >= sizeof(tag) - 1 &&
	    TEE_MemCompare(m, tag, sizeof(tag) - 1) == 0)
		res = TEE_ERROR_ACCESS_DENIED;
	else
		res = sign_bytes(a, key, m, len, sig, &slen);
	TEE_Free(m);
	if (res != TEE_SUCCESS)
		return res;
	return put(out, sig, slen);
}

#define ED25519_PUB_B64 ((KARIO_TA_ED25519_PUB_LEN + 2) / 3 * 4)
#define UUID_STR_LEN (sizeof(KARIO_TA_UUID_STR) - 1)

/* Standard base64 with padding, as keystore writes public keys: out has
   room for (n + 2) / 3 * 4 bytes, which it returns. */
static size_t base64(const uint8_t *in, size_t n, char *out)
{
	static const char abc[] =
		"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
	size_t i, o = 0;
	uint32_t v;

	for (i = 0; i + 2 < n; i += 3) {
		v = (uint32_t)in[i] << 16 | (uint32_t)in[i + 1] << 8 | in[i + 2];
		out[o++] = abc[v >> 18 & 63];
		out[o++] = abc[v >> 12 & 63];
		out[o++] = abc[v >> 6 & 63];
		out[o++] = abc[v & 63];
	}
	if (i < n) {
		v = (uint32_t)in[i] << 16;
		if (i + 1 < n)
			v |= (uint32_t)in[i + 1] << 8;
		out[o++] = abc[v >> 18 & 63];
		out[o++] = abc[v >> 12 & 63];
		out[o++] = i + 1 < n ? abc[v >> 6 & 63] : '=';
		out[o++] = '=';
	}
	return o;
}

/* The UUID as KARIO_TA_UUID_STR writes it: UUID_STR_LEN bytes. */
static void uuid_str(const TEE_UUID *u, char *out)
{
	static const char hex[] = "0123456789abcdef";
	uint8_t b[16];
	size_t i, o = 0;

	b[0] = u->timeLow >> 24;
	b[1] = u->timeLow >> 16;
	b[2] = u->timeLow >> 8;
	b[3] = u->timeLow;
	b[4] = u->timeMid >> 8;
	b[5] = u->timeMid;
	b[6] = u->timeHiAndVersion >> 8;
	b[7] = u->timeHiAndVersion;
	TEE_MemMove(b + 8, u->clockSeqAndNode, 8);
	for (i = 0; i < sizeof(b); i++) {
		if (i == 4 || i == 6 || i == 8 || i == 10)
			out[o++] = '-';
		out[o++] = hex[b[i] >> 4];
		out[o++] = hex[b[i] & 15];
	}
}

/* STATEMENT: the REE's nonce, device ID and SM2 key, with the Ed25519
   device key's public half and this TA's UUID put in here, signed with
   that key. */
static TEE_Result statement(const TEE_Param *in, TEE_Param *out,
			    TEE_Param *sig_out)
{
	static const char v0[] = KARIO_TA_STATEMENT_V0;
	const struct alg *a = find_alg(KARIO_TA_ALG_ED25519);
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	uint8_t pub[KARIO_TA_P256_PUB_LEN], sig[KARIO_TA_SIG_LEN];
	size_t len = in->memref.size, plen = 0, slen = sizeof(sig);
	size_t need, bars = 0, second = 0, i, n = 0;
	char *m = NULL, *s = NULL;
	TEE_UUID uuid;
	TEE_Result res;

	if (!a)
		return TEE_ERROR_NOT_SUPPORTED;
	if (len > KARIO_TA_STATEMENT_IN_MAX)
		return TEE_ERROR_BAD_PARAMETERS;
	need = sizeof(v0) - 1 + len + 1 + ED25519_PUB_B64 + 1 + UUID_STR_LEN;
	if (out->memref.size < need ||
	    sig_out->memref.size < KARIO_TA_SIG_LEN) {
		out->memref.size = need;
		sig_out->memref.size = KARIO_TA_SIG_LEN;
		return TEE_ERROR_SHORT_BUFFER;
	}
	m = TEE_Malloc(len ? len : 1, TEE_MALLOC_FILL_ZERO);
	s = TEE_Malloc(need, TEE_MALLOC_FILL_ZERO);
	if (!m || !s) {
		res = TEE_ERROR_OUT_OF_MEMORY;
		goto done;
	}
	TEE_MemMove(m, in->memref.buffer, len);
	for (i = 0; i < len; i++) {
		if (m[i] == '|' && ++bars == 2)
			second = i;
	}
	if (bars != 2) {
		res = TEE_ERROR_BAD_PARAMETERS;
		goto done;
	}
	res = TEE_GetPropertyAsUUID(TEE_PROPSET_CURRENT_TA, "gpd.ta.appID",
				    &uuid);
	if (res == TEE_SUCCESS)
		res = open_key(a, KARIO_TA_KEY_DEVICE, 0, &obj);
	if (res == TEE_SUCCESS) {
		res = public_half(a, obj, pub, &plen);
		TEE_CloseObject(obj);
	}
	if (res != TEE_SUCCESS)
		goto done;
	TEE_MemMove(s, v0, sizeof(v0) - 1);
	n = sizeof(v0) - 1;
	TEE_MemMove(s + n, m, second + 1);
	n += second + 1;
	n += base64(pub, plen, s + n);
	s[n++] = '|';
	TEE_MemMove(s + n, m + second + 1, len - second - 1);
	n += len - second - 1;
	s[n++] = '|';
	uuid_str(&uuid, s + n);
	n += UUID_STR_LEN;
	res = sign_bytes(a, KARIO_TA_KEY_DEVICE, s, n, sig, &slen);
	if (res == TEE_SUCCESS)
		res = put(out, s, n);
	if (res == TEE_SUCCESS)
		res = put(sig_out, sig, slen);
done:
	TEE_Free(m);
	TEE_Free(s);
	return res;
}

/* The selftest's key only: the device key is the phone's identity, which
   the factory's certificate names and nothing makes again. */
static TEE_Result delete_key(const struct alg *a, uint32_t key)
{
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	TEE_Result res;

	if (key == KARIO_TA_KEY_DEVICE)
		return TEE_ERROR_ACCESS_DENIED;
	res = open_key(a, key, TEE_DATA_FLAG_ACCESS_WRITE_META, &obj);
	if (res != TEE_SUCCESS)
		return res;
	return TEE_CloseAndDeletePersistentObject1(obj);
}

TEE_Result TA_CreateEntryPoint(void)
{
	return TEE_SUCCESS;
}

void TA_DestroyEntryPoint(void)
{
}

TEE_Result TA_OpenSessionEntryPoint(uint32_t types, TEE_Param params[4],
				    void **session)
{
	TEE_Identity who;
	TEE_Result res;

	(void)params;
	(void)session;
	if (types != TEE_PARAM_TYPES(TEE_PARAM_TYPE_NONE, TEE_PARAM_TYPE_NONE,
				     TEE_PARAM_TYPE_NONE, TEE_PARAM_TYPE_NONE))
		return TEE_ERROR_BAD_PARAMETERS;
	res = TEE_GetPropertyAsIdentity(TEE_PROPSET_CURRENT_CLIENT,
					"gpd.client.identity", &who);
	if (res != TEE_SUCCESS)
		return res;
	if (who.login != TEE_LOGIN_USER)
		return TEE_ERROR_ACCESS_DENIED;
	return TEE_SUCCESS;
}

void TA_CloseSessionEntryPoint(void *session)
{
	(void)session;
}

TEE_Result TA_InvokeCommandEntryPoint(void *session, uint32_t cmd,
				      uint32_t types, TEE_Param p[4])
{
	const uint32_t key_out = TEE_PARAM_TYPES(TEE_PARAM_TYPE_VALUE_INPUT,
						 TEE_PARAM_TYPE_MEMREF_OUTPUT,
						 TEE_PARAM_TYPE_NONE,
						 TEE_PARAM_TYPE_NONE);
	const struct alg *a = NULL;
	uint32_t key = 0;
	TEE_Result res;

	(void)session;
	if (cmd == KARIO_TA_CMD_VERSION) {
		if (types != TEE_PARAM_TYPES(TEE_PARAM_TYPE_VALUE_OUTPUT,
					     TEE_PARAM_TYPE_NONE,
					     TEE_PARAM_TYPE_NONE,
					     TEE_PARAM_TYPE_NONE))
			return TEE_ERROR_BAD_PARAMETERS;
		p[0].value.a = KARIO_TA_PROTOCOL;
		p[0].value.b = offered_bits();
		return TEE_SUCCESS;
	}
	if (cmd == KARIO_TA_CMD_STATEMENT) {
		if (types != TEE_PARAM_TYPES(TEE_PARAM_TYPE_MEMREF_INPUT,
					     TEE_PARAM_TYPE_MEMREF_OUTPUT,
					     TEE_PARAM_TYPE_MEMREF_OUTPUT,
					     TEE_PARAM_TYPE_NONE))
			return TEE_ERROR_BAD_PARAMETERS;
		return statement(&p[0], &p[1], &p[2]);
	}
	switch (cmd) {
	case KARIO_TA_CMD_GENERATE:
	case KARIO_TA_CMD_PUBLIC_KEY:
		if (types != key_out)
			return TEE_ERROR_BAD_PARAMETERS;
		break;
	case KARIO_TA_CMD_SIGN:
		if (types != TEE_PARAM_TYPES(TEE_PARAM_TYPE_VALUE_INPUT,
					     TEE_PARAM_TYPE_MEMREF_INPUT,
					     TEE_PARAM_TYPE_MEMREF_OUTPUT,
					     TEE_PARAM_TYPE_NONE))
			return TEE_ERROR_BAD_PARAMETERS;
		break;
	case KARIO_TA_CMD_DELETE:
		if (types != TEE_PARAM_TYPES(TEE_PARAM_TYPE_VALUE_INPUT,
					     TEE_PARAM_TYPE_NONE,
					     TEE_PARAM_TYPE_NONE,
					     TEE_PARAM_TYPE_NONE))
			return TEE_ERROR_BAD_PARAMETERS;
		break;
	default:
		return TEE_ERROR_NOT_SUPPORTED;
	}
	res = which(&p[0], &a, &key);
	if (res != TEE_SUCCESS)
		return res;
	switch (cmd) {
	case KARIO_TA_CMD_GENERATE:
		return generate(a, key, &p[1]);
	case KARIO_TA_CMD_PUBLIC_KEY:
		return public_key(a, key, &p[1]);
	case KARIO_TA_CMD_SIGN:
		return sign(a, key, &p[1], &p[2]);
	default:
		return delete_key(a, key);
	}
}
