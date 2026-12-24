#!/usr/bin/env bash
# Runs a command with the local environment of one service.
#
#   scripts/with-env.sh <service> <app|migrator> <command> [args...]
#
# .env holds the passwords of all services. Only the selected database
# credentials reach the command.
set -euo pipefail

service=${1:?service, for example auth}
role=${2:?app or migrator}
shift 2

case $service in
auth | user | event | booking | payment | notification) ;;
*)
	echo "unknown service: $service" >&2
	exit 1
	;;
esac
case $role in
app) suffix=DB_PASSWORD ;;
migrator) suffix=DB_MIGRATOR_PASSWORD ;;
*)
	echo "unknown role: $role" >&2
	exit 1
	;;
esac

root=$(cd "$(dirname "$0")/.." && pwd)
if [[ ! -f $root/.env ]]; then
	echo '.env not found, run "make env" first' >&2
	exit 1
fi
set -a
# shellcheck disable=SC1091
. "$root/.env"
set +a

password_var="${service^^}_${suffix}"
export DB_NAME="${service}_db" DB_USER="${service}_${role}" DB_PASSWORD="${!password_var:?}"

while IFS= read -r var; do
	unset "$var"
done < <(compgen -e | grep -E '^(POSTGRES_PASSWORD|[A-Z]+_DB(_MIGRATOR)?_PASSWORD)$')

exec "$@"
