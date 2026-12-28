#!/usr/bin/env bash
# Runs a command with the local environment of one service.
#
#   scripts/with-env.sh <service> <app|migrator> <command> [args...]
#
# .env holds the passwords of all services. Only the selected database
# credentials reach the command. The gateway and fakepay have no database, their
# role is "app".
set -euo pipefail

service=${1:?service, for example auth}
role=${2:?app or migrator}
shift 2

case $service in
auth) port=50051 ;;
user) port=50052 ;;
event) port=50053 ;;
booking) port=50054 ;;
payment) port=50055 ;;
notification) port=50056 ;;
gateway | fakepay) port= ;;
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

if [[ -z $port ]]; then
	unset "${!DB_@}"
else
	password_var="${service^^}_${suffix}"
	export DB_NAME="${service}_db" DB_USER="${service}_${role}" DB_PASSWORD="${!password_var:?}"
	export GRPC_ADDR="127.0.0.1:$port"
fi

if [[ ${LOCAL_MTLS:-false} == true && $service != fakepay ]]; then
	name=$service
	[[ $service == gateway ]] || name+=-service
	certs=$root/secrets/certs
	export TLS_CERT_FILE="$certs/$name.crt" TLS_KEY_FILE="$certs/$name.key" TLS_CA_FILE="$certs/ca.crt"
fi

# Only auth-service gets the private key.
jwt=$root/secrets/jwt
if [[ $role == app && ($service == auth || $service == gateway) ]]; then
	if [[ ! -f $jwt/private.pem ]]; then
		echo 'JWT keys not found, run "make keys" first' >&2
		exit 1
	fi
	JWT_KEY_ID=$(<"$jwt/key-id")
	export JWT_KEY_ID
	if [[ $service == auth ]]; then
		JWT_PRIVATE_KEY_BASE64=$(base64 -w0 "$jwt/private.pem")
		export JWT_PRIVATE_KEY_BASE64
	else
		JWT_PUBLIC_KEY_BASE64=$(base64 -w0 "$jwt/public.pem")
		export JWT_PUBLIC_KEY_BASE64
	fi
fi

# Whoever has these can send money back or pretend that somebody paid.
if [[ $role != app || ($service != payment && $service != fakepay) ]]; then
	unset PAYMENT_API_KEY PAYMENT_WEBHOOK_SECRET
fi

while IFS= read -r var; do
	unset "$var"
done < <(compgen -e | grep -E '^(POSTGRES_PASSWORD|[A-Z]+_DB(_MIGRATOR)?_PASSWORD)$')

exec "$@"
