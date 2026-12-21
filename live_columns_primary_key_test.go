//go:build livedb

// Live check that the column listings mark exactly the primary-key columns
// when the table also has UNIQUE constraints and many other indexes. The PK
// columns come from sys.key_constraints.unique_index_id; this proves that
// lookup picks the PK's own index and no UNIQUE or plain index.
//
//	go test -tags livedb . -run TestLiveColumnsMarkOnlyPrimaryKey -v \
//	-livedb 'sqlserver://host?database=HealthClinic&TrustServerCertificate=true'
//
// Works in the DSN's database, which must not be a system database. Creates
// and drops one uniquely named table; touches nothing else.
package gosmo

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLiveColumnsMarkOnlyPrimaryKey(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	var dbName string
	if err := db.QueryRowContext(ctx, "SELECT DB_NAME()").Scan(&dbName); err != nil {
		t.Fatalf("DB_NAME: %v", err)
	}
	switch strings.ToLower(dbName) {
	case "master", "model", "msdb", "tempdb":
		t.Skipf("DSN database is %s; give a user database", dbName)
	}
	name := fmt.Sprintf("gosmo_pkcols_%d", time.Now().UnixNano()%1_000_000_000)
	full := "dbo." + name
	stmts := []string{
		`CREATE TABLE ` + full + ` (a int NOT NULL, b int NOT NULL, c int NULL, d varchar(20) NULL, e int NULL,
		   CONSTRAINT PK_` + name + ` PRIMARY KEY NONCLUSTERED (b, a),
		   CONSTRAINT UQ_` + name + `_c UNIQUE (c),
		   CONSTRAINT UQ_` + name + `_de UNIQUE CLUSTERED (d, e))`,
	}
	for i := 0; i < 40; i++ {
		col := []string{"a", "c", "d", "e"}[i%4]
		stmts = append(stmts, fmt.Sprintf("CREATE INDEX IX_%s_%d ON %s (%s)", name, i, full, col))
	}
	defer db.ExecContext(context.Background(), "DROP TABLE IF EXISTS "+full)
	for _, s := range stmts {
		if _, err := db.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}

	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	d, err := srv.DatabaseByName(ctx, dbName)
	if err != nil {
		t.Fatalf("DatabaseByName: %v", err)
	}
	table, err := d.TableByName(ctx, "dbo", name)
	if err != nil {
		t.Fatalf("TableByName: %v", err)
	}
	byTable, err := table.Columns(ctx)
	if err != nil {
		t.Fatalf("Columns: %v", err)
	}
	byName, err := d.ObjectColumns(ctx, "dbo", name)
	if err != nil {
		t.Fatalf("ObjectColumns: %v", err)
	}
	want := map[string]bool{"a": true, "b": true, "c": false, "d": false, "e": false}
	for label, cols := range map[string][]*Column{"Columns": byTable, "ObjectColumns": byName} {
		if len(cols) != len(want) {
			t.Fatalf("%s returned %d columns, want %d", label, len(cols), len(want))
		}
		for _, c := range cols {
			if c.IsPrimaryKey != want[c.Name] {
				t.Errorf("%s: %s.IsPrimaryKey = %v, want %v", label, c.Name, c.IsPrimaryKey, want[c.Name])
			}
		}
	}
}
