package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func TestScalarReadsCancellationAfterScanIsNotSuccessful(t *testing.T) {
	completionErr := errors.New("driver completion failed")
	for _, method := range []string{"database permission", "server database", "server login"} {
		for _, transactional := range []bool{false, true} {
			for _, tc := range []struct {
				name      string
				cancelled bool
				closeErr  error
				wantErr   error
			}{
				{name: "healthy"},
				{name: "cancelled", cancelled: true, wantErr: context.Canceled},
				{name: "driver error", closeErr: completionErr, wantErr: completionErr},
			} {
				path := "pool"
				if transactional {
					path = "transaction"
				}
				t.Run(method+"/"+path+"/"+tc.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						ctx, cancel := context.WithCancel(t.Context())
						defer cancel()
						match := "HAS_PERMS_BY_NAME"
						var value driver.Value = true
						if method == "server database" {
							match, value = "SELECT DB_NAME()", "testdb"
						} else if method == "server login" {
							match, value = "SELECT SUSER_NAME()", "app"
						}
						connector := &mappingCompletionConnector{match: match, closeErr: tc.closeErr, allowTx: transactional}
						if tc.cancelled {
							connector.cancel = cancel
						}
						pool := sql.OpenDB(connector)
						defer pool.Close()
						captured.reset(cannedRow{match: match, cols: []string{"value"}, row: []driver.Value{value}})
						s := &Server{db: pool, info: &ServerInfo{VersionMajor: 16, EngineEdition: EngineExpress}}
						if transactional {
							tx, err := pool.BeginTx(t.Context(), nil)
							if err != nil {
								t.Fatal(err)
							}
							defer tx.Rollback()
							ctx = context.WithValue(ctx, txCtxKey{}, &serverTx{
								server: s, tx: tx, home: "testdb", current: "testdb",
							})
						}
						var held bool
						var name string
						var err error
						switch method {
						case "database permission":
							held, err = s.DatabaseRef("testdb").HasPermission(ctx, "VIEW DEFINITION")
						case "server database":
							name, err = s.CurrentDatabase(ctx)
						case "server login":
							name, err = s.CurrentLogin(ctx)
						}
						if !connector.scanned {
							t.Fatal("fixture did not scan the final scalar field")
						}
						if tc.wantErr != nil {
							if !errors.Is(err, tc.wantErr) || held || name != "" {
								t.Fatalf("failed scalar read presented as success: held=%v name=%q err=%v", held, name, err)
							}
						} else if err != nil || method == "database permission" && !held ||
							method != "database permission" && name != value {
							t.Fatalf("healthy scalar lost: held=%v name=%q err=%v", held, name, err)
						}
					})
				})
			}
		}
	}
}

func TestQuoteIdent(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"Users", "[Users]"},
		{"", "[]"},
		{"a]b", "[a]]b]"},
		{"]]", "[]]]]]"},
	}
	for _, c := range cases {
		if got := QuoteName(c.name); got != c.want {
			t.Errorf("QuoteName(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestEscapeSingle(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"O'Brien", "O''Brien"},
		{"", ""},
		{"no quotes", "no quotes"},
		{"''", "''''"},
	}
	for _, c := range cases {
		if got := escapeSingle(c.in); got != c.want {
			t.Errorf("escapeSingle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNullableStr(t *testing.T) {
	if got := nullableStr(""); got != "NULL" {
		t.Errorf("nullableStr(\"\") = %q, want NULL", got)
	}
	if got := nullableStr("abc"); got != "N'abc'" {
		t.Errorf("nullableStr(\"abc\") = %q, want N'abc'", got)
	}
	if got := nullableStr("it's"); got != "N'it''s'" {
		t.Errorf("nullableStr(\"it's\") = %q, want N'it''s'", got)
	}
}

func TestBoolToInt(t *testing.T) {
	if got := boolToInt(true); got != 1 {
		t.Errorf("boolToInt(true) = %d, want 1", got)
	}
	if got := boolToInt(false); got != 0 {
		t.Errorf("boolToInt(false) = %d, want 0", got)
	}
}

func TestLikeEscape(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"plain", "plain"},
		{"50%", `50\%`},
		{"a_b", `a\_b`},
		{"[abc]", `\[abc]`},
		{`back\slash`, `back\\slash`},
		// Every metacharacter at once, from the securable-search test this
		// one absorbed when escapeLikePattern turned out to be a duplicate.
		{`_%[\`, `\_\%\[\\`},
	}
	for _, c := range cases {
		if got := likeEscape(c.in); got != c.want {
			t.Errorf("likeEscape(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestQualifiedName(t *testing.T) {
	if got := qualifiedName("dbo", "Users"); got != "[dbo].[Users]" {
		t.Errorf("qualifiedName(dbo, Users) = %q, want [dbo].[Users]", got)
	}
	if got := qualifiedName("my]schema", "tbl"); got != "[my]]schema].[tbl]" {
		t.Errorf("qualifiedName(my]schema, tbl) = %q, want [my]]schema].[tbl]", got)
	}
	// An empty schema must not become "[].[name]" — OBJECT_ID resolves that to
	// NULL, and the caller sees an empty result instead of a failure.
	if got := qualifiedName("", "Users"); got != "[Users]" {
		t.Errorf("qualifiedName(\"\", Users) = %q, want [Users]", got)
	}
}

// errOnly drops a Create*'s returned object, for a test that only asserts on
// the error or on the statement it scripted.
func errOnly[T any](_ T, err error) error { return err }

// matchName: an exact match wins, a single case-insensitive one is the
// fallback, and several case-insensitive ones with no exact one are refused
// rather than resolved to whichever came first.
func TestMatchName(t *testing.T) {
	key := func(s string) string { return s }
	for _, tc := range []struct {
		items []string
		name  string
		want  string
		err   error
	}{
		{[]string{"IX_a", "ix_A"}, "ix_A", "ix_A", nil},
		{[]string{"IX_a", "ix_A"}, "IX_a", "IX_a", nil},
		{[]string{"IX_a", "ix_A"}, "ix_a", "", ErrAmbiguous},
		{[]string{"IX_a", "other"}, "ix_a", "IX_a", nil},
		{[]string{"IX_a"}, "IX_b", "", ErrNotFound},
		{nil, "x", "", ErrNotFound},
	} {
		got, err := matchName(tc.items, tc.name, key)
		if got != tc.want || !errors.Is(err, tc.err) || (tc.err == nil) != (err == nil) {
			t.Errorf("matchName(%q, %q) = %q, %v; want %q, %v", tc.items, tc.name, got, err, tc.want, tc.err)
		}
	}
}

// Every per-database step re-raises an error that is not a can't-enter one:
// an empty CATCH turned a broken query into "no rows in that database".
func TestPerDatabaseExecReraisesQueryErrors(t *testing.T) {
	got := perDatabaseExec("a]b", ", N'@p1 int', @p1 = @x")
	want := "BEGIN TRY SET @proc = N'[a]]b].sys.sp_executesql'; EXEC @proc @q, N'@p1 int', @p1 = @x; END TRY " +
		"BEGIN CATCH IF ERROR_NUMBER() NOT IN (" + perDatabaseSkipErrors + ") THROW; END CATCH;\n"
	if got != want {
		t.Errorf("perDatabaseExec =\n%s\nwant\n%s", got, want)
	}
	for _, n := range []string{"207", "208", "468", "102"} {
		if slices.Contains(strings.Split(perDatabaseSkipErrors, ", "), n) {
			t.Errorf("perDatabaseSkipErrors skips Msg %s, a fault in the query", n)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		// killDatabaseSessionsBatch's empty CATCH around a KILL is deliberate.
		for line := range strings.Lines(string(src)) {
			if strings.Contains(line, "sp_executesql") && strings.Contains(line, "BEGIN CATCH END CATCH") {
				t.Errorf("%s: an sp_executesql with an empty CATCH; a per-database step goes through perDatabaseExec:\n%s", f, line)
			}
		}
	}
}

func TestPerDatabaseBatchCancellationAfterScanIsNotSuccessful(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "healthy", true: "cancelled"}[cancelled], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				connector := &mappingCompletionConnector{}
				if cancelled {
					connector.cancel = cancel
				}
				pool := sql.OpenDB(connector)
				defer pool.Close()
				captured.reset(cannedRow{
					match: "sys.database_role_members rm",
					cols:  []string{"db", "principal_id", "name", "default_schema_name", "role"},
					row:   []driver.Value{"testdb", int64(5), "app", "dbo", "db_datareader"},
				})
				server := &Server{db: pool}
				database := &Database{server: server, Name: "testdb", State: DatabaseOnline}
				mappings, err := perDatabaseBatch(ctx, server, "read mappings", []*Database{database},
					userMappingsQuery,
					func(_ string, scan func(...any) error) (*LoginUserMapping, error) {
						mapping := &LoginUserMapping{}
						var id int
						var role sql.NullString
						err := scan(&id, &mapping.User, &mapping.DefaultSchema, &role)
						if role.Valid {
							mapping.Roles = []string{role.String}
						}
						return mapping, err
					},
					func(mapping *LoginUserMapping, database *Database) { mapping.Database = database.Name })
				if !connector.scanned {
					t.Fatal("fixture did not scan the final batch column")
				}
				if cancelled {
					if !errors.Is(err, context.Canceled) || mappings != nil {
						t.Fatalf("cancelled batch presented as success: mappings=%v err=%v", mappings, err)
					}
				} else if err != nil || len(mappings) != 1 || mappings[0].Database != database.Name ||
					mappings[0].User != "app" || !slices.Equal(mappings[0].Roles, []string{"db_datareader"}) {
					t.Fatalf("healthy batch lost: mappings=%v err=%v", mappings, err)
				}
			})
		})
	}
}
