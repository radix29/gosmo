//go:build livedb

package gosmo

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// TestLiveScriptModuleSignatures: every script that makes a signed module
// again says that it leaves it unsigned, and the statements it names sign it
// as it was.
func TestLiveScriptModuleSignatures(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	d, drop := liveScratchDB(t, db, ctx, "gosmo_module_signatures")
	defer drop()

	const password = "Cp!111aaaBBB"
	liveExecIn(t, d, ctx,
		"CREATE CERTIFICATE [c 1] ENCRYPTION BY PASSWORD = '"+password+"' WITH SUBJECT = 'c'",
		"CREATE ASYMMETRIC KEY [a]]1] WITH ALGORITHM = RSA_2048 ENCRYPTION BY PASSWORD = '"+password+"'",
		"CREATE TABLE dbo.t (i int)",
		"CREATE PROCEDURE dbo.[p'1] AS SELECT 1",
		"CREATE PROCEDURE dbo.plain AS SELECT 1",
		"CREATE FUNCTION dbo.f() RETURNS int AS BEGIN RETURN 1 END",
		"CREATE TRIGGER dbo.tr ON dbo.t AFTER INSERT AS SET NOCOUNT ON",
		"ADD SIGNATURE TO dbo.[p'1] BY CERTIFICATE [c 1] WITH PASSWORD = '"+password+"'",
		"ADD COUNTER SIGNATURE TO dbo.[p'1] BY ASYMMETRIC KEY [a]]1] WITH PASSWORD = '"+password+"'",
		"ADD SIGNATURE TO dbo.f BY CERTIFICATE [c 1] WITH PASSWORD = '"+password+"'",
		"ADD SIGNATURE TO dbo.tr BY ASYMMETRIC KEY [a]]1] WITH PASSWORD = '"+password+"'",
	)
	const q = `SELECT OBJECT_NAME(major_id) AS m, crypt_type_desc, thumbprint FROM sys.crypt_properties ORDER BY 1, 2`
	want := liveRowsAsStrings(t, d, ctx, q)
	if len(want) != 4 {
		t.Fatalf("fixture: %d signatures: %q", len(want), want)
	}
	for _, verb := range []ScriptVerb{ScriptDropAndCreate, ScriptAlter} {
		o := DefaultScriptOptions()
		o.Verb = verb
		sc := NewScripter(d, o)
		for _, m := range []struct {
			name       string
			signatures int
			script     func() (string, error)
		}{
			{"p'1", 2, func() (string, error) { return sc.ScriptStoredProcedure(ctx, "dbo", "p'1") }},
			{"plain", 0, func() (string, error) { return sc.ScriptStoredProcedure(ctx, "dbo", "plain") }},
			{"f", 1, func() (string, error) { return sc.ScriptFunction(ctx, "dbo", "f") }},
			{"tr", 1, func() (string, error) { return sc.ScriptTrigger(ctx, "dbo", "tr") }},
		} {
			s, err := m.script()
			if err != nil {
				t.Fatalf("%s, verb %v: %v", m.name, verb, err)
			}
			livePinnedRun(t, db, ctx, d.Name, s)
			// The module is unsigned now, whichever verb ran.
			if n := len(liveRowsAsStrings(t, d, ctx, q)); n != len(want)-m.signatures {
				t.Errorf("%s, verb %v: %d signatures after the script, want %d", m.name, verb, n, len(want)-m.signatures)
			}
			var signs []string
			for line := range strings.Lines(s) {
				if st, ok := strings.CutPrefix(strings.TrimSpace(line), "--   ADD "); ok {
					signs = append(signs, "ADD "+strings.TrimSuffix(st, ";")+" WITH PASSWORD = '"+password+"'")
				}
			}
			if len(signs) != m.signatures {
				t.Errorf("%s, verb %v: the script names %d signatures, want %d:\n%s", m.name, verb, len(signs), m.signatures, s)
			}
			liveExecIn(t, d, ctx, signs...)
			if got := liveRowsAsStrings(t, d, ctx, q); !slices.Equal(got, want) {
				t.Fatalf("%s, verb %v: signed again:\ngot  %q\nwant %q\n%s", m.name, verb, got, want, s)
			}
		}
	}
}

// TestLiveScriptStartupProcedure: a startup procedure is still one after its
// DROP and CREATE script and after its ALTER script. Only master can hold one,
// so it makes, and drops, one procedure there.
func TestLiveScriptStartupProcedure(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	master, err := srv.DatabaseByName(ctx, "master")
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("gosmo_startup_%d", os.Getpid())
	liveExecIn(t, master, ctx, "CREATE PROCEDURE dbo."+name+" AS SET NOCOUNT ON")
	t.Cleanup(func() {
		db, ctx, done := liveDB(t)
		defer done()
		if _, err := db.ExecContext(ctx, "USE master; DROP PROCEDURE IF EXISTS dbo."+name); err != nil {
			t.Errorf("drop %s: %v", name, err)
		}
	})
	liveExecIn(t, master, ctx, "EXEC sys.sp_procoption N'dbo."+name+"', 'startup', 'on'")
	const q = `SELECT is_auto_executed FROM sys.procedures WHERE name = @p1`
	want := []string{"is_auto_executed=true"}
	if got := liveRowsAsStrings(t, master, ctx, q, name); !slices.Equal(got, want) {
		t.Fatalf("fixture: %q", got)
	}
	for _, verb := range []ScriptVerb{ScriptDropAndCreate, ScriptAlter} {
		o := DefaultScriptOptions()
		o.Verb = verb
		s, err := NewScripter(master, o).ScriptStoredProcedure(ctx, "dbo", name)
		if err != nil {
			t.Fatal(err)
		}
		livePinnedRun(t, db, ctx, "master", s)
		if got := liveRowsAsStrings(t, master, ctx, q, name); !slices.Equal(got, want) {
			t.Errorf("verb %v: %q, want %q:\n%s", verb, got, want, s)
		}
	}
}
