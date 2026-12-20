package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

// A role whose name holds ", " came back as two roles while the roles were
// read as one comma-joined string and split. They are now one row each,
// grouped in Go, and a user in no role reads as no roles rather than one
// empty-named one.
func TestUserMappingsGroupRolesWithoutSplittingNames(t *testing.T) {
	tbl := captureTable(t)
	db := tbl.db
	captured.reset(cannedRow{
		match: "sys.database_role_members rm",
		cols:  []string{"db", "principal_id", "name", "default_schema_name", "role"},
		rows: [][]driver.Value{
			{db.Name, int64(5), "app", "dbo", "db_datareader"},
			{db.Name, int64(5), "app", "dbo", "readers, and writers"},
			{db.Name, int64(9), "app_alias", "", nil},
		},
	})
	l := &Login{server: db.server, Name: "app", SID: []byte{1}}
	got, err := l.userMappingsIn(t.Context(), db)
	if err != nil {
		t.Fatalf("userMappingsIn: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d mappings, want 2: %+v", len(got), got)
	}
	if want := []string{"db_datareader", "readers, and writers"}; !slices.Equal(got[0].Roles, want) {
		t.Errorf("roles = %q, want %q", got[0].Roles, want)
	}
	if got[0].User != "app" || got[0].DefaultSchema != "dbo" || got[0].Database != db.Name {
		t.Errorf("mapping = %+v", got[0])
	}
	if got[1].User != "app_alias" || got[1].Roles != nil {
		t.Errorf("second mapping = %+v, want app_alias with no roles", got[1])
	}
}

type mappingCompletionConnector struct {
	cancel      context.CancelFunc
	cancelAtRow int
	scanned     bool
	match       string
	closeErr    error
	allowTx     bool
}

func (c *mappingCompletionConnector) Driver() driver.Driver { return captureDriver{} }

func (c *mappingCompletionConnector) Connect(context.Context) (driver.Conn, error) {
	return &mappingCompletionConn{captureConn: &captureConn{}, owner: c}, nil
}

type mappingCompletionConn struct {
	*captureConn
	owner *mappingCompletionConnector
}

func (c *mappingCompletionConn) Begin() (driver.Tx, error) {
	if c.owner.allowTx {
		return useTx{}, nil
	}
	return c.captureConn.Begin()
}

func (c *mappingCompletionConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	rows, err := c.captureConn.QueryContext(ctx, query, args)
	if _, inner, _, ok := unwrapProcRead(query, args); ok {
		query = inner
	}
	match := c.owner.match
	if match == "" {
		match = "sys.database_role_members rm"
	}
	if err != nil || !strings.Contains(query, match) {
		return rows, err
	}
	return &mappingCompletionRows{
		Rows: rows, owner: c.owner, values: make([]driver.Value, len(rows.Columns())),
	}, nil
}

type mappingCompletionRows struct {
	driver.Rows
	owner  *mappingCompletionConnector
	values []driver.Value
	row    int
}

func (r *mappingCompletionRows) Close() error {
	if err := r.Rows.Close(); err != nil {
		return err
	}
	return r.owner.closeErr
}

func (r *mappingCompletionRows) NextRow() error {
	err := r.Rows.Next(r.values)
	if err == nil {
		r.row++
	}
	return err
}

func (r *mappingCompletionRows) ScanColumn(ctx driver.ScanContext, index int, dest any) error {
	if err := sql.ConvertAssign(ctx, dest, r.values[index]); err != nil {
		return err
	}
	if index == len(r.values)-1 {
		r.owner.scanned = true
		if r.owner.cancel != nil && (r.owner.cancelAtRow == 0 || r.row == r.owner.cancelAtRow) {
			r.owner.cancel()
		}
	}
	return nil
}

func TestUserMappingsCancellationAfterScanIsNotSuccessful(t *testing.T) {
	for _, method := range []string{"batch", "single"} {
		for _, cancelled := range []bool{false, true} {
			t.Run(method+"/"+map[bool]string{false: "healthy", true: "cancelled"}[cancelled], func(t *testing.T) {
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
					login := &Login{server: &Server{db: pool}, Name: "app", SID: []byte{1}}
					database := &Database{server: login.server, Name: "testdb", State: DatabaseOnline}
					var mappings []*LoginUserMapping
					var err error
					if method == "single" {
						mappings, err = login.userMappingsIn(ctx, database)
					} else {
						mappings, err = login.UserMappingsIn(ctx, []*Database{database})
					}
					if !connector.scanned {
						t.Fatal("fixture did not scan the final mapping column")
					}
					if cancelled {
						if !errors.Is(err, context.Canceled) || mappings != nil {
							t.Fatalf("cancelled mapping presented as success: mappings=%v err=%v", mappings, err)
						}
					} else if err != nil || len(mappings) != 1 || mappings[0].User != "app" ||
						!slices.Equal(mappings[0].Roles, []string{"db_datareader"}) {
						t.Fatalf("healthy mapping lost: mappings=%v err=%v", mappings, err)
					}
				})
			})
		}
	}
}
