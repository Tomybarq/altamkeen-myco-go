-- Run once per cluster as a superuser, BEFORE migrations:
--   psql -v db=altamkeen -v migrator_pw=... -v rw_pw=... -v platform_pw=... -v cdc_pw=... -f 00_roles.sql
CREATE ROLE app_migrator  LOGIN PASSWORD :'migrator_pw';
CREATE ROLE app_rw        LOGIN PASSWORD :'rw_pw';
CREATE ROLE app_platform  LOGIN PASSWORD :'platform_pw';
CREATE ROLE debezium_repl LOGIN REPLICATION BYPASSRLS PASSWORD :'cdc_pw';  -- snapshot reads bypass RLS

ALTER ROLE app_rw       SET statement_timeout = '2s';
ALTER ROLE app_rw       SET lock_timeout = '1s';
ALTER ROLE app_rw       SET idle_in_transaction_session_timeout = '10s';
ALTER ROLE app_platform SET statement_timeout = '5s';
ALTER ROLE app_platform SET lock_timeout = '1s';
ALTER ROLE app_platform SET idle_in_transaction_session_timeout = '10s';

CREATE DATABASE :"db" OWNER app_migrator;
\connect :"db"
ALTER SCHEMA public OWNER TO app_migrator;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO app_rw, app_platform, debezium_repl;

-- pg_partman needs a superuser to install; hand its schema to the migrator.
CREATE SCHEMA partman AUTHORIZATION app_migrator;
CREATE EXTENSION pg_partman SCHEMA partman;
GRANT ALL ON ALL TABLES IN SCHEMA partman TO app_migrator;
GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA partman TO app_migrator;
GRANT EXECUTE ON ALL PROCEDURES IN SCHEMA partman TO app_migrator;
