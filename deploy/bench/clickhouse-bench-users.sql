-- Bench-only ClickHouse users. Production users come from Section 7 (users.xml / secrets).
CREATE USER IF NOT EXISTS dict_reader IDENTIFIED WITH no_password HOST LOCAL;
GRANT SELECT ON altamkeen.* TO dict_reader;
