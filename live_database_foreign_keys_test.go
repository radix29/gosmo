//go:build livedb

// Live verification of Database.ForeignKeys: every key of a database in one
// read, a composite key's columns paired in constraint order, a self-reference
// and a cross-schema key included.
//
//	go test -tags livedb . -run TestLiveDatabaseForeignKeys -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops one throwaway database; touches nothing else.
package gosmo

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestLiveDatabaseForeignKeys(t *testing.T) {
	db, ctx, done := liveDBTimeout(t, 2*time.Minute)
	t.Cleanup(done)
	d, drop := liveScratchDB(t, db, ctx, "gosmo_database_fks")
	t.Cleanup(drop)
	liveExecIn(t, d, ctx,
		`CREATE SCHEMA s`,
		`CREATE TABLE dbo.p (a int NOT NULL, b int NOT NULL, up_a int NULL, up_b int NULL,
  CONSTRAINT pk_p PRIMARY KEY (a, b), CONSTRAINT fk_self FOREIGN KEY (up_a, up_b) REFERENCES dbo.p (a, b))`,
		`CREATE TABLE s.c (y int NULL, x int NULL, CONSTRAINT fk_c FOREIGN KEY (x, y) REFERENCES dbo.p (a, b))`,
	)
	keys, err := d.ForeignKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, k := range keys {
		got = append(got, fmt.Sprintf("%s: %s.%s%v -> %s.%s%v", k.Name, k.Schema, k.TableName, k.Columns,
			k.ReferencedSchema, k.ReferencedTable, k.ReferencedColumns))
	}
	want := []string{"fk_self: dbo.p[up_a up_b] -> dbo.p[a b]", "fk_c: s.c[x y] -> dbo.p[a b]"}
	if !slices.Equal(got, want) {
		t.Errorf("keys = %q, want %q", got, want)
	}
}
