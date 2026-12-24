#!/usr/bin/env bash
# Creates one database per service with two roles each:
#   <service>_migrator  owns the schema, used only to run migrations
#   <service>_app       used by the running service, data access only
#
# Runs once, when the PostgreSQL volume is empty. Passwords come from
# <SERVICE>_DB_PASSWORD and <SERVICE>_DB_MIGRATOR_PASSWORD.
set -euo pipefail

run_sql() {
	psql -v ON_ERROR_STOP=1 --no-psqlrc --quiet --username "$POSTGRES_USER" "$@"
}

create_service_db() {
	local service=$1
	local prefix=${service^^}
	local app_var="${prefix}_DB_PASSWORD"
	local migrator_var="${prefix}_DB_MIGRATOR_PASSWORD"

	run_sql --dbname postgres \
		-v db="${service}_db" \
		-v app="${service}_app" -v app_password="${!app_var:?}" \
		-v migrator="${service}_migrator" -v migrator_password="${!migrator_var:?}" <<-'SQL'
			CREATE ROLE :"migrator" LOGIN PASSWORD :'migrator_password';
			CREATE ROLE :"app" LOGIN PASSWORD :'app_password';
			CREATE DATABASE :"db" OWNER :"migrator";
			REVOKE ALL ON DATABASE :"db" FROM PUBLIC;
			GRANT CONNECT ON DATABASE :"db" TO :"app";
		SQL

	run_sql --dbname "${service}_db" \
		-v app="${service}_app" -v migrator="${service}_migrator" <<-'SQL'
			ALTER SCHEMA public OWNER TO :"migrator";
			REVOKE ALL ON SCHEMA public FROM PUBLIC;
			GRANT USAGE ON SCHEMA public TO :"app";
			-- Holds the migration version, out of reach of the app role.
			CREATE SCHEMA migrations AUTHORIZATION :"migrator";
			-- Tables from every later migration become usable by the app role.
			ALTER DEFAULT PRIVILEGES FOR ROLE :"migrator" IN SCHEMA public
				GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO :"app";
			ALTER DEFAULT PRIVILEGES FOR ROLE :"migrator" IN SCHEMA public
				GRANT USAGE ON SEQUENCES TO :"app";
		SQL
}

run_sql --dbname postgres -c 'REVOKE CONNECT ON DATABASE postgres FROM PUBLIC'

for service in auth user event booking payment notification; do
	create_service_db "$service"
done
