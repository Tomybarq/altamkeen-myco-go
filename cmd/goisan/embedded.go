package main

import (
	"github.com/altamkeen/myco/database"
	"github.com/altamkeen/myco/internal/framework/migrator"
)

// loadCount returns how many migrations are embedded for a store.
func loadCount(store string) (int, error) {
	dir := database.PostgresDir
	if store == "ch" {
		dir = database.ClickHouseDir
	}
	m, err := migrator.LoadMigrations(database.FS, dir)
	return len(m), err
}
