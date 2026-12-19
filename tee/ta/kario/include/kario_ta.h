/* Kario's trusted application: its UUID and protocol, for the TA, its
   clients (tee/client) and keystore/ta, whose test holds the Go copy to
   this file (31-lock-and-biometrics.md §12.7).

   Every command but VERSION and STATEMENT takes value parameter 0 (a: the
   algorithm, b: the key):
     VERSION     [0] value out: a protocol, b the algorithms offered (1 << alg)
     GENERATE    [0] value in, [1] memref out: the new key's public half;
                 TEE_ERROR_ACCESS_CONFLICT when the key is there
     PUBLIC_KEY  [0] value in, [1] memref out: the public half
     SIGN        [0] value in, [1] memref in: the message (at most
                 KARIO_TA_MSG_MAX bytes), [2] memref out: the signature;
                 TEE_ERROR_ACCESS_DENIED for a message beginning with
                 KARIO_TA_STATEMENT_TAG
     DELETE      [0] value in; TEE_ERROR_ACCESS_DENIED for
                 KARIO_TA_KEY_DEVICE, which no command deletes
     STATEMENT   [0] memref in: "<nonce>|<device ID>|<SM2 public key>",
                 exactly two "|", at most KARIO_TA_STATEMENT_IN_MAX bytes;
                 [1] memref out: the statement, [2] memref out: its
                 signature with the Ed25519 device key. The statement is
                 KARIO_TA_STATEMENT_V0 "<nonce>|<device ID>|<public key>|
                 <SM2 public key>|<UUID>": the public key is the device
                 key's, in standard base64, and the UUID the TA's own, as
                 the TEE names it; the client chooses neither.
   A public half: P-256 the uncompressed point (0x04, X, Y), Ed25519 its
   32 bytes. A signature: P-256 ECDSA over the message's SHA-256, r and s
   of 32 bytes each; Ed25519 PureEdDSA over the message. An output that
   does not fit: TEE_ERROR_SHORT_BUFFER, its size set to what it needs;
   no such key: TEE_ERROR_ITEM_NOT_FOUND; an algorithm this TEE lacks, or
   an unknown command: TEE_ERROR_NOT_SUPPORTED. Sessions only from
   TEEC_LOGIN_USER. */
#ifndef KARIO_TA_H
#define KARIO_TA_H

#define KARIO_TA_UUID_STR "e2b73337-c3da-4c34-b5f6-e09ee4b620b5"
#define KARIO_TA_UUID \
	{ 0xe2b73337, 0xc3da, 0x4c34, \
	  { 0xb5, 0xf6, 0xe0, 0x9e, 0xe4, 0xb6, 0x20, 0xb5 } }

/* major << 16 | minor: a client refuses another major. */
#define KARIO_TA_PROTOCOL 0x00010001

#define KARIO_TA_CMD_VERSION    0
#define KARIO_TA_CMD_GENERATE   1
#define KARIO_TA_CMD_PUBLIC_KEY 2
#define KARIO_TA_CMD_SIGN       3
#define KARIO_TA_CMD_DELETE     4
#define KARIO_TA_CMD_STATEMENT  5

#define KARIO_TA_ALG_P256    1
#define KARIO_TA_ALG_ED25519 2

/* The device key, and the selftest's, which a case makes and deletes. */
#define KARIO_TA_KEY_DEVICE   0
#define KARIO_TA_KEY_SELFTEST 1

#define KARIO_TA_MSG_MAX         4096
#define KARIO_TA_P256_PUB_LEN    65
#define KARIO_TA_ED25519_PUB_LEN 32
#define KARIO_TA_SIG_LEN         64

/* Every version's statement begins with the tag. */
#define KARIO_TA_STATEMENT_TAG    "kario-tee-keys-"
#define KARIO_TA_STATEMENT_V0     "kario-tee-keys-v0|"
#define KARIO_TA_STATEMENT_IN_MAX 512

#endif
