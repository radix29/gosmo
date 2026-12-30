package gosmo_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/radix29/gosmo"
	"github.com/radix29/gosmo/gosmotest"
)

// A cancelled RESTORE leaves SSISDB RESTORING, and dropping it so leaves its
// files, which refuse the next create: it is restored to the end and then
// dropped. A database this call did not make, or a restore the server refused,
// is left alone.
func TestSSISCreateCancelledDuringTheRestore(t *testing.T) {
	refused := mssql.Error{Number: 1834, Class: 16, Message: "the file is in use"}
	for _, c := range []struct {
		name                 string
		fail                 error
		left                 []any // SSISDB's state, nil when there is none of this call's
		wantFinish, wantDrop bool
	}{
		{"restoring", context.Canceled, []any{1}, true, true},
		{"restored already", context.Canceled, []any{0}, false, true},
		{"not this call's", context.Canceled, nil, false, false},
		{"refused", refused, []any{1}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := gosmotest.New(t)
			f.Info.Version = "Microsoft SQL Server 2025 on Windows"
			f.On("SELECT CONVERT(nvarchar(30), GETDATE(), 126)", gosmotest.Rows([]any{"2026-12-30T19:00:00"}))
			if c.left == nil {
				f.On("create_date >=", gosmotest.Sets(gosmotest.Set{Columns: []string{"state"}}))
			} else {
				f.On("create_date >=", gosmotest.Rows(c.left))
			}
			f.OnExec(", REPLACE;", gosmotest.Rows())
			f.OnExec("RESTORE DATABASE [SSISDB]", gosmotest.Fail(c.fail))
			f.On("user_access_desc", gosmotest.Rows([]any{"MULTI_USER"}))

			_, err := f.Server().IntegrationServices().CreateCatalog(t.Context(), gosmo.CreateSSISCatalogRequest{Password: "p"})
			var ce *gosmo.SSISCreateError
			if !errors.As(err, &ce) || ce.Step != gosmo.SSISStepRestore || len(ce.Left) != 0 {
				t.Fatalf("err = %v; want the restore's, with nothing left", err)
			}
			at := func(text string) int {
				return slices.IndexFunc(f.Queries(), func(q gosmotest.Query) bool { return strings.Contains(q.Text, text) })
			}
			finish, drop := at(", REPLACE;"), at("DROP DATABASE [SSISDB]")
			if finish >= 0 != c.wantFinish || drop >= 0 != c.wantDrop || drop >= 0 && finish > drop {
				t.Errorf("finished at %d, dropped at %d; want %v, %v, in that order", finish, drop, c.wantFinish, c.wantDrop)
			}
		})
	}
}

// configure_catalog writes its operation as Running ahead of its own
// transaction: outside one of the batch's, a cancel left it so for good.
func TestSSISEncryptionChangeIsInATransaction(t *testing.T) {
	ctx, col := gosmo.WithScript(t.Context())
	if err := gosmotest.New(t).Server().IntegrationServices().CatalogRef().Alter(ctx,
		gosmo.SSISCatalogChanges{EncryptionAlgorithm: new("AES_128")}); err != nil {
		t.Fatal(err)
	}
	last, s := 0, col.String()
	for _, want := range []string{"SET SINGLE_USER", "BEGIN TRANSACTION;", "configure_catalog", "COMMIT;", "SET MULTI_USER"} {
		i := strings.Index(s[last:], want)
		if i < 0 {
			t.Fatalf("no %q after offset %d in:\n%s", want, last, s)
		}
		last += i
	}
}
