#!/usr/bin/env bash
# Creates the next pair of empty migration files for a service.
#   scripts/new-migration.sh <service> <name_in_snake_case>
set -euo pipefail

service=${1-}
name=${2-}
if [[ ! $service =~ ^[a-z]+$ || ! $name =~ ^[a-z0-9_]+$ ]]; then
	echo "usage: make migrate-new SERVICE=auth NAME=add_users_index" >&2
	exit 1
fi

root=$(cd "$(dirname "$0")/.." && pwd)
if [[ ! -d $root/services/$service-service ]]; then
	echo "unknown service: $service" >&2
	exit 1
fi
dir=$root/services/$service-service/migrations
mkdir -p "$dir"

last=$(find "$dir" -name '*.up.sql' -printf '%f\n' | sort | tail -n 1)
last=${last%%_*}
next=$(printf '%06d' $((10#${last:-0} + 1)))

for direction in up down; do
	file=$dir/${next}_$name.$direction.sql
	: >"$file"
	echo "created ${file#"$root"/}"
done
