//go:build livedb

// The objects that the generator creates are those of the package: Microsoft's
// sqlpackage extracts them again, and the two models are compared.
//
//	go test -tags livedb ./dac/ddl -run TestLive -livedb '<dsn>'
//
// Creates and drops its own databases; touches nothing else.
package ddl

import (
	"bytes"
	"context"
	"database/sql"
	"flag"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/microsoft/go-mssqldb"

	"github.com/radix29/gosmo/dac/internal/oracle"
	"github.com/radix29/gosmo/dac/model"
	"github.com/radix29/gosmo/tsql"
)

var liveDSN = flag.String("livedb", "", "SQL Server DSN for the live tests")

type liveServer struct {
	oracle.Server
	db    *sql.DB
	major int
	tool  *oracle.Tool
}

func live(t *testing.T) *liveServer {
	t.Helper()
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
	s := &liveServer{db: db, tool: tool}
	var port int
	if err := db.QueryRowContext(t.Context(), `
SELECT CONVERT(int, SERVERPROPERTY('ProductMajorVersion')), local_tcp_port FROM sys.dm_exec_connections WHERE session_id = @@SPID`).Scan(&s.major, &port); err != nil {
		t.Fatalf("read the server: %v", err)
	}
	pass, _ := u.User.Password()
	s.Server = oracle.Server{Host: u.Hostname(), Port: strconv.Itoa(port), User: u.User.Username(), Password: pass}
	return s
}

func (s *liveServer) drop(t *testing.T, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := s.db.ExecContext(ctx, "IF DB_ID('"+name+"') IS NOT NULL BEGIN ALTER DATABASE "+name+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+name+"; END"); err != nil {
		t.Errorf("drop %s: %v", name, err)
	}
}

// session is a connection of its own, in a new database that is dropped when t
// ends.
func (s *liveServer) session(t *testing.T, name, options string) *sql.Conn {
	t.Helper()
	s.drop(t, name)
	if _, err := s.db.ExecContext(t.Context(), "CREATE DATABASE "+name+options); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.drop(t, name) })
	c, err := s.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if _, err := c.ExecContext(t.Context(), "USE "+name); err != nil {
		t.Fatal(err)
	}
	return c
}

func (s *liveServer) extract(t *testing.T, database string) *model.Model {
	t.Helper()
	file := filepath.Join(t.TempDir(), "x.dacpac")
	if err := s.tool.Extract(t.Context(), s.Server, database, file); err != nil {
		t.Fatal(err)
	}
	return readPackage(t, file)
}

func TestLiveCreate(t *testing.T) {
	s := live(t)
	t.Run("all", func(t *testing.T) {
		for _, name := range []string{"schema", "options", "types", "names", "extra", "shop"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				switch name {
				case "extra":
					source := "gosmo_ddl_extra_source"
					batches, err := oracle.CorpusBatches("testdata/extra.sql", s.major)
					if err != nil {
						t.Fatal(err)
					}
					c := s.session(t, source, "")
					for _, b := range batches {
						if _, err := c.ExecContext(t.Context(), b); err != nil {
							t.Fatalf("%v\n%s", err, b)
						}
					}
					s.roundTrip(t, name, s.extract(t, source))
				case "shop":
					s.shop(t)
				default:
					s.roundTrip(t, name, corpusModel(t, fmt.Sprintf("%d/%s", s.major, name)))
				}
			})
		}
	})
}

// build creates in c the objects of m, and those they need that the generator
// does not write.
func (s *liveServer) build(t *testing.T, c *sql.Conn, m *model.Model) {
	t.Helper()
	g := New(m, model.Platform{Major: s.major})
	var pending [][]Statement
	var late []Statement
	add := func(e *model.Element, sql string, settings model.ScriptSettings) {
		pending = append(pending, []Statement{{Element: e, SQL: sql, Settings: settings}})
	}
	on := model.ScriptSettings{QuotedIdentifiers: true, AnsiNulls: true}
	for _, e := range m.Elements {
		switch e.Type {
		case "SqlRole":
			add(e, "CREATE ROLE "+e.Name, on)
		case "SqlUser":
			add(e, "CREATE USER "+e.Name+" WITHOUT LOGIN", on)
		case "SqlSequence":
			add(e, "CREATE SEQUENCE "+e.Name, on)
		case "SqlXmlSchemaCollection":
			add(e, "CREATE XML SCHEMA COLLECTION "+e.Name+" AS "+e.Property("SchemaExpression").Value, on)
		case "SqlView", "SqlScalarFunction":
			if text, ok := e.ModuleText(); ok {
				q := e.Property("IsQuotedIdentifierOn")
				add(e, text, model.ScriptSettings{QuotedIdentifiers: q == nil || q.Value == "True", AnsiNulls: isTrue(e, "IsAnsiNullsOn")})
			}
		default:
			if !slices.Contains(written, e.Type) {
				continue
			}
			out, err := g.Create(e)
			if err != nil {
				t.Error(err)
			}
			i := slices.IndexFunc(out, func(x Statement) bool { return x.AfterRows })
			if i >= 0 {
				out, late = out[:i], append(late, out[i:]...)
			}
			pending = append(pending, out)
		}
	}
	run := func(x Statement) error {
		onOff := map[bool]string{true: "ON", false: "OFF"}
		if _, err := c.ExecContext(t.Context(), "SET QUOTED_IDENTIFIER "+onOff[x.Settings.QuotedIdentifiers]+"; SET ANSI_NULLS "+onOff[x.Settings.AnsiNulls]); err != nil {
			return err
		}
		_, err := c.ExecContext(t.Context(), x.SQL)
		return err
	}
	// The order is not the generator's business: what failed is tried again as
	// long as something else succeeds.
	for progress := true; progress; {
		progress = false
		var errs []string
		var left [][]Statement
		for _, p := range pending {
			for len(p) > 0 {
				if err := run(p[0]); err != nil {
					errs = append(errs, fmt.Sprintf("%v\n%s", err, p[0].SQL))
					break
				}
				p, progress = p[1:], true
			}
			if len(p) > 0 {
				left = append(left, p)
			}
		}
		pending = left
		if !progress && len(left) > 0 {
			t.Fatalf("%d objects not created:\n%s", len(left), strings.Join(errs, "\n"))
		}
	}
	for _, x := range late {
		if err := run(x); err != nil {
			t.Errorf("%v\n%s", err, x.SQL)
		}
	}
}

// databaseOptions are those that the comparison depends on.
func databaseOptions(m *model.Model) string {
	for _, e := range m.Elements {
		if e.Type == "SqlDatabaseOptions" {
			return " COLLATE " + e.Property("Collation").Value
		}
	}
	return ""
}

func (s *liveServer) roundTrip(t *testing.T, name string, m *model.Model) {
	t.Helper()
	keepWritten(t, m)
	database := "gosmo_ddl_" + name
	// German: a date that is not in ISO form would change its month and day.
	c := s.session(t, database, databaseOptions(m))
	if _, err := c.ExecContext(t.Context(), "SET LANGUAGE Deutsch"); err != nil {
		t.Fatal(err)
	}
	s.build(t, c, m)
	got := s.extract(t, database)
	keepWritten(t, got)
	diff, err := oracle.ModelDiff(comparable(t, m), comparable(t, got))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diff {
		t.Error(d)
	}
}

// keepWritten takes out of m what the generator refuses: whole objects, and
// attributes of tables that other tests need.
func keepWritten(t *testing.T, m *model.Model) {
	t.Helper()
	g := New(m, model.Platform{})
	refused := map[string]bool{} // tables
	for _, e := range m.Elements {
		if e.Type != "SqlTable" {
			continue
		}
		e.Properties = slices.DeleteFunc(e.Properties, func(p model.Property) bool {
			return p.Name == "IsChangeTrackingOn" || p.Name == "IsTrackColumnsUpdatedOn"
		})
		e.Relationships = slices.DeleteFunc(e.Relationships, func(r model.Relationship) bool { return r.Name == "DynamicObjectForChangeTable" })
		if _, err := g.Create(e); err != nil {
			refused[e.Name] = true
		}
	}
	m.Elements = slices.DeleteFunc(m.Elements, func(e *model.Element) bool {
		if refused[e.Name] {
			return true
		}
		if slices.Contains(written, e.Type) {
			if out, err := g.Create(e); out == nil && err == nil {
				return true // in the text of a function
			}
		}
		for _, r := range []string{"DefiningTable", "IndexedObject", "Subject"} {
			if n := e.Relationship(r); len(n) == 1 && refused[n[0].Reference.Name] {
				return true
			}
		}
		return false
	})
}

// comparable is m without the objects that the generator does not write, and
// without two things that it does not carry over: the last value of an identity
// column, which comes with the rows, and that the name of a disabled constraint
// was made up by the server.
func comparable(t *testing.T, m *model.Model) []byte {
	t.Helper()
	var b bytes.Buffer
	c := *m
	c.Elements = nil
	gone := map[int]bool{}
	for _, e := range m.Elements {
		for _, n := range e.Relationship("Columns") {
			if n.Element != nil {
				n.Element.Annotations = slices.DeleteFunc(n.Element.Annotations, func(a *model.Annotation) bool { return a.Type == "OnlinePropertyAnnotation" })
			}
		}
		if e.Name != "" && isTrue(e, "IsDisabled") {
			e.Annotations = slices.DeleteFunc(e.Annotations, func(a *model.Annotation) bool {
				inline := a.Type == "SqlInlineConstraintAnnotation"
				gone[a.ID] = gone[a.ID] || inline
				return inline
			})
		}
	}
	for _, e := range m.Elements {
		e.Attached = slices.DeleteFunc(e.Attached, func(id int) bool { return gone[id] })
		if slices.Contains(written, e.Type) {
			c.Elements = append(c.Elements, e)
		}
	}
	if err := c.Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// shop is a package built from a project, whose expressions are not as the server
// writes them: the names of what is there are compared, not the models.
func (s *liveServer) shop(t *testing.T) {
	m := corpusModel(t, "projects/shop")
	c := s.session(t, "gosmo_ddl_shop", "")
	s.build(t, c, m)
	var columns, constraints, indexes int
	if err := c.QueryRowContext(t.Context(), `SELECT
	(SELECT COUNT(*) FROM sys.columns WHERE object_id IN (SELECT object_id FROM sys.tables)),
	(SELECT COUNT(*) FROM sys.objects WHERE parent_object_id IN (SELECT object_id FROM sys.tables) AND type IN ('PK', 'UQ', 'F', 'C', 'D')),
	(SELECT COUNT(*) FROM sys.indexes WHERE name = `+tsql.QuoteLiteral("IX_kind")+` AND has_filter = 1)`).Scan(&columns, &constraints, &indexes); err != nil {
		t.Fatal(err)
	}
	if columns != 10 || constraints != 9 || indexes != 1 {
		t.Errorf("%d columns, %d constraints, %d indexes", columns, constraints, indexes)
	}
}
