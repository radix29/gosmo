//go:build livedb

// Microsoft's sqlpackage reads what Writer writes. The dacpacs need only the
// tool; the bacpacs are also imported, exported again and compared by rows:
//
//	go test -tags livedb ./dac/dacpac -run TestLive -livedb '<dsn>'
//
// Creates and drops its own databases; touches nothing else.
package dacpac

import (
	"context"
	"database/sql"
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

	"github.com/radix29/gosmo/dac/internal/oracle"
)

var liveDSN = flag.String("livedb", "", "SQL Server DSN for the live tests")

func rebuildTo(t *testing.T, file string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "ours"+filepath.Ext(file))
	if err := os.WriteFile(out, rebuild(t, open(t, file)), 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLiveMicrosoftReadsDacpac(t *testing.T) {
	tool, err := oracle.FindTool()
	if err != nil {
		t.Skip(err)
	}
	for _, name := range []string{"13/schema", "17/schema", "17/names", "17/server", "projects/shop"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(corpusDir, name+".dacpac")
			// Not always empty: a SQLCMD variable makes a package differ from itself.
			want, err := tool.PackageDiff(t.Context(), file, file)
			if err != nil {
				t.Fatal(err)
			}
			got, err := tool.PackageDiff(t.Context(), rebuildTo(t, file), file)
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("%v\n%s\nwant\n%s", err, strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestLiveMicrosoftImportsBacpac(t *testing.T) {
	if *liveDSN == "" {
		t.Skip("no -livedb DSN given")
	}
	tool, err := oracle.FindTool()
	if err != nil {
		t.Skip(err)
	}
	u, err := url.Parse(*liveDSN)
	if err != nil {
		t.Fatalf("parse -livedb DSN: %v", err)
	}
	db, err := sql.Open("sqlserver", *liveDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var major, port int
	if err := db.QueryRowContext(t.Context(), `
SELECT CONVERT(int, SERVERPROPERTY('ProductMajorVersion')), local_tcp_port FROM sys.dm_exec_connections WHERE session_id = @@SPID`).Scan(&major, &port); err != nil {
		t.Fatalf("read the server: %v", err)
	}
	pass, _ := u.User.Password()
	server := oracle.Server{Host: u.Hostname(), Port: strconv.Itoa(port), User: u.User.Username(), Password: pass}
	for _, name := range []string{"names", "types"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			database := "gosmo_dacpac_" + name
			drop := func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				if _, err := db.ExecContext(ctx, "IF DB_ID('"+database+"') IS NOT NULL BEGIN ALTER DATABASE "+database+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+database+"; END"); err != nil {
					t.Errorf("drop %s: %v", database, err)
				}
			}
			drop()
			t.Cleanup(drop)
			file := filepath.Join(corpusDir, strconv.Itoa(major), name+".bacpac")
			if err := tool.Import(t.Context(), server, rebuildTo(t, file), database); err != nil {
				t.Fatal(err)
			}
			again := filepath.Join(t.TempDir(), "again.bacpac")
			if err := tool.Export(t.Context(), server, database, again); err != nil {
				t.Fatal(err)
			}
			// Microsoft's Import changes the types inside a sql_variant.
			diff, err := oracle.RowsDiff(file, again, oracle.RowsOptions{LooseVariants: true})
			if err != nil || len(diff) > 0 {
				t.Errorf("%v\n%.3000s", err, strings.Join(diff, "\n"))
			}
		})
	}
}
