package clickhouse

import (
	"context"
	"fmt"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Open dials ClickHouse with clickhouse-go v2's native protocol and verifies
// connectivity with a ping. The returned connection can be passed to New for
// the analytics repository or to the migrator with database "default".
func Open(ctx context.Context, addr, database, username, password string, timeout time.Duration) (driver.Conn, error) {
	if addr == "" {
		return nil, fmt.Errorf("clickhouse: empty address")
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if username == "" {
		username = "default"
	}
	conn, err := ch.Open(&ch.Options{
		Addr:            []string{addr},
		Auth:            ch.Auth{Database: database, Username: username, Password: password},
		DialTimeout:     timeout,
		ReadTimeout:     timeout * 4,
		MaxOpenConns:    10,
		MaxIdleConns:    5,
		ConnMaxLifetime: time.Hour,
	})
	if err != nil {
		return nil, fmt.Errorf("clickhouse: open %s: %w", addr, err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := conn.Ping(pingCtx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("clickhouse: ping %s/%s: %w", addr, database, err)
	}
	return conn, nil
}
