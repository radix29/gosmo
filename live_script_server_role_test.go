//go:build livedb

// Live verification that a server role whose owner the login cannot see is
// refused as CREATE, still scripts as DROP, and scripts with AUTHORIZATION
// once the owner is visible.
//
//	go test -tags livedb . -run TestLiveScriptServerRoleHiddenOwner -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
//
// Creates and drops two throwaway logins and one server role; touches nothing
// else.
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
