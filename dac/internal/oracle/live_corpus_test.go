//go:build livedb

// The corpus: databases made from testdata/corpus/*.sql, and the packages
// Microsoft's sqlpackage makes of them, in testdata/packages/<major version>.
//
//	go test -tags livedb ./dac/internal/oracle -run TestLiveCorpus -livedb '<dsn>'
//	go test -tags livedb ./dac/internal/oracle -run TestLiveCorpus -livedb '<dsn>' -update-corpus
//
// Creates and drops its own databases and one login; touches nothing else.
package oracle

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/microsoft/go-mssqldb"
)

var (
	liveDSN      = flag.String("livedb", "", "SQL Server DSN for the live tests")
	updateCorpus = flag.Bool("update-corpus", false, "write testdata/packages from the live databases")
)

const corpusLogin = "gosmo_dac_login"

// corpus lists the sources and the oldest version of each. exports is false
// where Export refuses the database.
var corpus = []struct {
	name    string
	since   int
	exports bool
}{
	{"empty", 13, true}, {"types", 13, true}, {"names", 13, true}, {"schema", 13, true},
	{"server", 13, false}, {"fulltext", 14, true}, {"search", 14, false},
	{"memory", 13, true}, {"unimportable", 13, true}, {"options", 13, false},
}

type liveServer struct {
	Server
	db    *sql.DB
	major int
	tool  *Tool
}

func live(t *testing.T) *liveServer {
	t.Helper()
	if *liveDSN == "" {
		t.Skip("no -livedb DSN given")
	}
	tool, err := FindTool()
	if err != nil {
		t.Skip(err)
	}
	u, err := url.Parse(*liveDSN)
	if err != nil {
		t.Fatalf("parse -livedb DSN: %v", err)
	}
	db, err := sql.Open("sqlserver", *liveDSN)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	s := &liveServer{db: db, tool: tool}
	var port int
	if err := db.QueryRowContext(t.Context(), `
SELECT CONVERT(int, SERVERPROPERTY('ProductMajorVersion')), local_tcp_port FROM sys.dm_exec_connections WHERE session_id = @@SPID`).Scan(&s.major, &port); err != nil {
		t.Fatalf("read the server: %v", err)
	}
	pass, _ := u.User.Password()
	s.Server = Server{Host: u.Hostname(), Port: strconv.Itoa(port), User: u.User.Username(), Password: pass}
	if _, err := db.ExecContext(t.Context(), "IF SUSER_ID('"+corpusLogin+"') IS NULL CREATE LOGIN "+corpusLogin+" WITH PASSWORD = 'Gosmo-dac-1!', SID = 0x5C1D0F2E7B3A4C4E9A1B2C3D4E5F6071"); err != nil {
		t.Fatalf("create login: %v", err)
	}
	t.Cleanup(func() {
		if _, err := db.ExecContext(context.Background(), "DROP LOGIN "+corpusLogin); err != nil {
			t.Errorf("drop login: %v", err)
		}
	})
	return s
}

func (s *liveServer) drop(t *testing.T, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, "IF DB_ID('"+name+"') IS NOT NULL BEGIN ALTER DATABASE "+name+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+name+"; END"); err != nil {
		t.Errorf("drop %s: %v", name, err)
	}
}

// create makes a database from a corpus source, dropped when t ends.
func (s *liveServer) create(t *testing.T, source, name string) {
	t.Helper()
	batches, err := CorpusBatches(filepath.Join("../../testdata/corpus", source+".sql"), s.major)
	if err != nil {
		t.Fatal(err)
	}
	s.drop(t, name)
	if _, err := s.db.ExecContext(t.Context(), "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	t.Cleanup(func() { s.drop(t, name) })
	c, err := s.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, b := range append([]string{"USE " + name}, batches...) {
		if _, err := c.ExecContext(t.Context(), b); err != nil {
			t.Fatalf("%s: %v\n%s", source, err, b)
		}
	}
	if _, err := c.ExecContext(t.Context(), "USE master"); err != nil {
		t.Fatal(err)
	}
}

func packagePath(major int, name string) string {
	return filepath.Join("../../testdata/packages", strconv.Itoa(major), name)
}

// noDiff fails t for each difference, shortened.
func noDiff(t *testing.T, what string, diff []string, err error) {
	t.Helper()
	if err != nil {
		t.Errorf("%s: %v", what, err)
		return
	}
	for i, d := range diff {
		if i == 20 {
			t.Errorf("%s: and %d more", what, len(diff)-i)
			break
		}
		if len(d) > 1500 {
			d = d[:1500] + "…"
		}
		t.Errorf("%s: %s", what, d)
	}
}

func modelsOf(t *testing.T, a, b string) ([]byte, []byte) {
	t.Helper()
	ma, err := ReadPart(a, "model.xml")
	if err != nil {
		t.Fatal(err)
	}
	mb, err := ReadPart(b, "model.xml")
	if err != nil {
		t.Fatal(err)
	}
	return ma, mb
}

// TestLiveCorpus makes each corpus database and its packages afresh. The
// packages must be equal to the checked-in ones, and all three comparisons
// must find nothing between a database and its own package.
func TestLiveCorpus(t *testing.T) {
	s := live(t)
	t.Run("all", func(t *testing.T) {
		for _, c := range corpus {
			if s.major < c.since {
				continue
			}
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				db := "gosmo_dac_" + c.name
				s.create(t, c.name, db)
				dir := t.TempDir()
				kinds := []string{".dacpac"}
				dac := filepath.Join(dir, c.name+".dacpac")
				if err := s.tool.Extract(t.Context(), s.Server, db, dac); err != nil {
					t.Fatal(err)
				}
				bac := filepath.Join(dir, c.name+".bacpac")
				err := s.tool.Export(t.Context(), s.Server, db, bac)
				if refused := err != nil; refused == c.exports {
					t.Errorf("Export: %v; want it accepted: %v", err, c.exports)
				}
				if err == nil {
					kinds = append(kinds, ".bacpac")
				}
				diff, err := s.tool.SchemaDiff(t.Context(), s.Server, dac, db)
				noDiff(t, "the database and its own package", diff, err)
				for _, kind := range kinds {
					fresh, kept := filepath.Join(dir, c.name+kind), packagePath(s.major, c.name+kind)
					if *updateCorpus {
						b, err := os.ReadFile(fresh)
						if err == nil {
							err = os.MkdirAll(filepath.Dir(kept), 0o755)
						}
						if err == nil {
							err = os.WriteFile(kept, b, 0o644)
						}
						if err != nil {
							t.Fatal(err)
						}
						continue
					}
					ma, mb := modelsOf(t, kept, fresh)
					diff, err := ModelDiff(ma, mb)
					noDiff(t, "checked-in and fresh model, "+kind, diff, err)
					if kind == ".bacpac" {
						diff, err := RowsDiff(kept, fresh, RowsOptions{})
						noDiff(t, "checked-in and fresh rows", diff, err)
					}
				}
			})
		}
	})
}

// importLoses is what Microsoft's own Import loses, by source: part of the
// difference, and the version it starts at.
var importLoses = map[string][]struct {
	since int
	text  string
}{
	"schema": {
		{17, "EC_Knows"},                   // an edge constraint stays disabled
		{13, "[dbo].[FactsNc].[NCCI]"},     // columnstore archive compression
		{13, "ALTER INDEX [NCCI]\n    ON"}, // the same, in the script
	},
}

// expected takes the known losses out of diff, and fails t for one that did not
// happen: the list must not outlive the bug.
func expected(t *testing.T, major int, source string, diff []string) []string {
	t.Helper()
	for _, l := range importLoses[source] {
		n := len(diff)
		diff = slices.DeleteFunc(diff, func(d string) bool { return strings.Contains(d, l.text) })
		if major >= l.since && len(diff) == n {
			t.Errorf("Import no longer loses %s", l.text)
		}
	}
	return diff
}

// TestLiveRoundTrip has Microsoft's tool carry each corpus database into a new
// one, and compares the two: what it does well, the comparisons must not
// object to.
func TestLiveRoundTrip(t *testing.T) {
	s := live(t)
	t.Run("all", func(t *testing.T) {
		for _, c := range corpus {
			if s.major < c.since || c.name == "empty" || c.name == "unimportable" {
				continue
			}
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				copied := "gosmo_dac_rt_" + c.name
				dac, bac := packagePath(s.major, c.name+".dacpac"), packagePath(s.major, c.name+".bacpac")
				s.drop(t, copied)
				t.Cleanup(func() { s.drop(t, copied) })
				var err error
				if c.exports {
					err = s.tool.Import(t.Context(), s.Server, bac, copied)
				} else {
					err = s.tool.Publish(t.Context(), s.Server, dac, copied, "ScriptDatabaseCompatibility=True")
				}
				if err != nil {
					t.Fatal(err)
				}
				dir := t.TempDir()
				again := filepath.Join(dir, "again.dacpac")
				if err := s.tool.Extract(t.Context(), s.Server, copied, again); err != nil {
					t.Fatal(err)
				}
				diff, err := s.tool.SchemaDiff(t.Context(), s.Server, dac, copied)
				ma, mb := modelsOf(t, dac, again)
				models, modelErr := ModelDiff(ma, mb)
				all := expected(t, s.major, c.name, slices.Concat(diff, models))
				noDiff(t, "strict script and models", all, errors.Join(err, modelErr))
				if c.exports {
					rows := filepath.Join(dir, "again.bacpac")
					if err := s.tool.Export(t.Context(), s.Server, copied, rows); err != nil {
						t.Fatal(err)
					}
					diff, err = RowsDiff(bac, rows, RowsOptions{LooseVariants: true})
					noDiff(t, "rows", diff, err)
				}
			})
		}
	})
}
