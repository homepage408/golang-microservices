#!/usr/bin/env bash
# Creates .env from .env.example and fills every empty *_PASSWORD with a random
# value. Never overwrites an existing .env.
set -euo pipefail
cd "$(dirname "$0")/.."

if [[ -e .env ]]; then
	echo ".env already exists, left unchanged"
	exit 0
fi

umask 077
tmp=$(mktemp .env.XXXXXX)
trap 'rm -f "$tmp"' EXIT

while IFS= read -r line; do
	if [[ $line =~ ^[A-Z_]+_PASSWORD=$ ]]; then
		line+=$(openssl rand -hex 24)
	fi
	printf '%s\n' "$line"
done <.env.example >"$tmp"

mv "$tmp" .env
echo "created .env with random local passwords"
