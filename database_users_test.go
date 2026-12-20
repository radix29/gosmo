package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var userCols = strings.Fields("name id type schema created modified auth sid login disabled mapped")

// userRow is one userSelect row with every column populated.
func userRow() []driver.Value {
	created := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	return []driver.Value{"cert_user", int64(5), "CERTIFICATE_MAPPED_USER", "dbo",
		created, created.Add(time.Hour), "INSTANCE", []byte{1, 2, 3},
		"cert_login", true, "signing_cert"}
}

// TestUsersFillsWhatUserByNameFills pins the rule in CLAUDE.md § Conventions:
// a field a type declares is filled by every read returning it. Users used to
// leave SID, LoginName, LoginDisabled and MappedObject zero — values that
// read as "no SID", "orphaned" and "key dropped".
func TestUsersFillsWhatUserByNameFills(t *testing.T) {
	d := qsRecDB(t, 17, userCols, [][]driver.Value{userRow()})
	users, err := d.Users(t.Context())
	if err != nil || len(users) != 1 {
		t.Fatalf("Users = %v, %v; want one user", users, err)
	}
	byName, err := d.UserByName(t.Context(), "cert_user")
	if err != nil {
		t.Fatalf("UserByName: %v", err)
	}
	v, w := reflect.ValueOf(*users[0]), reflect.ValueOf(*byName)
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if !f.IsExported() {
			continue
		}
		if v.Field(i).IsZero() {
			t.Errorf("Users leaves User.%s zero on a row that has it", f.Name)
		}
		if got, want := v.Field(i).Interface(), w.Field(i).Interface(); !reflect.DeepEqual(got, want) {
			t.Errorf("User.%s: Users = %+v, UserByName = %+v", f.Name, got, want)
		}
	}
}

// TestUsersJoinsLoginsExceptOnAzureSQLDatabase: a user database on Azure SQL
// Database cannot see sys.server_principals, so the listing must not name it
// there — and must everywhere else.
func TestUsersJoinsLoginsExceptOnAzureSQLDatabase(t *testing.T) {
	for _, tc := range []struct {
		edition EngineEdition
		join    bool
	}{
		{EngineEnterprise, true},
		{EngineAzureManagedInst, true},
		{EngineAzureSQLDatabase, false},
	} {
		row := userRow()
		row[8], row[9] = nil, nil // the CAST(NULL …) columns
		d := qsRecDB(t, 17, userCols, [][]driver.Value{row})
		d.server.info.EngineEdition = tc.edition
		users, err := d.Users(t.Context())
		if err != nil || len(users) != 1 {
			t.Fatalf("edition %d: Users = %v, %v", tc.edition, users, err)
		}
		if got := strings.Contains(qsRec.last(t).sql, "sys.server_principals"); got != tc.join {
			t.Errorf("edition %d: query joins sys.server_principals = %v, want %v", tc.edition, got, tc.join)
		}
		if users[0].LoginName != "" || users[0].MappedObject != "signing_cert" {
			t.Errorf("edition %d: LoginName %q, MappedObject %q", tc.edition, users[0].LoginName, users[0].MappedObject)
		}
	}
}

func TestUsersCancellationAfterScanIsNotSuccessful(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "healthy", true: "cancelled"}[cancelled], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				lifetime, stop := context.WithCancel(t.Context())
				defer stop()
				connector := &mappingCompletionConnector{match: "FROM   sys.database_principals dp"}
				if cancelled {
					connector.cancel = cancel
				}
				pool := sql.OpenDB(connector)
				defer pool.Close()
				captured.reset(cannedRow{match: connector.match, cols: userCols, row: userRow()})
				database := &Database{server: &Server{db: pool, ctx: lifetime}, Name: "testdb"}
				users, err := database.Users(ctx)
				if !connector.scanned {
					t.Fatal("fixture did not scan the final user column")
				}
				if cancelled {
					if !errors.Is(err, context.Canceled) || users != nil {
						t.Fatalf("cancelled users presented as success: users=%v err=%v", users, err)
					}
				} else if err != nil || len(users) != 1 || users[0].Name != "cert_user" ||
					users[0].MappedObject != "signing_cert" {
					t.Fatalf("healthy user lost: users=%v err=%v", users, err)
				}
			})
		})
	}
}

func TestDBRowsClosePreservesHealthyCompletion(t *testing.T) {
	for _, scope := range []string{"server", "database"} {
		t.Run(scope, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			lifetime, stop := context.WithCancel(t.Context())
			defer stop()
			pool := sql.OpenDB(&mappingCompletionConnector{match: "FROM   sys.database_principals dp"})
			defer pool.Close()
			captured.reset(cannedRow{
				match: "FROM   sys.database_principals dp", cols: userCols, row: userRow(),
			})
			server := &Server{db: pool, ctx: lifetime}
			query := userSelect(true, "")
			var rows *dbRows
			var err error
			if scope == "server" {
				rows, err = server.query(ctx, query)
			} else {
				rows, err = (&Database{server: server, Name: "testdb"}).query(ctx, query)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			if !rows.Next() {
				t.Fatalf("healthy row missing: %v", rows.Err())
			}
			if err := scanUser(rows.Scan, &User{}); err != nil {
				t.Fatal(err)
			}
			if rows.Next() || rows.Err() != nil {
				t.Fatalf("unexpected completion: %v", rows.Err())
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				for range 100 {
					if err := rows.Err(); err != nil {
						t.Errorf("concurrent completion changed: %v", err)
						return
					}
				}
			}()
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			cancel()
			<-done
			if err := rows.Err(); err != nil {
				t.Fatalf("cleanup or later cancellation changed healthy completion: %v", err)
			}
		})
	}
}

func TestDBRowsPreservesDriverCompletionError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cause := errors.New("driver completion failed")
	connector := &mappingCompletionConnector{
		match: "FROM   sys.database_principals dp", closeErr: cause,
	}
	pool := sql.OpenDB(connector)
	defer pool.Close()
	captured.reset(cannedRow{match: connector.match, cols: userCols, row: userRow()})
	rows, err := (&Server{db: pool}).query(ctx, userSelect(true, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal("fixture did not return its user row")
	}
	if err := scanUser(rows.Scan, &User{}); err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Fatal("fixture returned an extra row")
	}
	cancel()
	if err := rows.Err(); !errors.Is(err, cause) {
		t.Fatalf("driver completion error was replaced: %v", err)
	}
}
