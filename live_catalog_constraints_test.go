//go:build livedb

// Live verification of TableConstraints.
//
//	go test -tags livedb . -run TestLiveTableConstraints -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops its own throwaway database; touches nothing else.
package gosmo

import (
	"slices"
	"testing"
)

func TestLiveTableConstraints(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	d, drop := liveScratchDB(t, db, ctx, "gosmo_constraints_live")
	defer drop()
	liveExecIn(t, d, ctx, `CREATE SCHEMA s`,
		`CREATE TABLE dbo.P (a int NOT NULL CONSTRAINT PK_P PRIMARY KEY, b int CONSTRAINT UQ_P UNIQUE)`,
		`CREATE TABLE s.C (a int CONSTRAINT DF_C DEFAULT 0 CONSTRAINT FK_C REFERENCES dbo.P (a), CONSTRAINT CK_C CHECK (a > 0))`,
		// A table type's key is no table constraint.
		`CREATE TYPE dbo.tt AS TABLE (a int PRIMARY KEY)`)
	got, err := d.TableConstraints(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []CatalogConstraint{
		{"dbo", "P", "PK_P", CatalogPrimaryKey},
		{"dbo", "P", "UQ_P", CatalogUniqueConstraint},
		{"s", "C", "CK_C", CatalogCheckConstraint},
		{"s", "C", "DF_C", CatalogDefaultConstraint},
		{"s", "C", "FK_C", CatalogForeignKey},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
