//go:build livedb

// Live verification that a server role whose owner the login cannot see is
// refused as CREATE, still scripts as DROP, and scripts with AUTHORIZATION
// once the owner is visible; and that hidden members are counted in a comment.
//
//	go test -tags livedb . -run TestLiveScriptServerRoleHidden -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Each test creates and drops its own throwaway logins and one server role;
// touches nothing else.
package gosmo

import (
	"errors"
	"strings"
	"testing"
)

func TestLiveScriptServerRoleHiddenOwner(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	const role, owner, reader, pass = "gosmo_hidden_owner_role", "gosmo_hidden_owner_lo", "gosmo_hidden_owner_lr", "Hd!7wQ#2zKr9"
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	drop := func(q string) {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Errorf("cleanup %s: %v", q, err)
		}
	}
	for _, l := range []string{owner, reader} {
		exec("CREATE LOGIN " + l + " WITH PASSWORD = N'" + pass + "', CHECK_POLICY = OFF")
		defer drop("DROP LOGIN " + l)
	}
	exec("CREATE SERVER ROLE " + role + " AUTHORIZATION " + owner)
	defer drop("DROP SERVER ROLE " + role)
	// The role is visible to the reader; its owner is not.
	exec("GRANT VIEW DEFINITION ON SERVER ROLE::" + role + " TO " + reader)

	ldb := liveOpenAs(t, reader, pass)
	defer ldb.Close()
	srv := liveServer(t, ldb, ctx)
	script := func(v ScriptVerb) (string, error) {
		o := DefaultScriptOptions()
		o.Verb = v
		return NewServerScripter(srv, o).ScriptServerRole(ctx, role)
	}

	for _, v := range []ScriptVerb{ScriptCreate, ScriptDropAndCreate} {
		if got, err := script(v); got != "" || !errors.Is(err, ErrDefinitionHidden) {
			t.Errorf("verb %v with a hidden owner = %q, %v; want ErrDefinitionHidden", v, got, err)
		}
	}
	if got, err := script(ScriptDrop); err != nil || !strings.Contains(got, "DROP SERVER ROLE ["+role+"];") {
		t.Errorf("DROP with a hidden owner = %q, %v", got, err)
	}

	exec("GRANT VIEW DEFINITION ON LOGIN::" + owner + " TO " + reader)
	want := "CREATE SERVER ROLE [" + role + "] AUTHORIZATION [" + owner + "];"
	if got, err := script(ScriptCreate); err != nil || !strings.Contains(got, want) {
		t.Errorf("CREATE with a visible owner = %q, %v; want %q", got, err, want)
	}
}

// The role belongs to sa, which every login sees, so only its members — two
// logins and a nested role — are hidden from a reader holding VIEW DEFINITION
// on the role alone.
func TestLiveScriptServerRoleHiddenMembers(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()

	const (
		role, nested, reader = "gosmo_hidden_members_role", "gosmo_hidden_members_nested", "gosmo_hidden_members_lr"
		first, second, pass  = "gosmo_hidden_members_l1", "gosmo_hidden_members_l2", "Hd!7wQ#2zKr9"
		hiddenNote           = " members of this server role are not visible to this login: their ADD MEMBER is not scripted.\n"
	)
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	drop := func(q string) {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Errorf("cleanup %s: %v", q, err)
		}
	}
	for _, l := range []string{first, second, reader} { // reader is dropped first: its grant on LOGIN::first blocks that drop
		exec("CREATE LOGIN " + l + " WITH PASSWORD = N'" + pass + "', CHECK_POLICY = OFF")
		defer drop("DROP LOGIN " + l)
	}
	for _, r := range []string{nested, role} {
		exec("CREATE SERVER ROLE " + r + " AUTHORIZATION sa")
		defer drop("DROP SERVER ROLE " + r)
	}
	for _, m := range []string{first, second, nested} {
		exec("ALTER SERVER ROLE " + role + " ADD MEMBER " + m)
		defer drop("ALTER SERVER ROLE " + role + " DROP MEMBER " + m)
	}
	exec("GRANT VIEW DEFINITION ON SERVER ROLE::" + role + " TO " + reader)

	script := func(srv *Server, v ScriptVerb) string {
		t.Helper()
		o := DefaultScriptOptions()
		o.Verb = v
		got, err := NewServerScripter(srv, o).ScriptServerRole(ctx, role)
		if err != nil {
			t.Fatalf("verb %v: %v", v, err)
		}
		return got
	}
	if got := script(liveServer(t, db, ctx), ScriptCreate); strings.Contains(got, "--") || strings.Count(got, "ADD MEMBER") != 3 {
		t.Errorf("CREATE with every member visible = %q", got)
	}

	ldb := liveOpenAs(t, reader, pass)
	defer ldb.Close()
	srv := liveServer(t, ldb, ctx)
	for _, v := range []ScriptVerb{ScriptCreate, ScriptDropAndCreate} {
		got := script(srv, v)
		if !strings.HasPrefix(got, "-- 3"+hiddenNote) || strings.Contains(got, "] ADD MEMBER [") {
			t.Errorf("verb %v with three hidden members = %q", v, got)
		}
	}
	if got := script(srv, ScriptDrop); strings.Contains(got, "--") {
		t.Errorf("DROP = %q; want no comment", got)
	}

	exec("GRANT VIEW DEFINITION ON LOGIN::" + first + " TO " + reader)
	got := script(srv, ScriptCreate)
	if !strings.HasPrefix(got, "-- 2"+hiddenNote) || strings.Count(got, "] ADD MEMBER [") != 1 ||
		!strings.Contains(got, "ADD MEMBER ["+first+"];") {
		t.Errorf("CREATE with one of three members visible = %q", got)
	}
}

// TestLiveScriptDatabaseRoleHiddenMembers: the same for a database role, and
// for ScriptDatabaseSecurity: two users and a nested role are hidden from a
// reader holding VIEW DEFINITION on the role alone.
func TestLiveScriptDatabaseRoleHiddenMembers(t *testing.T) {
	db, ctx, done := liveDB(t)
	defer done()
	src, dropSrc := liveScratchDB(t, db, ctx, "gosmo_hidden_dbmembers")
	defer dropSrc()

	const (
		reader, pass = "gosmo_hidden_dbmembers_lr", "Hd!7wQ#2zKr9"
		note         = "-- 3 members of this database role are not visible to this login: their ADD MEMBER is not scripted.\n"
	)
	if _, err := db.ExecContext(ctx, "CREATE LOGIN "+reader+" WITH PASSWORD = N'"+pass+"', CHECK_POLICY = OFF"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.ExecContext(ctx, "DROP LOGIN "+reader); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()
	liveExecIn(t, src, ctx,
		"CREATE USER u1 WITHOUT LOGIN", "CREATE USER u2 WITHOUT LOGIN",
		"CREATE ROLE nested AUTHORIZATION dbo", "CREATE ROLE ops AUTHORIZATION dbo",
		"ALTER ROLE ops ADD MEMBER u1", "ALTER ROLE ops ADD MEMBER u2", "ALTER ROLE ops ADD MEMBER nested",
		"CREATE USER "+reader+" FOR LOGIN "+reader,
		"GRANT VIEW DEFINITION ON ROLE::ops TO "+reader)

	ldb := liveOpenAs(t, reader, pass)
	defer ldb.Close()
	d := liveServer(t, ldb, ctx).DatabaseRef(src.Name)
	got, err := NewScripter(d, DefaultScriptOptions()).ScriptDatabaseRole(ctx, "ops")
	if err != nil || !strings.HasPrefix(got, note) || strings.Contains(got, "] ADD MEMBER [") {
		t.Errorf("CREATE with three hidden members = %q, %v", got, err)
	}
	if got, err := NewScripter(src, DefaultScriptOptions()).ScriptDatabaseRole(ctx, "ops"); err != nil ||
		strings.Contains(got, "--") || strings.Count(got, "ADD MEMBER") != 3 {
		t.Errorf("CREATE with every member visible = %q, %v", got, err)
	}
}
