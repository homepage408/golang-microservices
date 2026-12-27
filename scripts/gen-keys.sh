#!/usr/bin/env bash
# Creates the local key pair for access tokens in secrets/jwt. For development
# only. To start over, delete that directory; existing access tokens then stop
# working.
set -euo pipefail
cd "$(dirname "$0")/.."

dir=secrets/jwt
if [[ -e $dir/private.pem ]]; then
	echo "$dir already exists, left unchanged"
	exit 0
fi

umask 077
mkdir -p secrets
tmp=$(mktemp -d secrets/jwt.XXXXXX)
trap 'rm -rf "$tmp"' EXIT

openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$tmp/private.pem" 2>/dev/null
openssl pkey -in "$tmp/private.pem" -pubout -out "$tmp/public.pem"
# The ID follows from the key, so a new key always gets a new ID.
openssl dgst -sha256 -r "$tmp/public.pem" | cut -c1-16 >"$tmp/key-id"

mv "$tmp" "$dir"
echo "created JWT keys in $dir"
