#!/bin/sh
# Development keys for system update bundles (R37) and kernel modules, never
# in git:
#   ota-keys.sh <dir>
# ca.cert.pem         the keyring the image trusts
# dev.*.pem           the signing certificate and key, issued by that CA
# untrusted.*.pem     a certificate of another CA, for the "bad signature" test
# kernel-modules.pem  the key the build signs kernel modules with and its
#                     certificate, one PEM as CONFIG_MODULE_SIG_KEY takes it;
#                     the kernel built beside them trusts only this
#                     certificate (phone-kernel.inc)
# avb.*.pem           Kario's AVB key, RSA-4096: the build signs the slots'
#                     vbmeta images with avb.key.pem (phone-avb.bbclass),
#                     phone-initramfs trusts avb.pub.pem (43-phone-partitions.md
#                     §7.1)
# avb-system.*.pem    Kario's system AVB key, RSA-4096: signs vbmeta_system,
#                     which vbmeta chains to, on boards that have one (§8.8.1)
# development-keys.txt  what this script made: a line for each certificate
#                     and public key, the SHA-256 of its public key's DER
#                     (openssl pkey -pubin -outform DER) and its file, by
#                     which tools/productcheck.py --release refuses an image
#                     with one; a key put here by other means is not in it
# Products sign with a key kept in an HSM (kario-internal's
# strategy/59-business-model.md §2).
# Every certificate carries only the extensions given here, whatever the
# machine's OpenSSL configuration adds by default. Each set is made once:
# a directory with update keys gets the module key on its own. And whole or
# not at all: a set cut short (a full disk, a killed build) would be kept by
# every later run, and signing would fail far from the cause; so each set
# is made aside (the module key as kernel-modules.pem.new, the others in
# .new) and moved in with the file it is judged by last, once recorded.
set -eu
dir=$1
mkdir -p "$dir"
cd "$dir"
made=""
fresh() {
	rm -rf .new
	mkdir .new
}
record() { # record <certificate or public key> <the file it goes in>
	key=$1
	if [ "${1%.pub.pem}" = "$1" ]; then
		openssl x509 -in "$1" -noout -pubkey > "$1.pub"
		key=$1.pub
	fi
	openssl pkey -pubin -in "$key" -outform DER -out "$1.der"
	sum=$(sha256sum < "$1.der")
	rm -f "$1.pub" "$1.der"
	echo "${sum%% *}  $2" >> development-keys.txt
}
# The kernel's own certs/default_x509.genkey, under Kario's name.
if [ ! -e kernel-modules.pem ]; then
	printf '%s\n' "basicConstraints=critical,CA:FALSE" "keyUsage=digitalSignature" \
		"subjectKeyIdentifier=hash" "authorityKeyIdentifier=keyid" > modules.ext
	openssl req -new -newkey rsa:4096 -nodes -keyout modules.key.pem -subj "/O=Kario/CN=Kario kernel modules (development)" \
		-out modules.csr 2>/dev/null
	openssl x509 -req -in modules.csr -signkey modules.key.pem -days 36500 -extfile modules.ext -out modules.cert.pem 2>/dev/null
	(umask 077 && cat modules.key.pem modules.cert.pem > kernel-modules.pem.new)
	record modules.cert.pem kernel-modules.pem
	mv kernel-modules.pem.new kernel-modules.pem
	rm -f modules.ext modules.csr modules.key.pem modules.cert.pem
	made="the kernel module key"
fi
if [ ! -e ca.cert.pem ]; then
	fresh
	(
		cd .new
		printf '%s\n' "basicConstraints=critical,CA:TRUE" "keyUsage=critical,keyCertSign,cRLSign" \
			"subjectKeyIdentifier=hash" > ca.ext
		printf '%s\n' "basicConstraints=CA:FALSE" "keyUsage=digitalSignature" "subjectKeyIdentifier=hash" \
			"authorityKeyIdentifier=keyid,issuer" > leaf.ext
		request() { # request <name> <subject>
			openssl req -new -newkey rsa:2048 -nodes -keyout "$1.key.pem" -subj "/O=Kario/CN=$2" -out "$1.csr" 2>/dev/null
		}
		root() { # root <name> <subject>
			request "$1" "$2"
			openssl x509 -req -in "$1.csr" -signkey "$1.key.pem" -days 36500 -extfile ca.ext -out "$1.cert.pem" 2>/dev/null
		}
		issue() { # issue <name> <ca> <subject>
			request "$1" "$3"
			openssl x509 -req -in "$1.csr" -CA "$2.cert.pem" -CAkey "$2.key.pem" -CAcreateserial -days 36500 \
				-extfile leaf.ext -out "$1.cert.pem" 2>/dev/null
		}
		root ca "Kario update CA (development)"
		issue dev ca "Kario update signing (development)"
		root other-ca "Someone else's CA"
		issue untrusted other-ca "Someone else's signing key"
		rm -f ca.ext leaf.ext ./*.csr ./*.srl
	)
	for c in ca dev other-ca untrusted; do
		record .new/$c.cert.pem $c.cert.pem
	done
	for f in .new/*; do
		[ "$f" = .new/ca.cert.pem ] || mv "$f" .
	done
	mv .new/ca.cert.pem .
	rmdir .new
	made="update keys${made:+ and $made}"
fi
for k in avb avb-system; do
	if [ ! -e $k.key.pem ]; then
		fresh
		(
			cd .new
			(umask 077 && openssl genrsa -out $k.key.pem 4096 2>/dev/null)
			openssl rsa -in $k.key.pem -pubout -out $k.pub.pem 2>/dev/null
		)
		record .new/$k.pub.pem $k.pub.pem
		mv .new/$k.pub.pem .
		mv .new/$k.key.pem .
		rmdir .new
		made="${made:+$made and }the $k key"
	fi
done
[ -z "$made" ] || echo "$made in $dir"
