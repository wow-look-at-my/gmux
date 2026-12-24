#!/bin/sh
# Makes the files of this directory: make.sh SSH-KEYGEN SK-DUMMY. ssh-keygen is of the development source of OpenSSH
# after 10.6p2, and SK-DUMMY is the sk-dummy.so that its tests build.
set -eu
keygen=$1
export SSH_SK_PROVIDER="$2"
cd "$(dirname "$0")"

rm -f ca* mldsa* ecdsa384* revoked.krl
"$keygen" -q -t mldsa87-p384 -N '' -C ca -f ca
for type in mldsa44-ed25519 mldsa87-p384 ecdsa384-sk; do
	name=$(echo "$type" | tr - _)
	"$keygen" -q -t "$type" -N '' -C "$type" -f "$name"
	"$keygen" -q -s ca -I "$type" -n me -z 5 -V always:forever "$name.pub"
	"$keygen" -l -v -f "$name.pub" >"$name.shown"
	case $type in
	mldsa*) "$keygen" -r host -f "$name.pub" >"$name.sshfp" ;;
	esac
done
# The same key again, with a passphrase.
cp ecdsa384_sk ecdsa384_sk_locked
"$keygen" -q -p -P "" -N passphrase -f ecdsa384_sk_locked
# The list has a key, the fingerprint of another, and a serial number of the authority.
{
	echo "key: $(cat mldsa87_p384.pub)"
	echo "sha256: $(cat ecdsa384_sk.pub)"
	echo "serial: 5"
} | "$keygen" -q -k -s ca.pub -f revoked.krl -
