DROP TABLE IF EXISTS goisan_migrations;
DROP FUNCTION IF EXISTS app_current_association();
DROP FUNCTION IF EXISTS set_updated_at();
-- Extensions are left installed on purpose (shared, harmless). Dev reset: DROP DATABASE.
