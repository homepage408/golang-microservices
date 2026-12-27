#!/usr/bin/env bash
# Creates the databases and roles of this project on the PostgreSQL server from
# .env, next to the databases of other projects. Needs psql.
set -euo pipefail
cd "$(dirname "$0")/.."

set -a
# shellcheck disable=SC1091
. ./.env
set +a

export PGHOST=${DB_HOST:?} PGPORT=${DB_PORT:?} PGPASSWORD=${POSTGRES_PASSWORD:?}
export PGCONNECT_TIMEOUT=5 SHARED_SERVER=true
export POSTGRES_USER=${POSTGRES_USER:-postgres}

bash deploy/postgres/init.sh
echo "databases and roles are ready on $PGHOST:$PGPORT"
