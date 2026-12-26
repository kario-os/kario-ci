/* Kario's trusted application (31-lock-and-biometrics.md §12.7): the
   device key, ECDSA P-256 and Ed25519 where the TEE has it, generated here
   and kept in the TEE's RPMB storage; the REE gets its
   public half, signatures and the device key's statement, never the
   private half. And the user data's keys (43-phone-partitions.md §11.5),
   made here and kept only wrapped, and the PINs, checked and their wrong
   tries counted here. The protocol is in kario_ta.h. The GP
   TEE Internal Core API (1.3), and OP-TEE's system PTA for the key derived
   from the hardware unique key. */
#include <pta_system.h>
#include <tee_internal_api.h>
#include <tee_api_defines_extensions.h>

#include "kario_ta.h"

/* Where every object of the TA is: the RPMB, which a factory reset that
   makes the data partition anew does not reach, unlike OP-TEE's REE FS
   there (TEE_STORAGE_PRIVATE), which the TA does not read. */
#define STORAGE TEE_STORAGE_PRIVATE_RPMB

#ifndef KARIO_TA_KEYSTORED_UID
#error "KARIO_TA_KEYSTORED_UID: phone-keystored's uid, which the build passes"
#endif
#if KARIO_TA_KEYSTORED_UID == 0
#error "KARIO_TA_KEYSTORED_UID: phone-keystored's uid is not root's"
#endif

/* A session's client, its context: root's or phone-keystored's. */
#define CLIENT_ROOT      1
#define CLIENT_KEYSTORED 2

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

	res = TEE_OpenPersistentObject(STORAGE, id, id_len(id),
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
		res = TEE_CreatePersistentObject(STORAGE, id,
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
	/* Only STATEMENT and STATEMENT_V1 make a statement: the REE chooses
	   no key or UUID in one. */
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
#define P256_PUB_B64 ((KARIO_TA_P256_PUB_LEN + 2) / 3 * 4)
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

/* The P-256 device key's public half for STATEMENT_V1, *len 0 where the
   TA has none: no such key, or no P-256 in this TEE. */
static TEE_Result p256_device(uint8_t *pub, size_t *len)
{
	const struct alg *a = find_alg(KARIO_TA_ALG_P256);
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	TEE_Result res;

	*len = 0;
	if (!a)
		return TEE_SUCCESS;
	res = open_key(a, KARIO_TA_KEY_DEVICE, 0, &obj);
	if (res == TEE_ERROR_ITEM_NOT_FOUND)
		return TEE_SUCCESS;
	if (res != TEE_SUCCESS)
		return res;
	res = public_half(a, obj, pub, len);
	TEE_CloseObject(obj);
	return res;
}

/* STATEMENT and STATEMENT_V1 (v1): the REE's nonce, device ID and SM2
   key, with the Ed25519 device key's public half and this TA's UUID put
   in here, and in v1 the P-256 device key's after the SM2 key, signed
   with the Ed25519 one. */
static TEE_Result statement(const TEE_Param *in, TEE_Param *out,
			    TEE_Param *sig_out, int v1)
{
	static const char v0_tag[] = KARIO_TA_STATEMENT_V0;
	static const char v1_tag[] = KARIO_TA_STATEMENT_V1;
	const char *tag = v1 ? v1_tag : v0_tag;
	size_t tag_len = v1 ? sizeof(v1_tag) - 1 : sizeof(v0_tag) - 1;
	const struct alg *a = find_alg(KARIO_TA_ALG_ED25519);
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	uint8_t pub[KARIO_TA_P256_PUB_LEN], p256[KARIO_TA_P256_PUB_LEN];
	uint8_t sig[KARIO_TA_SIG_LEN];
	size_t len = in->memref.size, plen = 0, p256_len = 0, slen = sizeof(sig);
	size_t need, bars = 0, second = 0, i, n = 0;
	char *m = NULL, *s = NULL;
	TEE_UUID uuid;
	TEE_Result res;

	if (!a)
		return TEE_ERROR_NOT_SUPPORTED;
	if (len > KARIO_TA_STATEMENT_IN_MAX)
		return TEE_ERROR_BAD_PARAMETERS;
	need = tag_len + len + 1 + ED25519_PUB_B64 + 1 + UUID_STR_LEN;
	if (v1)
		need += P256_PUB_B64 + 1;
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
	if (res == TEE_SUCCESS && v1)
		res = p256_device(p256, &p256_len);
	if (res != TEE_SUCCESS)
		goto done;
	TEE_MemMove(s, tag, tag_len);
	n = tag_len;
	TEE_MemMove(s + n, m, second + 1);
	n += second + 1;
	n += base64(pub, plen, s + n);
	s[n++] = '|';
	TEE_MemMove(s + n, m + second + 1, len - second - 1);
	n += len - second - 1;
	s[n++] = '|';
	if (v1) {
		n += base64(p256, p256_len, s + n);
		s[n++] = '|';
	}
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

#define DOM_LEN 16
#define SECRET_LEN 32
#define NONCE_LEN 12
#define TAG_LEN 16
#define KEK_LEN 32

/* A wrap's object: WRAP_PREFIX, the class's domain in hex, ".", the wrap
   in hex. No key object's ID begins with WRAP_PREFIX. */
#define WRAP_PREFIX "kario.wrap."
#define WRAP_PREFIX_LEN (sizeof(WRAP_PREFIX) - 1)
#define WRAP_DOM_LEN (WRAP_PREFIX_LEN + 2 * DOM_LEN + 1)
#define WRAP_OBJ_LEN (WRAP_DOM_LEN + 2 * KARIO_TA_DATA_WRAP_LEN)

/* A wrap object's data stream: the format, then the wrap's secret. */
static const uint8_t wrap_format[4] = { 'K', 'T', 'W', 1 };

/* DATA_RETIRE and DATA_DESTROY destroy this many wraps at a time, at most
   RETIRE_PASSES times. */
#define RETIRE_BATCH 16
#define RETIRE_PASSES 64

/* A data command's buffers, in the TA's own memory (the REE can change
   shared memory under it), cleared before they are freed. */
struct data_work {
	uint8_t cls[KARIO_TA_DATA_CLASS_MAX];
	size_t cls_len;
	uint8_t dom[DOM_LEN];
	uint8_t head[KARIO_TA_DATA_HEAD_LEN];
	uint8_t blob[KARIO_TA_DATA_BLOB_LEN];
	uint8_t pins[2 * KARIO_TA_DATA_PIN_LEN];
	uint8_t key[KARIO_TA_DATA_KEY_LEN];
	uint8_t id[KARIO_TA_DATA_ID_LEN];
	uint8_t secret[SECRET_LEN];
	uint8_t kek[KEK_LEN];
};

struct chunk {
	const void *b;
	size_t n;
};

static TEE_Result sha256(const struct chunk *c, size_t n, uint8_t out[32])
{
	TEE_OperationHandle op = TEE_HANDLE_NULL;
	size_t len = 32, i;
	TEE_Result res;

	res = TEE_AllocateOperation(&op, TEE_ALG_SHA256, TEE_MODE_DIGEST, 0);
	if (res != TEE_SUCCESS)
		return res;
	for (i = 0; i < n; i++)
		if (c[i].n)
			TEE_DigestUpdate(op, c[i].b, c[i].n);
	res = TEE_DigestDoFinal(op, NULL, 0, out, &len);
	TEE_FreeOperation(op);
	return res;
}

static TEE_Result hmac(uint32_t alg, uint32_t type, const uint8_t *key,
		       size_t key_len, const struct chunk *c, size_t n,
		       uint8_t *out, size_t out_len)
{
	TEE_ObjectHandle k = TEE_HANDLE_NULL;
	TEE_OperationHandle op = TEE_HANDLE_NULL;
	TEE_Attribute a;
	size_t len = out_len, i;
	TEE_Result res;

	res = TEE_AllocateTransientObject(type, key_len * 8, &k);
	if (res == TEE_SUCCESS) {
		TEE_InitRefAttribute(&a, TEE_ATTR_SECRET_VALUE, key, key_len);
		res = TEE_PopulateTransientObject(k, &a, 1);
	}
	if (res == TEE_SUCCESS)
		res = TEE_AllocateOperation(&op, alg, TEE_MODE_MAC,
					    key_len * 8);
	if (res == TEE_SUCCESS)
		res = TEE_SetOperationKey(op, k);
	if (res == TEE_SUCCESS) {
		TEE_MACInit(op, NULL, 0);
		for (i = 0; i < n; i++)
			if (c[i].n)
				TEE_MACUpdate(op, c[i].b, c[i].n);
		res = TEE_MACComputeFinal(op, NULL, 0, out, &len);
	}
	if (res == TEE_SUCCESS && len != out_len)
		res = TEE_ERROR_GENERIC;
	if (op != TEE_HANDLE_NULL)
		TEE_FreeOperation(op);
	if (k != TEE_HANDLE_NULL)
		TEE_FreeTransientObject(k);
	return res;
}

/* The key's identifier as the kernel gives it (fs/crypto/keyring.c):
   HKDF-SHA512 with no salt (HashLen zeros) and the info "fscrypt\0" 1,
   T(1)'s first 16 bytes. */
static TEE_Result fscrypt_id(const uint8_t *key, uint8_t *id)
{
	static const uint8_t zero[64];
	static const uint8_t info_1[] = { 'f', 's', 'c', 'r', 'y', 'p', 't',
					  0,   1,   1 };
	uint8_t prk[64], t[64];
	struct chunk c = { key, KARIO_TA_DATA_KEY_LEN };
	TEE_Result res;

	res = hmac(TEE_ALG_HMAC_SHA512, TEE_TYPE_HMAC_SHA512, zero,
		   sizeof(zero), &c, 1, prk, sizeof(prk));
	if (res == TEE_SUCCESS) {
		c.b = info_1;
		c.n = sizeof(info_1);
		res = hmac(TEE_ALG_HMAC_SHA512, TEE_TYPE_HMAC_SHA512, prk,
			   sizeof(prk), &c, 1, t, sizeof(t));
	}
	if (res == TEE_SUCCESS)
		TEE_MemMove(id, t, KARIO_TA_DATA_ID_LEN);
	TEE_MemFill(prk, 0, sizeof(prk));
	TEE_MemFill(t, 0, sizeof(t));
	return res;
}

/* What OP-TEE derives for this TA from the hardware unique key and
   KARIO_TA_DATA_HUK: the same on this device for every version of the TA,
   another on every other device. */
static TEE_Result huk_key(uint8_t key[KEK_LEN])
{
	static const TEE_UUID system_pta = PTA_SYSTEM_UUID;
	char extra[] = KARIO_TA_DATA_HUK;
	TEE_TASessionHandle s = TEE_HANDLE_NULL;
	TEE_Param p[4];
	uint32_t origin = 0;
	TEE_Result res;

	TEE_MemFill(p, 0, sizeof(p));
	res = TEE_OpenTASession(&system_pta, TEE_TIMEOUT_INFINITE,
				TEE_PARAM_TYPES(TEE_PARAM_TYPE_NONE,
						TEE_PARAM_TYPE_NONE,
						TEE_PARAM_TYPE_NONE,
						TEE_PARAM_TYPE_NONE),
				p, &s, &origin);
	if (res != TEE_SUCCESS)
		return res;
	p[0].memref.buffer = extra;
	p[0].memref.size = sizeof(extra) - 1;
	p[1].memref.buffer = key;
	p[1].memref.size = KEK_LEN;
	res = TEE_InvokeTACommand(s, TEE_TIMEOUT_INFINITE,
				  PTA_SYSTEM_DERIVE_TA_UNIQUE_KEY,
				  TEE_PARAM_TYPES(TEE_PARAM_TYPE_MEMREF_INPUT,
						  TEE_PARAM_TYPE_MEMREF_OUTPUT,
						  TEE_PARAM_TYPE_NONE,
						  TEE_PARAM_TYPE_NONE),
				  p, &origin);
	TEE_CloseTASession(s);
	if (res == TEE_SUCCESS && p[1].memref.size != KEK_LEN)
		res = TEE_ERROR_GENERIC;
	return res;
}

/* The class's domain, in w->dom. */
static TEE_Result domain(struct data_work *w)
{
	static const char label[] = KARIO_TA_DATA_DOM;
	uint8_t h[32];
	struct chunk c[2];
	TEE_Result res;

	c[0].b = label;
	c[0].n = sizeof(label);
	c[1].b = w->cls;
	c[1].n = w->cls_len;
	res = sha256(c, 2, h);
	if (res == TEE_SUCCESS)
		TEE_MemMove(w->dom, h, DOM_LEN);
	return res;
}

/* The key of the blob whose head is head, in w->kek, from the domain and
   the wrap's secret in w and the stretched PIN. */
static TEE_Result wrap_key(struct data_work *w, const uint8_t *head,
			   const uint8_t *pin, size_t pin_len)
{
	static const char label[] = KARIO_TA_DATA_KEK;
	uint8_t huk[KEK_LEN];
	struct chunk c[5];
	TEE_Result res;

	c[0].b = label;
	c[0].n = sizeof(label);
	c[1].b = w->dom;
	c[1].n = DOM_LEN;
	c[2].b = head;
	c[2].n = KARIO_TA_DATA_HEAD_LEN;
	c[3].b = w->secret;
	c[3].n = SECRET_LEN;
	c[4].b = pin;
	c[4].n = pin_len;
	res = huk_key(huk);
	if (res == TEE_SUCCESS)
		res = hmac(TEE_ALG_HMAC_SHA256, TEE_TYPE_HMAC_SHA256, huk,
			   sizeof(huk), c, 5, w->kek, KEK_LEN);
	TEE_MemFill(huk, 0, sizeof(huk));
	return res;
}

/* An AES-256-GCM operation under w->kek with the nonce, the head its
   associated data. */
static TEE_Result gcm(struct data_work *w, uint32_t mode, const uint8_t *nonce,
		      const uint8_t *head, TEE_OperationHandle *op)
{
	TEE_ObjectHandle k = TEE_HANDLE_NULL;
	TEE_Attribute a;
	TEE_Result res;

	res = TEE_AllocateTransientObject(TEE_TYPE_AES, KEK_LEN * 8, &k);
	if (res == TEE_SUCCESS) {
		TEE_InitRefAttribute(&a, TEE_ATTR_SECRET_VALUE, w->kek,
				     KEK_LEN);
		res = TEE_PopulateTransientObject(k, &a, 1);
	}
	if (res == TEE_SUCCESS)
		res = TEE_AllocateOperation(op, TEE_ALG_AES_GCM, mode,
					    KEK_LEN * 8);
	if (res == TEE_SUCCESS)
		res = TEE_SetOperationKey(*op, k);
	if (res == TEE_SUCCESS)
		res = TEE_AEInit(*op, nonce, NONCE_LEN, TAG_LEN * 8,
				 KARIO_TA_DATA_HEAD_LEN, KARIO_TA_DATA_KEY_LEN);
	if (res == TEE_SUCCESS)
		TEE_AEUpdateAAD(*op, head, KARIO_TA_DATA_HEAD_LEN);
	if (k != TEE_HANDLE_NULL)
		TEE_FreeTransientObject(k);
	return res;
}

/* w->key sealed into w->blob, whose head is in place. */
static TEE_Result seal(struct data_work *w)
{
	uint8_t *nonce = w->blob + KARIO_TA_DATA_HEAD_LEN;
	uint8_t *sealed = nonce + NONCE_LEN;
	uint8_t *tag = sealed + KARIO_TA_DATA_KEY_LEN;
	size_t n = KARIO_TA_DATA_KEY_LEN, tag_len = TAG_LEN;
	TEE_OperationHandle op = TEE_HANDLE_NULL;
	TEE_Result res;

	TEE_GenerateRandom(nonce, NONCE_LEN);
	res = gcm(w, TEE_MODE_ENCRYPT, nonce, w->blob, &op);
	if (res == TEE_SUCCESS)
		res = TEE_AEEncryptFinal(op, w->key, KARIO_TA_DATA_KEY_LEN,
					 sealed, &n, tag, &tag_len);
	if (res == TEE_SUCCESS &&
	    (n != KARIO_TA_DATA_KEY_LEN || tag_len != TAG_LEN))
		res = TEE_ERROR_GENERIC;
	if (op != TEE_HANDLE_NULL)
		TEE_FreeOperation(op);
	return res;
}

/* w->blob opened into w->key: TEE_ERROR_MAC_INVALID when w->kek or the
   blob is not the one. */
static TEE_Result unseal(struct data_work *w)
{
	const uint8_t *nonce = w->blob + KARIO_TA_DATA_HEAD_LEN;
	const uint8_t *sealed = nonce + NONCE_LEN;
	uint8_t tag[TAG_LEN];
	size_t n = KARIO_TA_DATA_KEY_LEN;
	TEE_OperationHandle op = TEE_HANDLE_NULL;
	TEE_Result res;

	TEE_MemMove(tag, sealed + KARIO_TA_DATA_KEY_LEN, TAG_LEN);
	res = gcm(w, TEE_MODE_DECRYPT, nonce, w->blob, &op);
	if (res == TEE_SUCCESS)
		res = TEE_AEDecryptFinal(op, sealed, KARIO_TA_DATA_KEY_LEN,
					 w->key, &n, tag, TAG_LEN);
	if (res == TEE_SUCCESS && n != KARIO_TA_DATA_KEY_LEN)
		res = TEE_ERROR_GENERIC;
	if (op != TEE_HANDLE_NULL)
		TEE_FreeOperation(op);
	return res;
}

static void to_hex(const uint8_t *b, size_t n, char *out)
{
	static const char digits[] = "0123456789abcdef";
	size_t i;

	for (i = 0; i < n; i++) {
		out[2 * i] = digits[b[i] >> 4];
		out[2 * i + 1] = digits[b[i] & 15];
	}
}

/* The object of the wrap that head names, in the domain: WRAP_OBJ_LEN
   bytes. */
static void wrap_obj(const struct data_work *w, const uint8_t *head,
		     char *out)
{
	TEE_MemMove(out, WRAP_PREFIX, WRAP_PREFIX_LEN);
	to_hex(w->dom, DOM_LEN, out + WRAP_PREFIX_LEN);
	out[WRAP_DOM_LEN - 1] = '.';
	to_hex(head + KARIO_TA_DATA_WRAP_AT, KARIO_TA_DATA_WRAP_LEN,
	       out + WRAP_DOM_LEN);
}

/* A new wrap: named in head, its secret in w->secret and in the TA's
   storage. */
static TEE_Result new_wrap(struct data_work *w, uint8_t *head)
{
	uint8_t data[sizeof(wrap_format) + SECRET_LEN];
	char id[WRAP_OBJ_LEN];
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	TEE_Result res = TEE_ERROR_ACCESS_CONFLICT;
	int tries;

	for (tries = 0; tries < 4 && res == TEE_ERROR_ACCESS_CONFLICT;
	     tries++) {
		TEE_GenerateRandom(head + KARIO_TA_DATA_WRAP_AT,
				   KARIO_TA_DATA_WRAP_LEN);
		TEE_GenerateRandom(w->secret, SECRET_LEN);
		TEE_MemMove(data, wrap_format, sizeof(wrap_format));
		TEE_MemMove(data + sizeof(wrap_format), w->secret, SECRET_LEN);
		wrap_obj(w, head, id);
		res = TEE_CreatePersistentObject(STORAGE, id,
						 sizeof(id),
						 TEE_DATA_FLAG_ACCESS_READ,
						 TEE_HANDLE_NULL, data,
						 sizeof(data), &obj);
	}
	TEE_MemFill(data, 0, sizeof(data));
	if (res == TEE_SUCCESS)
		TEE_CloseObject(obj);
	return res;
}

/* The secret of the wrap that head names, in w->secret:
   TEE_ERROR_ITEM_NOT_FOUND once it is destroyed, or for another class's
   wrap. */
static TEE_Result wrap_secret(struct data_work *w, const uint8_t *head)
{
	uint8_t data[sizeof(wrap_format) + SECRET_LEN];
	char id[WRAP_OBJ_LEN];
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	size_t n = 0;
	TEE_Result res;

	wrap_obj(w, head, id);
	res = TEE_OpenPersistentObject(STORAGE, id, sizeof(id),
				       TEE_DATA_FLAG_ACCESS_READ, &obj);
	if (res != TEE_SUCCESS)
		return res;
	res = TEE_ReadObjectData(obj, data, sizeof(data), &n);
	TEE_CloseObject(obj);
	if (res == TEE_SUCCESS &&
	    (n != sizeof(data) ||
	     TEE_MemCompare(data, wrap_format, sizeof(wrap_format)) != 0))
		res = TEE_ERROR_CORRUPT_OBJECT;
	if (res == TEE_SUCCESS)
		TEE_MemMove(w->secret, data + sizeof(wrap_format), SECRET_LEN);
	TEE_MemFill(data, 0, sizeof(data));
	return res;
}

/* Destroys a wrap's object: WRAP_OBJ_LEN bytes of ID, a wrap's only. */
static TEE_Result destroy_wrap(const char *id)
{
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	TEE_Result res;

	if (TEE_MemCompare(id, WRAP_PREFIX, WRAP_PREFIX_LEN) != 0)
		return TEE_ERROR_BAD_PARAMETERS;
	res = TEE_OpenPersistentObject(STORAGE, id, WRAP_OBJ_LEN,
				       TEE_DATA_FLAG_ACCESS_WRITE_META, &obj);
	if (res == TEE_ERROR_ITEM_NOT_FOUND)
		return TEE_SUCCESS;
	if (res != TEE_SUCCESS)
		return res;
	return TEE_CloseAndDeletePersistentObject1(obj);
}

/* Every wrap of w->dom's domain destroyed but the object keep when it is
   not NULL, a batch of IDs at a time: the enumerator does not see objects
   deleted under it. TEE_ERROR_BUSY when RETIRE_PASSES full batches may
   have left some. */
static TEE_Result sweep(struct data_work *w, const char *keep)
{
	char dom[WRAP_DOM_LEN], id[TEE_OBJECT_ID_MAX_LEN];
	char (*found)[WRAP_OBJ_LEN] = NULL;
	TEE_ObjectEnumHandle e = TEE_HANDLE_NULL;
	TEE_ObjectInfo info;
	size_t n = 0, len = 0, i;
	int passes = 0;
	TEE_Result res;

	TEE_MemMove(dom, WRAP_PREFIX, WRAP_PREFIX_LEN);
	to_hex(w->dom, DOM_LEN, dom + WRAP_PREFIX_LEN);
	dom[WRAP_DOM_LEN - 1] = '.';
	found = TEE_Malloc(RETIRE_BATCH * WRAP_OBJ_LEN, TEE_MALLOC_FILL_ZERO);
	if (!found)
		return TEE_ERROR_OUT_OF_MEMORY;
	res = TEE_AllocatePersistentObjectEnumerator(&e);
	do {
		n = 0;
		if (res == TEE_SUCCESS) {
			TEE_ResetPersistentObjectEnumerator(e);
			res = TEE_StartPersistentObjectEnumerator(
				e, STORAGE);
		}
		while (res == TEE_SUCCESS && n < RETIRE_BATCH) {
			len = sizeof(id);
			res = TEE_GetNextPersistentObject(e, &info, id, &len);
			if (res == TEE_SUCCESS && len == WRAP_OBJ_LEN &&
			    TEE_MemCompare(id, dom, WRAP_DOM_LEN) == 0 &&
			    (!keep ||
			     TEE_MemCompare(id, keep, WRAP_OBJ_LEN) != 0))
				TEE_MemMove(found[n++], id, WRAP_OBJ_LEN);
		}
		if (res == TEE_ERROR_ITEM_NOT_FOUND)
			res = TEE_SUCCESS;
		for (i = 0; i < n && res == TEE_SUCCESS; i++)
			res = destroy_wrap(found[i]);
	} while (res == TEE_SUCCESS && n == RETIRE_BATCH &&
		 ++passes < RETIRE_PASSES);
	if (res == TEE_SUCCESS && n == RETIRE_BATCH)
		res = TEE_ERROR_BUSY;
	if (e != TEE_HANDLE_NULL)
		TEE_FreePersistentObjectEnumerator(e);
	TEE_Free(found);
	return res;
}

/* Every wrap of the domain but the one that keep names destroyed. */
static TEE_Result retire(struct data_work *w, const uint8_t *keep)
{
	char kept[WRAP_OBJ_LEN];
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	TEE_Result res;

	TEE_MemFill(w->head, 0, sizeof(w->head));
	TEE_MemMove(w->head + KARIO_TA_DATA_WRAP_AT, keep,
		    KARIO_TA_DATA_WRAP_LEN);
	wrap_obj(w, w->head, kept);
	res = TEE_OpenPersistentObject(STORAGE, kept, sizeof(kept),
				       TEE_DATA_FLAG_ACCESS_READ, &obj);
	if (res != TEE_SUCCESS)
		return res;
	TEE_CloseObject(obj);
	return sweep(w, kept);
}

/* The class from p, after a head when head is not NULL, and its
   domain. */
static TEE_Result take_class(struct data_work *w, const TEE_Param *p,
			     uint8_t *head)
{
	const uint8_t *in = p->memref.buffer;
	size_t len = p->memref.size, skip = head ? KARIO_TA_DATA_HEAD_LEN : 0;

	if (len < skip || len - skip > KARIO_TA_DATA_CLASS_MAX)
		return TEE_ERROR_BAD_PARAMETERS;
	if (head)
		TEE_MemMove(head, in, KARIO_TA_DATA_HEAD_LEN);
	w->cls_len = len - skip;
	TEE_MemMove(w->cls, in + skip, w->cls_len);
	return domain(w);
}

static int head_ok(const uint8_t *head)
{
	return head[0] == KARIO_TA_DATA_VERSION &&
	       !(head[1] & ~KARIO_TA_DATA_FLAG_PIN);
}

static size_t pin_len(const uint8_t *head)
{
	return (head[1] & KARIO_TA_DATA_FLAG_PIN) ? KARIO_TA_DATA_PIN_LEN : 0;
}

/* The blob from p, in w->blob. */
static TEE_Result take_blob(struct data_work *w, const TEE_Param *p)
{
	if (p->memref.size != KARIO_TA_DATA_BLOB_LEN)
		return TEE_ERROR_BAD_PARAMETERS;
	TEE_MemMove(w->blob, p->memref.buffer, KARIO_TA_DATA_BLOB_LEN);
	if (!head_ok(w->blob))
		return TEE_ERROR_BAD_PARAMETERS;
	return TEE_SUCCESS;
}

/* A domain's PIN record: PIN_PREFIX, the domain in hex. Its data stream:
   pin_format, the flags, 3 zero bytes, the verifier, the wrong tries in a
   row and the TEE's system time of the last (milliseconds), big-endian.
   Written in place, created once. The flags say whose tries the count
   is, one's alone (protocol 1.6): PIN_VERIFIER, a PIN enrolled, which
   PIN_CHECK checks, or PIN_KEYS, keys of the domain under a PIN, whose
   blobs DATA_UNWRAP and DATA_REWRAP try; else no one's yet. */
#define PIN_PREFIX "kario.pin."
#define PIN_PREFIX_LEN (sizeof(PIN_PREFIX) - 1)
#define PIN_OBJ_LEN (PIN_PREFIX_LEN + 2 * DOM_LEN)
#define PIN_VERIFIER 1
#define PIN_KEYS 2
#define VERIFIER_LEN 32
#define PIN_REC_LEN (8 + VERIFIER_LEN + 4 + 8)

static const uint8_t pin_format[4] = { 'K', 'T', 'P', 1 };

static const struct {
	uint32_t tries, secs;
} pin_waits[] = KARIO_TA_PIN_WAITS;

struct pin_rec {
	/* The storage has the record (pin_read). */
	uint8_t kept;
	uint8_t flags;
	uint8_t verifier[VERIFIER_LEN];
	uint32_t failures;
	uint64_t at;
};

/* The wait after so many wrong tries in a row, in milliseconds. */
static uint64_t pin_delay(uint32_t failures)
{
	uint64_t d = 0;
	size_t i;

	for (i = 0; i < sizeof(pin_waits) / sizeof(pin_waits[0]); i++)
		if (failures >= pin_waits[i].tries)
			d = (uint64_t)pin_waits[i].secs * 1000;
	return d;
}

/* The TEE's system time in milliseconds: the secure world's, monotonic
   within a boot, starting again at every boot. */
static uint64_t now_ms(void)
{
	TEE_Time t;

	TEE_GetSystemTime(&t);
	return (uint64_t)t.seconds * 1000 + t.millis;
}

static void put_be(uint8_t *b, uint64_t v, size_t n)
{
	while (n--) {
		b[n] = v & 0xff;
		v >>= 8;
	}
}

static uint64_t get_be(const uint8_t *b, size_t n)
{
	uint64_t v = 0;
	size_t i;

	for (i = 0; i < n; i++)
		v = v << 8 | b[i];
	return v;
}

static void pin_obj(const struct data_work *w, char *out)
{
	TEE_MemMove(out, PIN_PREFIX, PIN_PREFIX_LEN);
	to_hex(w->dom, DOM_LEN, out + PIN_PREFIX_LEN);
}

/* w->dom's PIN record into r, all zero where there is none. */
static TEE_Result pin_read(const struct data_work *w, struct pin_rec *r)
{
	uint8_t data[PIN_REC_LEN];
	char id[PIN_OBJ_LEN];
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	size_t n = 0;
	TEE_Result res;

	TEE_MemFill(r, 0, sizeof(*r));
	pin_obj(w, id);
	res = TEE_OpenPersistentObject(STORAGE, id, sizeof(id),
				       TEE_DATA_FLAG_ACCESS_READ, &obj);
	if (res == TEE_ERROR_ITEM_NOT_FOUND)
		return TEE_SUCCESS;
	if (res != TEE_SUCCESS)
		return res;
	res = TEE_ReadObjectData(obj, data, sizeof(data), &n);
	TEE_CloseObject(obj);
	if (res == TEE_SUCCESS &&
	    (n != sizeof(data) ||
	     TEE_MemCompare(data, pin_format, sizeof(pin_format)) != 0))
		res = TEE_ERROR_CORRUPT_OBJECT;
	if (res == TEE_SUCCESS) {
		r->kept = 1;
		r->flags = data[4];
		TEE_MemMove(r->verifier, data + 8, VERIFIER_LEN);
		r->failures = (uint32_t)get_be(data + 8 + VERIFIER_LEN, 4);
		r->at = get_be(data + 12 + VERIFIER_LEN, 8);
	}
	TEE_MemFill(data, 0, sizeof(data));
	return res;
}

static TEE_Result pin_write(const struct data_work *w,
			    const struct pin_rec *r)
{
	uint8_t data[PIN_REC_LEN];
	char id[PIN_OBJ_LEN];
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	TEE_Result res;

	TEE_MemFill(data, 0, sizeof(data));
	TEE_MemMove(data, pin_format, sizeof(pin_format));
	data[4] = r->flags;
	TEE_MemMove(data + 8, r->verifier, VERIFIER_LEN);
	put_be(data + 8 + VERIFIER_LEN, r->failures, 4);
	put_be(data + 12 + VERIFIER_LEN, r->at, 8);
	pin_obj(w, id);
	res = TEE_OpenPersistentObject(STORAGE, id, sizeof(id),
				       TEE_DATA_FLAG_ACCESS_WRITE, &obj);
	if (res == TEE_SUCCESS) {
		res = TEE_SeekObjectData(obj, 0, TEE_DATA_SEEK_SET);
		if (res == TEE_SUCCESS)
			res = TEE_WriteObjectData(obj, data, sizeof(data));
		TEE_CloseObject(obj);
	} else if (res == TEE_ERROR_ITEM_NOT_FOUND) {
		res = TEE_CreatePersistentObject(STORAGE, id, sizeof(id),
						 TEE_DATA_FLAG_ACCESS_READ,
						 TEE_HANDLE_NULL, data,
						 sizeof(data), &obj);
		if (res == TEE_SUCCESS)
			TEE_CloseObject(obj);
	}
	TEE_MemFill(data, 0, sizeof(data));
	return res;
}

/* w->dom's record into r and the wait left in *wait. A system time
   before the last try's is a later boot's: the whole wait starts again
   now, and the record keeps that, so no restart shortens a wait. */
static TEE_Result pin_load(const struct data_work *w, struct pin_rec *r,
			   uint64_t *wait)
{
	uint64_t now = now_ms(), d;
	TEE_Result res;

	*wait = 0;
	res = pin_read(w, r);
	if (res != TEE_SUCCESS)
		return res;
	d = pin_delay(r->failures);
	if (!d)
		return TEE_SUCCESS;
	if (now < r->at) {
		r->at = now;
		*wait = d;
		return pin_write(w, r);
	}
	if (now - r->at < d)
		*wait = d - (now - r->at);
	return TEE_SUCCESS;
}

/* A try of the domain's PIN, counted and the count written before the
   PIN is checked: TEE_ERROR_ACCESS_DENIED, nothing counted, while the
   wait after the last wrong one is on. kind is what it tries, the
   verifier (PIN_VERIFIER) or a key (PIN_KEYS), whose tries the count is
   from then on: TEE_ERROR_ACCESS_CONFLICT, nothing counted, where it is
   the other's, which a right try of this one would clear. */
static TEE_Result pin_try(const struct data_work *w, struct pin_rec *r,
			  uint8_t kind)
{
	uint64_t wait = 0;
	TEE_Result res;

	res = pin_load(w, r, &wait);
	if (res != TEE_SUCCESS)
		return res;
	if (r->flags & (PIN_VERIFIER | PIN_KEYS) & ~kind)
		return TEE_ERROR_ACCESS_CONFLICT;
	if (wait)
		return TEE_ERROR_ACCESS_DENIED;
	r->flags |= kind;
	if (r->failures < UINT32_MAX)
		r->failures++;
	r->at = now_ms();
	return pin_write(w, r);
}

/* The try pin_try counted was right. */
static TEE_Result pin_right(const struct data_work *w, struct pin_rec *r)
{
	r->failures = 0;
	r->at = 0;
	return pin_write(w, r);
}

/* A key of the domain goes under a PIN: the record counts the keys'
   tries from before it is made (PIN_KEYS), TEE_ERROR_ACCESS_CONFLICT,
   nothing written, where it counts a verifier's. */
static TEE_Result pin_keys(const struct data_work *w)
{
	struct pin_rec r;
	TEE_Result res;

	res = pin_read(w, &r);
	if (res == TEE_SUCCESS && (r.flags & PIN_VERIFIER)) {
		res = TEE_ERROR_ACCESS_CONFLICT;
	} else if (res == TEE_SUCCESS && !(r.flags & PIN_KEYS)) {
		r.flags |= PIN_KEYS;
		res = pin_write(w, &r);
	}
	TEE_MemFill(&r, 0, sizeof(r));
	return res;
}

/* The verifier of the stretched PIN in w->pins for w->dom. */
static TEE_Result pin_verifier(struct data_work *w, uint8_t *out)
{
	static const char label[] = KARIO_TA_PIN_LABEL;
	uint8_t huk[KEK_LEN];
	struct chunk c[3];
	TEE_Result res;

	c[0].b = label;
	c[0].n = sizeof(label);
	c[1].b = w->dom;
	c[1].n = DOM_LEN;
	c[2].b = w->pins;
	c[2].n = KARIO_TA_DATA_PIN_LEN;
	res = huk_key(huk);
	if (res == TEE_SUCCESS)
		res = hmac(TEE_ALG_HMAC_SHA256, TEE_TYPE_HMAC_SHA256, huk,
			   sizeof(huk), c, 3, out, VERIFIER_LEN);
	TEE_MemFill(huk, 0, sizeof(huk));
	return res;
}

static int same_secret(const uint8_t *a, const uint8_t *b, size_t n)
{
	uint8_t d = 0;
	size_t i;

	for (i = 0; i < n; i++)
		d |= a[i] ^ b[i];
	return d == 0;
}

/* w->blob opened with the stretched PIN into w->key; a PIN's try counted
   in the domain's record (pin_try) once the wrap is there. */
static TEE_Result open_blob(struct data_work *w, const uint8_t *pin,
			    size_t len)
{
	struct pin_rec r;
	TEE_Result res;

	TEE_MemFill(&r, 0, sizeof(r));
	if (len != pin_len(w->blob))
		return TEE_ERROR_BAD_PARAMETERS;
	res = wrap_secret(w, w->blob);
	if (res == TEE_SUCCESS && len)
		res = pin_try(w, &r, PIN_KEYS);
	if (res == TEE_SUCCESS)
		res = wrap_key(w, w->blob, pin, len);
	if (res == TEE_SUCCESS)
		res = unseal(w);
	if (res == TEE_SUCCESS && len)
		res = pin_right(w, &r);
	TEE_MemFill(&r, 0, sizeof(r));
	return res;
}

/* w->key wrapped anew in w->blob under w->head, a new wrap, with the
   stretched PIN (pin_keys first); the wrap destroyed again when that
   fails. */
static TEE_Result wrap(struct data_work *w, const uint8_t *pin, size_t len)
{
	char id[WRAP_OBJ_LEN];
	TEE_Result res;

	if (!head_ok(w->head) || len != pin_len(w->head))
		return TEE_ERROR_BAD_PARAMETERS;
	res = len ? pin_keys(w) : TEE_SUCCESS;
	if (res == TEE_SUCCESS)
		res = new_wrap(w, w->head);
	if (res != TEE_SUCCESS)
		return res;
	TEE_MemMove(w->blob, w->head, KARIO_TA_DATA_HEAD_LEN);
	res = wrap_key(w, w->blob, pin, len);
	if (res == TEE_SUCCESS)
		res = seal(w);
	if (res != TEE_SUCCESS) {
		wrap_obj(w, w->head, id);
		destroy_wrap(id);
	}
	return res;
}

static TEE_Result data_new(struct data_work *w, TEE_Param p[4])
{
	size_t len = p[1].memref.size;
	TEE_Result res;

	if (p[2].memref.size < KARIO_TA_DATA_BLOB_LEN ||
	    p[3].memref.size < KARIO_TA_DATA_ID_LEN) {
		p[2].memref.size = KARIO_TA_DATA_BLOB_LEN;
		p[3].memref.size = KARIO_TA_DATA_ID_LEN;
		return TEE_ERROR_SHORT_BUFFER;
	}
	res = take_class(w, &p[0], w->head);
	if (res != TEE_SUCCESS)
		return res;
	if (len > KARIO_TA_DATA_PIN_LEN)
		return TEE_ERROR_BAD_PARAMETERS;
	TEE_MemMove(w->pins, p[1].memref.buffer, len);
	TEE_GenerateRandom(w->key, KARIO_TA_DATA_KEY_LEN);
	res = wrap(w, w->pins, len);
	if (res == TEE_SUCCESS)
		res = fscrypt_id(w->key, w->id);
	if (res == TEE_SUCCESS)
		res = put(&p[2], w->blob, KARIO_TA_DATA_BLOB_LEN);
	if (res == TEE_SUCCESS)
		res = put(&p[3], w->id, KARIO_TA_DATA_ID_LEN);
	return res;
}

static TEE_Result data_unwrap(struct data_work *w, TEE_Param p[4])
{
	size_t len = p[2].memref.size;
	TEE_Result res;

	if (p[3].memref.size < KARIO_TA_DATA_KEY_LEN) {
		p[3].memref.size = KARIO_TA_DATA_KEY_LEN;
		return TEE_ERROR_SHORT_BUFFER;
	}
	res = take_class(w, &p[0], NULL);
	if (res == TEE_SUCCESS)
		res = take_blob(w, &p[1]);
	if (res != TEE_SUCCESS)
		return res;
	if (len > KARIO_TA_DATA_PIN_LEN)
		return TEE_ERROR_BAD_PARAMETERS;
	TEE_MemMove(w->pins, p[2].memref.buffer, len);
	res = open_blob(w, w->pins, len);
	if (res == TEE_SUCCESS)
		res = put(&p[3], w->key, KARIO_TA_DATA_KEY_LEN);
	return res;
}

static TEE_Result data_rewrap(struct data_work *w, TEE_Param p[4])
{
	size_t len = p[2].memref.size, old = 0;
	TEE_Result res;

	if (p[3].memref.size < KARIO_TA_DATA_BLOB_LEN) {
		p[3].memref.size = KARIO_TA_DATA_BLOB_LEN;
		return TEE_ERROR_SHORT_BUFFER;
	}
	res = take_class(w, &p[0], w->head);
	if (res == TEE_SUCCESS)
		res = take_blob(w, &p[1]);
	if (res != TEE_SUCCESS)
		return res;
	old = pin_len(w->blob);
	if (!head_ok(w->head) || len != old + pin_len(w->head))
		return TEE_ERROR_BAD_PARAMETERS;
	TEE_MemMove(w->pins, p[2].memref.buffer, len);
	res = open_blob(w, w->pins, old);
	if (res == TEE_SUCCESS)
		res = wrap(w, w->pins + old, len - old);
	if (res == TEE_SUCCESS)
		res = put(&p[3], w->blob, KARIO_TA_DATA_BLOB_LEN);
	return res;
}

static TEE_Result data_retire(struct data_work *w, TEE_Param p[4])
{
	uint8_t keep[KARIO_TA_DATA_WRAP_LEN];
	TEE_Result res;

	res = take_class(w, &p[0], NULL);
	if (res != TEE_SUCCESS)
		return res;
	if (p[1].memref.size != KARIO_TA_DATA_WRAP_LEN)
		return TEE_ERROR_BAD_PARAMETERS;
	TEE_MemMove(keep, p[1].memref.buffer, KARIO_TA_DATA_WRAP_LEN);
	return retire(w, keep);
}

/* Destroys w->dom's PIN record: none there is no error. */
static TEE_Result destroy_pin(const struct data_work *w)
{
	char id[PIN_OBJ_LEN];
	TEE_ObjectHandle obj = TEE_HANDLE_NULL;
	TEE_Result res;

	pin_obj(w, id);
	res = TEE_OpenPersistentObject(STORAGE, id, sizeof(id),
				       TEE_DATA_FLAG_ACCESS_WRITE_META, &obj);
	if (res == TEE_ERROR_ITEM_NOT_FOUND)
		return TEE_SUCCESS;
	if (res != TEE_SUCCESS)
		return res;
	return TEE_CloseAndDeletePersistentObject1(obj);
}

/* The domain's PIN record goes after every wrap of it: one still there
   is never left without its count. */
static TEE_Result data_destroy(struct data_work *w, TEE_Param p[4])
{
	TEE_Result res;

	if (p[0].memref.size != KARIO_TA_DATA_DOM_LEN)
		return TEE_ERROR_BAD_PARAMETERS;
	TEE_MemMove(w->dom, p[0].memref.buffer, DOM_LEN);
	res = sweep(w, NULL);
	if (res == TEE_SUCCESS)
		res = destroy_pin(w);
	return res;
}

/* The stretched PIN from p, in w->pins. */
static TEE_Result take_pin(struct data_work *w, const TEE_Param *p)
{
	if (p->memref.size != KARIO_TA_DATA_PIN_LEN)
		return TEE_ERROR_BAD_PARAMETERS;
	TEE_MemMove(w->pins, p->memref.buffer, KARIO_TA_DATA_PIN_LEN);
	return TEE_SUCCESS;
}

/* The class's verifier kept, the count as it is: none where the count is
   of keys under a PIN (TEE_ERROR_ACCESS_CONFLICT), which a right check of
   a verifier the REE knows would clear. */
static TEE_Result pin_enroll(struct data_work *w, TEE_Param p[4])
{
	struct pin_rec r;
	TEE_Result res;

	TEE_MemFill(&r, 0, sizeof(r));
	res = take_class(w, &p[0], NULL);
	if (res == TEE_SUCCESS)
		res = take_pin(w, &p[1]);
	if (res == TEE_SUCCESS)
		res = pin_read(w, &r);
	if (res == TEE_SUCCESS && (r.flags & PIN_KEYS))
		res = TEE_ERROR_ACCESS_CONFLICT;
	if (res == TEE_SUCCESS)
		res = pin_verifier(w, r.verifier);
	if (res == TEE_SUCCESS) {
		r.flags |= PIN_VERIFIER;
		res = pin_write(w, &r);
	}
	TEE_MemFill(&r, 0, sizeof(r));
	return res;
}

static TEE_Result pin_check(struct data_work *w, TEE_Param p[4])
{
	uint8_t v[VERIFIER_LEN];
	struct pin_rec r;
	uint64_t wait = 0;
	TEE_Result res;

	TEE_MemFill(v, 0, sizeof(v));
	TEE_MemFill(&r, 0, sizeof(r));
	res = take_class(w, &p[0], NULL);
	if (res == TEE_SUCCESS)
		res = take_pin(w, &p[1]);
	if (res == TEE_SUCCESS)
		res = pin_load(w, &r, &wait);
	if (res == TEE_SUCCESS && !(r.flags & PIN_VERIFIER))
		res = TEE_ERROR_ITEM_NOT_FOUND;
	if (res == TEE_SUCCESS && !wait) {
		res = pin_try(w, &r, PIN_VERIFIER);
		if (res == TEE_SUCCESS)
			res = pin_verifier(w, v);
		if (res == TEE_SUCCESS &&
		    same_secret(v, r.verifier, VERIFIER_LEN))
			res = pin_right(w, &r);
		else if (res == TEE_SUCCESS)
			wait = pin_delay(r.failures);
	}
	if (res == TEE_SUCCESS) {
		p[2].value.a = r.failures;
		p[2].value.b = (uint32_t)wait;
	}
	TEE_MemFill(v, 0, sizeof(v));
	TEE_MemFill(&r, 0, sizeof(r));
	return res;
}

static TEE_Result pin_tries(struct data_work *w, TEE_Param p[4])
{
	struct pin_rec r;
	uint64_t wait = 0;
	TEE_Result res;

	TEE_MemFill(&r, 0, sizeof(r));
	res = take_class(w, &p[0], NULL);
	if (res == TEE_SUCCESS)
		res = pin_load(w, &r, &wait);
	if (res == TEE_SUCCESS && !r.kept)
		res = TEE_ERROR_ITEM_NOT_FOUND;
	if (res == TEE_SUCCESS) {
		p[1].value.a = r.failures;
		p[1].value.b = (uint32_t)wait;
	}
	TEE_MemFill(&r, 0, sizeof(r));
	return res;
}

/* The class's verifier dropped. The record goes only where it counts no
   wrong try: a count stays, which a right try or DATA_DESTROY alone takes
   back. TEE_ERROR_ACCESS_CONFLICT where the count is of keys under a PIN,
   whose record a verifier would then be enrolled into anew. */
static TEE_Result pin_forget(struct data_work *w, TEE_Param p[4])
{
	struct pin_rec r;
	TEE_Result res;

	TEE_MemFill(&r, 0, sizeof(r));
	res = take_class(w, &p[0], NULL);
	if (res == TEE_SUCCESS)
		res = pin_read(w, &r);
	if (res == TEE_SUCCESS && (r.flags & PIN_KEYS)) {
		res = TEE_ERROR_ACCESS_CONFLICT;
	} else if (res == TEE_SUCCESS && !r.failures) {
		res = destroy_pin(w);
	} else if (res == TEE_SUCCESS) {
		r.flags &= ~PIN_VERIFIER;
		TEE_MemFill(r.verifier, 0, VERIFIER_LEN);
		res = pin_write(w, &r);
	}
	TEE_MemFill(&r, 0, sizeof(r));
	return res;
}

static TEE_Result data_command(uint32_t cmd, uint32_t types, TEE_Param p[4])
{
	const uint32_t in = TEE_PARAM_TYPE_MEMREF_INPUT;
	const uint32_t out = TEE_PARAM_TYPE_MEMREF_OUTPUT;
	const uint32_t value = TEE_PARAM_TYPE_VALUE_OUTPUT;
	const uint32_t none = TEE_PARAM_TYPE_NONE;
	struct data_work *w = NULL;
	uint32_t want = 0;
	TEE_Result res;

	switch (cmd) {
	case KARIO_TA_CMD_DATA_NEW:
		want = TEE_PARAM_TYPES(in, in, out, out);
		break;
	case KARIO_TA_CMD_DATA_UNWRAP:
	case KARIO_TA_CMD_DATA_REWRAP:
		want = TEE_PARAM_TYPES(in, in, in, out);
		break;
	case KARIO_TA_CMD_DATA_DESTROY:
	case KARIO_TA_CMD_PIN_FORGET:
		want = TEE_PARAM_TYPES(in, none, none, none);
		break;
	case KARIO_TA_CMD_PIN_CHECK:
		want = TEE_PARAM_TYPES(in, in, value, none);
		break;
	case KARIO_TA_CMD_PIN_TRIES:
		want = TEE_PARAM_TYPES(in, value, none, none);
		break;
	default:
		want = TEE_PARAM_TYPES(in, in, none, none);
		break;
	}
	if (types != want)
		return TEE_ERROR_BAD_PARAMETERS;
	w = TEE_Malloc(sizeof(*w), TEE_MALLOC_FILL_ZERO);
	if (!w)
		return TEE_ERROR_OUT_OF_MEMORY;
	switch (cmd) {
	case KARIO_TA_CMD_DATA_NEW:
		res = data_new(w, p);
		break;
	case KARIO_TA_CMD_DATA_UNWRAP:
		res = data_unwrap(w, p);
		break;
	case KARIO_TA_CMD_DATA_REWRAP:
		res = data_rewrap(w, p);
		break;
	case KARIO_TA_CMD_DATA_DESTROY:
		res = data_destroy(w, p);
		break;
	case KARIO_TA_CMD_PIN_ENROLL:
		res = pin_enroll(w, p);
		break;
	case KARIO_TA_CMD_PIN_CHECK:
		res = pin_check(w, p);
		break;
	case KARIO_TA_CMD_PIN_TRIES:
		res = pin_tries(w, p);
		break;
	case KARIO_TA_CMD_PIN_FORGET:
		res = pin_forget(w, p);
		break;
	default:
		res = data_retire(w, p);
		break;
	}
	TEE_MemFill(w, 0, sizeof(*w));
	TEE_Free(w);
	return res;
}

/* The identity Linux's TEE driver gives a TEEC_LOGIN_USER client whose
   effective uid is uid (kario_ta.h): the UUID's bytes as OP-TEE reads
   them into a TEE_UUID, big-endian. */
static TEE_Result user_identity(uint32_t uid, TEE_UUID *out)
{
	static const uint8_t ns[] = KARIO_TA_CLIENT_NS;
	static const char hex[] = "0123456789abcdef";
	TEE_OperationHandle op = TEE_HANDLE_NULL;
	char name[sizeof(KARIO_TA_CLIENT_USER) - 1 + 8];
	size_t n = sizeof(KARIO_TA_CLIENT_USER) - 1, len = 20;
	uint8_t h[20];
	int shift = 28;
	TEE_Result res;

	TEE_MemMove(name, KARIO_TA_CLIENT_USER, n);
	while (shift > 0 && !((uid >> shift) & 15))
		shift -= 4;
	for (; shift >= 0; shift -= 4)
		name[n++] = hex[(uid >> shift) & 15];
	res = TEE_AllocateOperation(&op, TEE_ALG_SHA1, TEE_MODE_DIGEST, 0);
	if (res != TEE_SUCCESS)
		return res;
	TEE_DigestUpdate(op, ns, sizeof(ns));
	res = TEE_DigestDoFinal(op, name, n, h, &len);
	TEE_FreeOperation(op);
	if (res != TEE_SUCCESS)
		return res;
	out->timeLow = ((uint32_t)h[0] << 24) | ((uint32_t)h[1] << 16) |
		       ((uint32_t)h[2] << 8) | h[3];
	out->timeMid = (uint16_t)((h[4] << 8) | h[5]);
	out->timeHiAndVersion = (uint16_t)((((h[6] & 0x0f) | 0x50) << 8) | h[7]);
	out->clockSeqAndNode[0] = (uint8_t)((h[8] & 0x3f) | 0x80);
	TEE_MemMove(out->clockSeqAndNode + 1, h + 9, 7);
	return TEE_SUCCESS;
}

static int same_uuid(const TEE_UUID *a, const TEE_UUID *b)
{
	return a->timeLow == b->timeLow && a->timeMid == b->timeMid &&
	       a->timeHiAndVersion == b->timeHiAndVersion &&
	       TEE_MemCompare(a->clockSeqAndNode, b->clockSeqAndNode,
			      sizeof(a->clockSeqAndNode)) == 0;
}

/* The client who is, CLIENT_ROOT or CLIENT_KEYSTORED; any other:
   TEE_ERROR_ACCESS_DENIED. */
static TEE_Result client_of(const TEE_Identity *who, uintptr_t *client)
{
	static const uint32_t uids[] = { 0, KARIO_TA_KEYSTORED_UID };
	static const uintptr_t clients[] = { CLIENT_ROOT, CLIENT_KEYSTORED };
	TEE_UUID id;
	TEE_Result res;
	size_t i;

	if (who->login != TEE_LOGIN_USER)
		return TEE_ERROR_ACCESS_DENIED;
	for (i = 0; i < sizeof(uids) / sizeof(uids[0]); i++) {
		res = user_identity(uids[i], &id);
		if (res != TEE_SUCCESS)
			return res;
		if (same_uuid(&id, &who->uuid)) {
			*client = clients[i];
			return TEE_SUCCESS;
		}
	}
	return TEE_ERROR_ACCESS_DENIED;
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
	uintptr_t client = 0;
	TEE_Result res;

	(void)params;
	if (types != TEE_PARAM_TYPES(TEE_PARAM_TYPE_NONE, TEE_PARAM_TYPE_NONE,
				     TEE_PARAM_TYPE_NONE, TEE_PARAM_TYPE_NONE))
		return TEE_ERROR_BAD_PARAMETERS;
	res = TEE_GetPropertyAsIdentity(TEE_PROPSET_CURRENT_CLIENT,
					"gpd.client.identity", &who);
	if (res != TEE_SUCCESS)
		return res;
	res = client_of(&who, &client);
	if (res != TEE_SUCCESS)
		return res;
	*session = (void *)client;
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

	if ((uintptr_t)session == CLIENT_KEYSTORED && cmd < 32 &&
	    (KARIO_TA_ROOT_ONLY & (1U << cmd)))
		return TEE_ERROR_ACCESS_DENIED;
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
	if (cmd == KARIO_TA_CMD_STATEMENT ||
	    cmd == KARIO_TA_CMD_STATEMENT_V1) {
		if (types != TEE_PARAM_TYPES(TEE_PARAM_TYPE_MEMREF_INPUT,
					     TEE_PARAM_TYPE_MEMREF_OUTPUT,
					     TEE_PARAM_TYPE_MEMREF_OUTPUT,
					     TEE_PARAM_TYPE_NONE))
			return TEE_ERROR_BAD_PARAMETERS;
		return statement(&p[0], &p[1], &p[2],
				 cmd == KARIO_TA_CMD_STATEMENT_V1);
	}
	if (cmd >= KARIO_TA_CMD_DATA_NEW && cmd <= KARIO_TA_CMD_PIN_FORGET)
		return data_command(cmd, types, p);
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
