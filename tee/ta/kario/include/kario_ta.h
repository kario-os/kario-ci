/* Kario's trusted application: its UUID and protocol, for the TA, its
   clients (tee/client) and keystore/ta, whose test holds the Go copy to
   this file (31-lock-and-biometrics.md §12.7).

   Every command but VERSION, the statements and the data keys' takes
   value parameter 0 (a: the algorithm, b: the key):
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
     STATEMENT_V1 (protocol 1.7) as STATEMENT, the statement
                 KARIO_TA_STATEMENT_V1 "<nonce>|<device ID>|<public key>|
                 <SM2 public key>|<P-256 public key>|<UUID>": the P-256
                 public key is the P-256 device key's, in standard base64,
                 empty where the TA has none (no such key, or no P-256 in
                 this TEE); the TA puts it in as it puts in the other two.
   A public half: P-256 the uncompressed point (0x04, X, Y), Ed25519 its
   32 bytes. A signature: P-256 ECDSA over the message's SHA-256, r and s
   of 32 bytes each; Ed25519 PureEdDSA over the message. An output that
   does not fit: TEE_ERROR_SHORT_BUFFER, its size set to what it needs;
   no such key: TEE_ERROR_ITEM_NOT_FOUND; an algorithm this TEE lacks, or
   an unknown command: TEE_ERROR_NOT_SUPPORTED.

   Sessions only from TEEC_LOGIN_USER, of root or of phone-keystored's
   user, whose uid the build passes (KARIO_TA_KEYSTORED_UID: phone-fw's
   number); any other client's: TEE_ERROR_ACCESS_DENIED. The kernel's TEE
   driver names such a client by its effective uid: a version 5 UUID
   (SHA-1) of KARIO_TA_CLIENT_USER and the uid in lower-case hex, in the
   namespace KARIO_TA_CLIENT_NS. phone-keystored's sessions are refused
   the commands of KARIO_TA_ROOT_ONLY (TEE_ERROR_ACCESS_DENIED), which
   only root's clients send: phone-datakeys, at boot before
   phone-keystored, and the selftest.

   The user data's keys (43-phone-partitions.md §11.5), from protocol
   1.2, take memrefs only. A class is the REE's "<label>\0<data salt>",
   at most KARIO_TA_DATA_CLASS_MAX bytes; a stretched PIN is
   KARIO_TA_DATA_PIN_LEN bytes, or none: a memref of 0 bytes.
     DATA_NEW     [0] memref in: a head, then the class; [1] memref in:
                  the stretched PIN; [2] memref out: the new key's blob;
                  [3] memref out: the key's fscrypt identifier
     DATA_UNWRAP  [0] memref in: the class; [1] memref in: a blob;
                  [2] memref in: its stretched PIN; [3] memref out: the key
     DATA_REWRAP  [0] memref in: the new head, then the class; [1] memref
                  in: a blob; [2] memref in: its stretched PIN, then the
                  new head's; [3] memref out: the same key's new blob
     DATA_RETIRE  [0] memref in: the class; [1] memref in: the wrap to
                  keep (KARIO_TA_DATA_WRAP_LEN bytes). Every other wrap of
                  the class destroyed in the TA; TEE_ERROR_ITEM_NOT_FOUND,
                  nothing destroyed, when the TA has no such wrap.
     DATA_DESTROY [0] memref in: a class's domain (KARIO_TA_DATA_DOM_LEN
                  bytes). Every wrap of the domain destroyed in the TA,
                  none there too: an installation a factory reset ended,
                  whose class (its data salt) the REE no longer has
                  (protocol 1.3). DATA_RETIRE and DATA_DESTROY:
                  TEE_ERROR_BUSY when more wraps were left than one call
                  destroys, the command to be sent again.
   A head: KARIO_TA_DATA_VERSION, its flags (KARIO_TA_DATA_FLAG_PIN when
   a stretched PIN wraps the key), 20 bytes of the REE's (the PIN's salt
   and rounds), then at KARIO_TA_DATA_WRAP_AT the wrap, which the TA puts
   in: KARIO_TA_DATA_WRAP_LEN random bytes naming the secret it keeps for
   this blob in its storage. A blob: the head, a nonce (12 bytes), the key
   sealed (KARIO_TA_DATA_KEY_LEN bytes) and the tag (16): AES-256-GCM, the
   head as associated data, under HMAC-SHA256 keyed with what OP-TEE's
   system PTA derives for this TA from the hardware unique key and
   KARIO_TA_DATA_HUK, of KARIO_TA_DATA_KEK "\0", the class's domain (the
   first 16 bytes of SHA-256 of KARIO_TA_DATA_DOM "\0" and the class), the
   head, the wrap's secret and the stretched PIN. A key is random, made
   in the TA, and leaves it only through DATA_UNWRAP. A wrong PIN or a
   changed blob: TEE_ERROR_MAC_INVALID; a wrap retired, or another
   class's: TEE_ERROR_ITEM_NOT_FOUND.

   The PINs (protocol 1.4): a class's domain has a PIN record in the TA,
   which counts the wrong tries in a row and keeps when the last came, and
   after PIN_ENROLL a verifier of the class's stretched PIN, which the TA
   alone checks. From protocol 1.6 the count is the verifier's or the
   domain's keys' under a PIN, never both's: else a right PIN_CHECK of a
   verifier the REE enrolled would take back a count of wrong tries at a
   key's PIN. The keys' from the first blob of the domain made under a PIN
   or opened with one (DATA_NEW, DATA_REWRAP, DATA_UNWRAP), where
   PIN_ENROLL and PIN_FORGET then answer TEE_ERROR_ACCESS_CONFLICT; the
   verifier's from PIN_ENROLL, where those three then answer it for a
   head or a blob under a PIN; nothing counted, made or written.
     PIN_ENROLL [0] memref in: the class; [1] memref in: the stretched
                PIN (KARIO_TA_DATA_PIN_LEN bytes). The class's verifier
                kept in its record; the count left as it is.
     PIN_CHECK  [0] memref in: the class; [1] memref in: a stretched PIN;
                [2] value out: a the wrong tries in a row after it (0: it
                was right), b the milliseconds before the next is checked.
                TEE_ERROR_ITEM_NOT_FOUND where none was enrolled.
     PIN_TRIES  [0] memref in: the class; [1] value out: a and b as
                PIN_CHECK's. TEE_ERROR_ITEM_NOT_FOUND where the domain has
                no record: none counted or enrolled, or one destroyed
                (protocol 1.5).
     PIN_FORGET [0] memref in: the class. Its verifier dropped; the record
                deleted where it counts no wrong try, kept with the count
                otherwise: no command takes a count back but a right try
                and DATA_DESTROY (protocol 1.5). Where the record counts
                the keys', TEE_ERROR_ACCESS_CONFLICT (protocol 1.6).
   A try is counted, the count written, before the check; a right one sets
   the count to 0. While the wait after the last wrong try is on, a try is
   neither checked nor counted: PIN_CHECK answers the count and the wait
   left, DATA_UNWRAP and DATA_REWRAP of a blob under a PIN
   TEE_ERROR_ACCESS_DENIED. Those two count the tries of a blob's PIN in
   its class's record as PIN_CHECK does (its tag checks it: no verifier); a
   retired wrap (TEE_ERROR_ITEM_NOT_FOUND) is no try. The wait after n
   wrong tries is KARIO_TA_PIN_WAITS', from the last wrong try, in the
   TEE's system time, which starts again at every boot: where it is before
   the last try's, the phone restarted since, and the whole wait starts
   again. DATA_DESTROY deletes the domain's record with its wraps.

   The TA keeps its keys, wraps and PIN records in the TEE's RPMB storage
   (TEE_STORAGE_PRIVATE_RPMB, protocol 1.3), which a factory reset does not
   reach: not in OP-TEE's REE FS on the data partition. An older TA's
   objects there are not read. */
#ifndef KARIO_TA_H
#define KARIO_TA_H

#define KARIO_TA_UUID_STR "e2b73337-c3da-4c34-b5f6-e09ee4b620b5"
#define KARIO_TA_UUID \
	{ 0xe2b73337, 0xc3da, 0x4c34, \
	  { 0xb5, 0xf6, 0xe0, 0x9e, 0xe4, 0xb6, 0x20, 0xb5 } }

/* major << 16 | minor: a client refuses another major. */
#define KARIO_TA_PROTOCOL 0x00010007

#define KARIO_TA_CMD_VERSION     0
#define KARIO_TA_CMD_GENERATE    1
#define KARIO_TA_CMD_PUBLIC_KEY  2
#define KARIO_TA_CMD_SIGN        3
#define KARIO_TA_CMD_DELETE      4
#define KARIO_TA_CMD_STATEMENT   5
#define KARIO_TA_CMD_DATA_NEW    6
#define KARIO_TA_CMD_DATA_UNWRAP 7
#define KARIO_TA_CMD_DATA_REWRAP 8
#define KARIO_TA_CMD_DATA_RETIRE 9
#define KARIO_TA_CMD_DATA_DESTROY 10
#define KARIO_TA_CMD_PIN_ENROLL  11
#define KARIO_TA_CMD_PIN_CHECK   12
#define KARIO_TA_CMD_PIN_TRIES   13
#define KARIO_TA_CMD_PIN_FORGET  14
#define KARIO_TA_CMD_STATEMENT_V1 15

/* The commands phone-keystored's sessions are refused, a bit each
   (1 << command): it deletes no key, makes no data key and destroys no
   installation's. */
#define KARIO_TA_ROOT_ONLY \
	((1U << KARIO_TA_CMD_DELETE) | (1U << KARIO_TA_CMD_DATA_NEW) | \
	 (1U << KARIO_TA_CMD_DATA_DESTROY))

/* A TEEC_LOGIN_USER client's name and namespace as Linux's TEE driver has
   them (tee_session_calc_client_uuid, drivers/tee/tee_core.c). */
#define KARIO_TA_CLIENT_USER "uid="
#define KARIO_TA_CLIENT_NS \
	{ 0x58, 0xac, 0x9c, 0xa0, 0x20, 0x86, 0x46, 0x83, \
	  0xa1, 0xb8, 0xec, 0x4b, 0xc0, 0x8e, 0x01, 0xb6 }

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
#define KARIO_TA_STATEMENT_V1     "kario-tee-keys-v1|"
#define KARIO_TA_STATEMENT_IN_MAX 512

#define KARIO_TA_DATA_VERSION   3
#define KARIO_TA_DATA_FLAG_PIN  1
#define KARIO_TA_DATA_HEAD_LEN  30
#define KARIO_TA_DATA_WRAP_AT   22
#define KARIO_TA_DATA_WRAP_LEN  8
#define KARIO_TA_DATA_BLOB_LEN  122
#define KARIO_TA_DATA_KEY_LEN   64
#define KARIO_TA_DATA_ID_LEN    16
#define KARIO_TA_DATA_PIN_LEN   32
#define KARIO_TA_DATA_CLASS_MAX 128
#define KARIO_TA_DATA_DOM_LEN   16

/* The labels of a data key's derivations: a blob made with them opens
   with them only. */
#define KARIO_TA_DATA_HUK "kario-data-huk"
#define KARIO_TA_DATA_KEK "kario-data-kek"
#define KARIO_TA_DATA_DOM "kario-data-dom"

/* A PIN's verifier: HMAC-SHA256 keyed as a blob's key is, of
   KARIO_TA_PIN_LABEL "\0", the domain and the stretched PIN. */
#define KARIO_TA_PIN_LABEL "kario-pin-check"

/* The wait after so many wrong tries in a row, { tries, seconds }: none
   before the first's tries, each until the next's. phone-keystored's
   schedule (keystore/ta's PINWaits), which the owner changes there and
   here at once: keystore/ta's test holds the two equal. */
#define KARIO_TA_PIN_WAITS \
	{ { 5, 30 }, { 10, 60 }, { 15, 300 }, { 20, 1800 }, { 30, 3600 }, \
	  { 40, 86400 } }

#endif
