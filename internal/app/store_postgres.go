package app

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"

	"github.com/jackc/pgx/v5/stdlib"
)

const postgresDriverName = "rmo-postgres"

func init() {
	sql.Register(postgresDriverName, &pgRebindDriver{base: stdlib.GetDefaultDriver()})
}

func isPostgresURL(raw string) bool {
	raw = strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://")
}

func openPostgresDB(databaseURL string, writeConns int) (*sql.DB, error) {
	db, err := sql.Open(postgresDriverName, databaseURL)
	if err != nil {
		return nil, err
	}
	if writeConns < 1 {
		writeConns = 1
	}
	// Write transactions coordinate through per-user/game advisory locks, so
	// multiple connections can commit unrelated writes in parallel. writeConns=1
	// retains the historical fully serialized behavior.
	db.SetMaxOpenConns(writeConns)
	db.SetMaxIdleConns(writeConns)
	return db, nil
}

// openPostgresReadDB opens a separate pool for pure read queries.
func openPostgresReadDB(databaseURL string, conns int) (*sql.DB, error) {
	db, err := sql.Open(postgresDriverName, databaseURL)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(conns)
	return db, nil
}

// postgresDDL translates the SQLite schema statements to PostgreSQL types.
func postgresDDL(stmt string) string {
	stmt = strings.ReplaceAll(stmt, "INTEGER PRIMARY KEY AUTOINCREMENT", "BIGSERIAL PRIMARY KEY")
	stmt = strings.ReplaceAll(stmt, "BLOB", "BYTEA")
	stmt = strings.ReplaceAll(stmt, "INTEGER", "BIGINT")
	return stmt
}

// rebindPlaceholders converts SQLite-style ? placeholders to PostgreSQL $N
// placeholders while preserving quoted string/identifier content.
func rebindPlaceholders(query string) string {
	var b strings.Builder
	b.Grow(len(query) + 8)
	n := 0
	inSingle, inDouble := false, false
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if inSingle {
			b.WriteByte(ch)
			if ch == '\'' {
				if i+1 < len(query) && query[i+1] == '\'' {
					b.WriteByte(query[i+1])
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			b.WriteByte(ch)
			if ch == '"' {
				if i+1 < len(query) && query[i+1] == '"' {
					b.WriteByte(query[i+1])
					i++
				} else {
					inDouble = false
				}
			}
			continue
		}
		switch ch {
		case '\'':
			inSingle = true
			b.WriteByte(ch)
		case '"':
			inDouble = true
			b.WriteByte(ch)
		case '?':
			n++
			b.WriteByte('$')
			b.WriteString(itoa(n))
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

type pgRebindDriver struct {
	base driver.Driver
}

func (d *pgRebindDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &pgRebindConn{Conn: conn}, nil
}

func (d *pgRebindDriver) OpenConnector(name string) (driver.Connector, error) {
	if dc, ok := d.base.(driver.DriverContext); ok {
		connector, err := dc.OpenConnector(name)
		if err != nil {
			return nil, err
		}
		return &pgRebindConnector{base: connector, driver: d}, nil
	}
	return &pgRebindConnector{driver: d, dsn: name}, nil
}

type pgRebindConnector struct {
	base   driver.Connector
	driver *pgRebindDriver
	dsn    string
}

func (c *pgRebindConnector) Connect(ctx context.Context) (driver.Conn, error) {
	var conn driver.Conn
	var err error
	if c.base != nil {
		conn, err = c.base.Connect(ctx)
	} else {
		conn, err = c.driver.base.Open(c.dsn)
	}
	if err != nil {
		return nil, err
	}
	return &pgRebindConn{Conn: conn}, nil
}

func (c *pgRebindConnector) Driver() driver.Driver { return c.driver }

type pgRebindConn struct {
	driver.Conn
}

func (c *pgRebindConn) Prepare(query string) (driver.Stmt, error) {
	return c.Conn.Prepare(rebindPlaceholders(query))
}

func (c *pgRebindConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if p, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return p.PrepareContext(ctx, rebindPlaceholders(query))
	}
	return c.Conn.Prepare(rebindPlaceholders(query))
}

func (c *pgRebindConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if e, ok := c.Conn.(driver.ExecerContext); ok {
		return e.ExecContext(ctx, rebindPlaceholders(query), args)
	}
	return nil, driver.ErrSkip
}

func (c *pgRebindConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if q, ok := c.Conn.(driver.QueryerContext); ok {
		return q.QueryContext(ctx, rebindPlaceholders(query), args)
	}
	return nil, driver.ErrSkip
}

func (c *pgRebindConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if b, ok := c.Conn.(driver.ConnBeginTx); ok {
		return b.BeginTx(ctx, opts)
	}
	//lint:ignore SA1019 fallback for drivers that do not implement ConnBeginTx.
	return c.Conn.Begin()
}

func (c *pgRebindConn) CheckNamedValue(nv *driver.NamedValue) error {
	if chk, ok := c.Conn.(driver.NamedValueChecker); ok {
		return chk.CheckNamedValue(nv)
	}
	return driver.ErrSkip
}

func (c *pgRebindConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *pgRebindConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}
