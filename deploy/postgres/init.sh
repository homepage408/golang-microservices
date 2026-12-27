#!/usr/bin/env bash
# Creates one database per service with two roles each:
#   <service>_migrator  owns the schema, used only to run migrations
#   <service>_app       used by the running service, data access only
#
# Runs once when the volume of the bundled PostgreSQL is empty, or through
# "make db-setup" on a server you already have. Safe to run again. Passwords
# come from <SERVICE>_DB_PASSWORD and <SERVICE>_DB_MIGRATOR_PASSWORD.
#
# SHARED_SERVER=true leaves everything outside these databases untouched.
set -euo pipefail

run_sql() {
	psql -v ON_ERROR_STOP=1 --no-psqlrc --quiet --username "$POSTGRES_USER" "$@"
}

create_service_db() {
	local service=$1
	local prefix=${service^^}
	local app_var="${prefix}_DB_PASSWORD"
	local migrator_var="${prefix}_DB_MIGRATOR_PASSWORD"

	# Never take over a database that belongs to something else.
	local owner
	owner=$(run_sql --dbname postgres -At \
		-c "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = '${service}_db'")
	if [[ -n $owner && $owner != "${service}_migrator" ]]; then
		echo "database ${service}_db already exists and belongs to $owner" >&2
		return 1
	fi

	run_sql --dbname postgres \
		-v db="${service}_db" \
		-v app="${service}_app" -v app_password="${!app_var:?}" \
		-v migrator="${service}_migrator" -v migrator_password="${!migrator_var:?}" <<-'SQL'
			SELECT format('CREATE ROLE %I', r) FROM unnest(ARRAY[:'migrator', :'app']) r
				WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = r) \gexec
			ALTER ROLE :"migrator" LOGIN PASSWORD :'migrator_password';
			ALTER ROLE :"app" LOGIN PASSWORD :'app_password';
			-- template0 also works when template1 has an outdated collation version.
			SELECT format('CREATE DATABASE %I OWNER %I TEMPLATE template0', :'db', :'migrator')
				WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = :'db') \gexec
			REVOKE ALL ON DATABASE :"db" FROM PUBLIC;
			GRANT CONNECT ON DATABASE :"db" TO :"app";
		SQL

	run_sql --dbname "${service}_db" \
		-v app="${service}_app" -v migrator="${service}_migrator" <<-'SQL'
			ALTER SCHEMA public OWNER TO :"migrator";
			REVOKE ALL ON SCHEMA public FROM PUBLIC;
			GRANT USAGE ON SCHEMA public TO :"app";
			-- Holds the migration version, out of reach of the app role.
			CREATE SCHEMA IF NOT EXISTS migrations AUTHORIZATION :"migrator";
			-- Tables from every later migration become usable by the app role.
			ALTER DEFAULT PRIVILEGES FOR ROLE :"migrator" IN SCHEMA public
				GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO :"app";
			ALTER DEFAULT PRIVILEGES FOR ROLE :"migrator" IN SCHEMA public
				GRANT USAGE ON SEQUENCES TO :"app";

			-- uuidv7() is built in since PostgreSQL 18. Older servers get this one.
			SELECT current_setting('server_version_num')::int < 180000 AS needs_uuidv7 \gset
			\if :needs_uuidv7
			CREATE OR REPLACE FUNCTION public.uuidv7() RETURNS uuid
			LANGUAGE sql VOLATILE PARALLEL SAFE SET search_path = pg_catalog AS $$
				-- 48 bits of milliseconds, then random bits with the version set to 7.
				SELECT encode(set_bit(set_bit(overlay(uuid_send(gen_random_uuid())
					PLACING substring(int8send(floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint) FROM 3)
					FROM 1 FOR 6), 52, 1), 53, 1), 'hex')::uuid
			$$;
			\endif
		SQL
}

if [[ ${SHARED_SERVER:-false} != true ]]; then
	run_sql --dbname postgres -c 'REVOKE CONNECT ON DATABASE postgres FROM PUBLIC'
fi

for service in auth user event booking payment notification; do
	create_service_db "$service"
done
