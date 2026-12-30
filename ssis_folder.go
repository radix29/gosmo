package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// ssis_folder.go covers the catalog's folders, and what the catalog's writes
// share: the call builder and the write that reads an id back.

// ssisCall builds one call of a catalog procedure. Values that need more than
// a literal — a sql_variant — are declared ahead of the EXEC, which takes no
// expressions.
type ssisCall struct {
	declare []string
	args    procArgs
}

func (c *ssisCall) str(name, v string) *ssisCall { c.args.str(name, v); return c }

func (c *ssisCall) raw(name, v string) *ssisCall { c.args.raw(name, v); return c }

// render is the batch: the declarations, then the call.
func (c *ssisCall) render(proc string) string {
	stmt := "EXEC catalog." + proc
	if len(c.args.parts) > 0 {
		stmt += " " + strings.Join(c.args.parts, ", ")
	}
	return strings.Join(append(c.declare, stmt), "\n") + ";"
}

// ssisAtomic is stmts as one batch that applies all of them or none. It is
// not atomicBatch: the catalog's procedures keep their own savepoints, which
// is all they need to run inside a transaction.
func ssisAtomic(stmts ...string) string {
	if len(stmts) == 1 {
		return stmts[0]
	}
	return "BEGIN TRY\nBEGIN TRANSACTION;\n" + strings.Join(stmts, "\n") +
		"\nCOMMIT;\nEND TRY\nBEGIN CATCH\nIF @@TRANCOUNT > 0 ROLLBACK;\nTHROW;\nEND CATCH;"
}

// exec runs one write in SSISDB.
func (is IntegrationServices) exec(ctx context.Context, what, stmt string) error {
	return is.execShown(ctx, what, stmt, stmt)
}

// execShown is exec for a statement carrying a secret: shown is stmt with a
// placeholder for it.
func (is IntegrationServices) execShown(ctx context.Context, what, stmt, shown string) error {
	if _, err := is.db().execSecret(ctx, stmt, shown); err != nil {
		return fmt.Errorf("gosmo: %s: %w", what, err)
	}
	return nil
}

// execID is execShown for a write that leaves the id of what it made in
// @result, a bigint the batch declares. The id comes back on failure too when
// the procedure got that far: a failed deployment is an operation whose
// messages say why. args bind @p1 upward.
func (is IntegrationServices) execID(ctx context.Context, what, stmt, shown string, args ...any) (int64, error) {
	db := is.db()
	if Scripting(ctx) {
		if _, err := db.execShown(ctx, stmt, shown, args...); err != nil {
			return 0, fmt.Errorf("gosmo: %s: %w", what, err)
		}
		return 0, nil
	}
	var id sql.NullInt64
	err := db.execIn(ctx, stmt+"\nSELECT @result;", args, func(ctx context.Context, c sqlConn, q string, args []any) error {
		return c.QueryRowContext(ctx, q, args...).Scan(&id)
	})
	if err != nil {
		return id.Int64, fmt.Errorf("gosmo: %s: %w", what, err)
	}
	if observerFrom(ctx) != nil {
		sent, berr := bindScriptArgs(shown, args)
		if berr != nil {
			sent = shown
		}
		observe(ctx, is.server, ScriptEntry{Server: scriptServerName(ctx, is.server), Database: db.Name, SQL: sent})
	}
	return id.Int64, nil
}

const ssisDeclareResult = "DECLARE @result bigint;"

// SSISFolder is a folder of the catalog, which holds projects and
// environments.
type SSISFolder struct {
	server *Server

	FolderID    int64
	Name        string
	Description string
	CreatedBy   string
	CreatedTime time.Time
}

// Server returns the server the folder is on.
func (f *SSISFolder) Server() *Server { return f.server }

func (f *SSISFolder) is() IntegrationServices { return f.server.IntegrationServices() }

// FolderRef returns a handle to the folder without reading it.
func (is IntegrationServices) FolderRef(name string) *SSISFolder {
	return &SSISFolder{server: is.server, Name: name}
}

const ssisFolderSelect = `
SELECT f.folder_id, f.name, ISNULL(f.description, N''), f.created_by_name, f.created_time
FROM   catalog.folders f`

func scanSSISFolder(d *Database, scan func(...any) error) (*SSISFolder, error) {
	f := &SSISFolder{server: d.server}
	return f, scan(&f.FolderID, &f.Name, &f.Description, &f.CreatedBy, &f.CreatedTime)
}

// Folders lists the folders this login may see, by name.
func (is IntegrationServices) Folders(ctx context.Context) ([]*SSISFolder, error) {
	return readAll(ctx, is.db(), scanSSISFolder, ssisFolderSelect+"\nORDER  BY f.name", nil, "list SSIS folders")
}

// FolderByName reads one folder, or returns an error wrapping ErrNotFound.
func (is IntegrationServices) FolderByName(ctx context.Context, name string) (*SSISFolder, error) {
	return readByName(ctx, is.db(), scanSSISFolder, ssisFolderSelect+"\nWHERE  f.name = @p1", []any{name},
		notFoundf("gosmo: SSIS folder %q not found", name), fmt.Sprintf("read SSIS folder %q", name))
}

// CreateSSISFolderRequest describes a folder to create.
type CreateSSISFolderRequest struct {
	Name        string
	Description string
}

// CreateFolder creates a folder. It needs ssis_admin or sysadmin.
func (is IntegrationServices) CreateFolder(ctx context.Context, req CreateSSISFolderRequest) (*SSISFolder, error) {
	if req.Name == "" {
		return nil, invalidf("gosmo: create SSIS folder: name is required")
	}
	stmts := []string{new(ssisCall).str("@folder_name", req.Name).render("create_folder")}
	if req.Description != "" {
		stmts = append(stmts, ssisFolderDescription(req.Name, req.Description))
	}
	if err := is.exec(ctx, fmt.Sprintf("create SSIS folder %q", req.Name), ssisAtomic(stmts...)); err != nil {
		return nil, err
	}
	return createdByName(ctx, is.FolderRef(req.Name), is.FolderByName, req.Name)
}

func ssisFolderDescription(name, description string) string {
	return new(ssisCall).str("@folder_name", name).str("@folder_description", description).render("set_folder_description")
}

// SetDescription changes the folder's description.
func (f *SSISFolder) SetDescription(ctx context.Context, description string) error {
	if err := f.is().exec(ctx, fmt.Sprintf("describe SSIS folder %q", f.Name), ssisFolderDescription(f.Name, description)); err != nil {
		return err
	}
	setIfApplied(ctx, &f.Description, description)
	return nil
}

// Rename renames the folder. An environment reference that names the folder
// keeps the old name, and no longer resolves.
func (f *SSISFolder) Rename(ctx context.Context, newName string) error {
	if newName == "" {
		return invalidf("gosmo: rename SSIS folder %q: the new name is required", f.Name)
	}
	stmt := new(ssisCall).str("@old_name", f.Name).str("@new_name", newName).render("rename_folder")
	if err := f.is().exec(ctx, fmt.Sprintf("rename SSIS folder %q", f.Name), stmt); err != nil {
		return err
	}
	setIfApplied(ctx, &f.Name, newName)
	return nil
}

// Drop deletes the folder, which the server refuses unless it is empty (Msg
// 27196).
func (f *SSISFolder) Drop(ctx context.Context) error {
	return f.is().exec(ctx, fmt.Sprintf("drop SSIS folder %q", f.Name),
		new(ssisCall).str("@folder_name", f.Name).render("delete_folder"))
}
