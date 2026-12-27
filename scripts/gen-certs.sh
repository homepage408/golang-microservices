#!/usr/bin/env bash
# Creates a local CA and one certificate per service in secrets/certs. For
# development only. To start over, delete that directory.
set -euo pipefail
cd "$(dirname "$0")/.."

dir=secrets/certs
if [[ -e $dir/ca.crt ]]; then
	echo "$dir already exists, left unchanged"
	exit 0
fi

umask 077
mkdir -p secrets
tmp=$(mktemp -d secrets/certs.XXXXXX)
trap 'rm -rf "$tmp"' EXIT

openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -noenc -days 365 \
	-subj "/CN=golang-microservices local CA" \
	-addext "basicConstraints=critical,CA:TRUE,pathlen:0" \
	-addext "keyUsage=critical,keyCertSign,cRLSign" \
	-keyout "$tmp/ca.key" -out "$tmp/ca.crt" 2>/dev/null

for name in gateway auth-service user-service event-service booking-service payment-service notification-service; do
	openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -noenc -days 365 \
		-CA "$tmp/ca.crt" -CAkey "$tmp/ca.key" -subj "/CN=$name" \
		-addext "basicConstraints=critical,CA:FALSE" \
		-addext "keyUsage=critical,digitalSignature" \
		-addext "extendedKeyUsage=serverAuth,clientAuth" \
		-addext "subjectAltName=DNS:$name" \
		-keyout "$tmp/$name.key" -out "$tmp/$name.crt" 2>/dev/null
done

mv "$tmp" "$dir"
echo "created certificates in $dir"
