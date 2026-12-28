package gosmo

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// -- Triggers ------------------------------------------------------------------

// Trigger represents a DML trigger attached to a table or view.
type Trigger struct {
	db *Database

	Name      string
	TableName string
	Schema    string
	IsEnabled bool
	Events    []string
}

// Triggers returns all DML triggers in the database.
func (d *Database) Triggers(ctx context.Context) ([]*Trigger, error) {
	return d.triggersWhere(ctx, "", nil)
}

func (d *Database) triggersWhere(ctx context.Context, where string, args []any) ([]*Trigger, error) {
	q := `
SELECT tr.name, OBJECT_NAME(tr.parent_id), SCHEMA_NAME(o.schema_id),
       tr.is_disabled,
       ` + jsonList("te.type_desc", `
        FROM   sys.trigger_events te
        WHERE  te.object_id = tr.object_id`, "") + ` AS events
FROM   sys.triggers tr
JOIN   sys.objects o   ON o.object_id  = tr.parent_id
WHERE  tr.is_ms_shipped = 0 AND tr.parent_class = 1 ` + where + `
ORDER  BY tr.name`

	rows, err := d.query(ctx, q, args...)
	return scanRows(rows, err, fmt.Sprintf("list triggers in %q", d.Name), func(scan func(...any) error) (*Trigger, error) {
		t := &Trigger{db: d}
		var events sql.NullString
		var isDisabled bool
		if err := scan(&t.Name, &t.TableName, &t.Schema, &isDisabled,
			&events); err != nil {
			return nil, err
		}
		t.IsEnabled = !isDisabled
		var err error
		if t.Events, err = decodeJSONList(events); err != nil {
			return nil, err
		}
		return t, nil
	})
}

// TriggerByName returns one DML trigger by schema and name. schema is the
// trigger's own schema, which is the schema of the table or view it is
// defined on.
//
// It returns an error satisfying errors.Is(err, ErrNotFound) when the
// database has no such DML trigger.
func (d *Database) TriggerByName(ctx context.Context, schema, name string) (*Trigger, error) {
	if err := requireSchema("trigger by name", schema, name); err != nil {
		return nil, err
	}
	trs, err := d.triggersWhere(ctx,
		"AND SCHEMA_NAME(o.schema_id) COLLATE DATABASE_DEFAULT = @p1 AND tr.name = @p2", []any{schema, name})
	if err != nil {
		return nil, fmt.Errorf("gosmo: find trigger %s in %q: %w", qualifiedName(schema, name), d.Name, err)
	}
	if len(trs) == 0 {
		return nil, notFoundf("gosmo: trigger %s not found in %q", qualifiedName(schema, name), d.Name)
	}
	return trs[0], nil
}

// TriggerRef returns a lightweight handle for the DML trigger [schema].[name]
// — no query; every field but Schema and Name is zero. schema is the
// trigger's own schema, which is the schema of the table or view it is
// defined on. See Server.DatabaseRef for when a handle is the right form.
func (d *Database) TriggerRef(schema, name string) *Trigger {
	return &Trigger{db: d, Schema: schema, Name: name}
}

// Database returns the database the trigger belongs to.
func (t *Trigger) Database() *Database { return t.db }

// Definition returns the trigger's T-SQL text: "" for an encrypted or CLR
// trigger, ErrNotFound when there is no such DML trigger. Listings do not
// carry it; this reads it by name, so a TriggerRef is enough.
func (t *Trigger) Definition(ctx context.Context) (string, error) {
	return t.db.moduleDefinition(ctx, "trigger", "o.type IN ('TR','TA')", t.Schema, t.Name)
}

// Drop drops the trigger. A trigger that isn't there is the server's error,
// not a silent success — see the note on Table.Drop.
func (t *Trigger) Drop(ctx context.Context) error {
	return t.db.dropSchemaObject(ctx, "trigger", "TRIGGER", t.Schema, t.Name)
}

// Rename renames the trigger (sp_rename's 'OBJECT' class). newName is a bare
// name.
//
// There is no Transfer: a DML trigger belongs to its table and moves with
// it, and ALTER SCHEMA ... TRANSFER refuses one.
func (t *Trigger) Rename(ctx context.Context, newName string) error {
	if err := t.db.renameSchemaObject(ctx, "trigger", renameObjectClass, t.Schema, t.Name, newName); err != nil {
		return err
	}
	setIfApplied(ctx, &t.Name, newName)
	return nil
}

// DropOn drops the trigger only when it is on the expected table or view in
// its schema. parent is a bare object name, not a qualified name. A trigger
// recreated on another object is the server's error, and is not dropped. A
// replacement on the same parent is not distinguished from the original.
//
// DROP TRIGGER cannot name the parent, so DISABLE TRIGGER ... ON does, in the
// same transaction: it refuses another parent, needs no right the drop does
// not, raises no DDL event, and holds the trigger's Sch-M lock until the
// commit. See execOn for a natively compiled trigger, which is checked but
// not locked.
func (t *Trigger) DropOn(ctx context.Context, parent string) error {
	if err := t.requireParent("drop", parent); err != nil {
		return err
	}
	qn := qualifiedName(t.Schema, t.Name)
	drop := "DROP TRIGGER " + qn
	if err := t.execOn(ctx, parent, drop, []string{
		"DISABLE TRIGGER " + qn + " ON " + qualifiedName(t.Schema, parent),
		drop,
	}); err != nil {
		return fmt.Errorf("gosmo: drop trigger %s on %s in %q: %w", qn, qualifiedName(t.Schema, parent), t.db.Name, err)
	}
	return nil
}

// RenameOn is Rename for a trigger expected on parent, with DropOn's
// argument and guarantee: a trigger on another object keeps its name.
//
// The parent is checked after sp_rename, not before: the rename holds the
// trigger's Sch-M lock until the commit, so what the check reads is what was
// renamed, and a mismatch rolls it back. DropOn's DISABLE would leave a
// surviving trigger disabled.
func (t *Trigger) RenameOn(ctx context.Context, parent, newName string) error {
	if err := t.requireParent("rename", parent); err != nil {
		return err
	}
	qn := qualifiedName(t.Schema, t.Name)
	if newName == "" {
		return invalidf("gosmo: rename trigger %s: new name is required", qn)
	}
	rename := "EXEC sp_rename @objname = " + QuoteLiteral(qn) + ", @newname = " + QuoteLiteral(newName) +
		", @objtype = N'" + renameObjectClass + "'"
	if err := t.execOn(ctx, parent, rename, []string{
		rename,
		"IF NOT EXISTS (SELECT 1 FROM sys.triggers WHERE object_id = OBJECT_ID(" + QuoteLiteral(qualifiedName(t.Schema, newName)) +
			") AND parent_id = OBJECT_ID(" + QuoteLiteral(qualifiedName(t.Schema, parent)) +
			"))\n    RAISERROR(N'The trigger is not on the expected table or view.', 16, 1)",
	}); err != nil {
		return fmt.Errorf("gosmo: rename trigger %s on %s in %q to %q: %w",
			qn, qualifiedName(t.Schema, parent), t.db.Name, newName, err)
	}
	setIfApplied(ctx, &t.Name, newName)
	return nil
}

// requireParent refuses a write on an expected parent with a name missing.
func (t *Trigger) requireParent(verb, parent string) error {
	if err := requireSchema(verb+" trigger", t.Schema, t.Name); err != nil {
		return err
	}
	if parent == "" {
		return invalidf("gosmo: %s trigger %s: expected parent is required", verb, qualifiedName(t.Schema, t.Name))
	}
	return nil
}

// execOn runs guarded, which checks the trigger's parent itself, as one
// atomic write.
//
// SQL Server refuses to drop or rename a natively compiled trigger inside a
// transaction (Msg 12331, 12352), so one found on parent runs plain alone
// instead. That is a check and then the write, in one batch: a replacement
// landing between the two is not caught. Inside InTransaction there is
// nothing to choose, and the server's refusal stands.
func (t *Trigger) execOn(ctx context.Context, parent, plain string, guarded []string) error {
	if txFrom(ctx, t.db.server) != nil && !Scripting(ctx) {
		return t.db.execAtomic(ctx, guarded)
	}
	_, err := t.db.exec(ctx, `IF EXISTS (SELECT 1 FROM sys.triggers tr JOIN sys.sql_modules m ON m.object_id = tr.object_id
           WHERE tr.object_id = OBJECT_ID(`+QuoteLiteral(qualifiedName(t.Schema, t.Name))+`)
           AND tr.parent_id = OBJECT_ID(`+QuoteLiteral(qualifiedName(t.Schema, parent))+`)
           AND m.uses_native_compilation = 1)
    `+plain+`;
ELSE
BEGIN
`+atomicBatch(guarded)+`
END`)
	return err
}

// SetEnabled enables the trigger when on is true and disables it otherwise;
// a disabled trigger keeps its definition. The statement
// names the table or view the trigger is on; a TriggerRef, which has no
// TableName, looks it up by name first (ErrNotFound when there is no such
// DML trigger) without caching it on the handle.
func (t *Trigger) SetEnabled(ctx context.Context, on bool) error {
	verb := "DISABLE"
	if on {
		verb = "ENABLE"
	}
	what := fmt.Sprintf("%s trigger %s in %q", strings.ToLower(verb), qualifiedName(t.Schema, t.Name), t.db.Name)
	if err := requireSchema(strings.ToLower(verb)+" trigger", t.Schema, t.Name); err != nil {
		return err
	}
	parent, err := t.parentName(ctx, what)
	if err != nil {
		return err
	}
	return t.SetEnabledOn(ctx, parent, on)
}

// SetEnabledOn enables or disables the trigger only on the expected table or
// view in its schema. parent is a bare object name, not a qualified name.
// No lookup is made: SQL Server checks the parent in the ENABLE/DISABLE
// statement itself, so a trigger recreated on another object is not toggled.
// A replacement on the same parent is not distinguished from the original.
func (t *Trigger) SetEnabledOn(ctx context.Context, parent string, on bool) error {
	verb := "DISABLE"
	if on {
		verb = "ENABLE"
	}
	if err := t.requireParent(strings.ToLower(verb), parent); err != nil {
		return err
	}
	stmt := fmt.Sprintf("%s TRIGGER %s ON %s", verb, qualifiedName(t.Schema, t.Name), qualifiedName(t.Schema, parent))
	if _, err := t.db.exec(ctx, stmt); err != nil {
		return fmt.Errorf("gosmo: %s trigger %s on %s in %q: %w",
			strings.ToLower(verb), qualifiedName(t.Schema, t.Name), qualifiedName(t.Schema, parent), t.db.Name, err)
	}
	setIfApplied(ctx, &t.IsEnabled, on)
	return nil
}

// parentName is the table or view the trigger is on: TableName when the
// handle was read from the catalog, else one lookup by name. A DML trigger's
// schema is its parent's, so the schema predicate is on the parent.
func (t *Trigger) parentName(ctx context.Context, what string) (string, error) {
	if t.TableName != "" {
		return t.TableName, nil
	}
	const q = `
SELECT p.name
FROM   sys.triggers tr
JOIN   sys.objects p ON p.object_id = tr.parent_id
WHERE  tr.parent_class = 1 AND SCHEMA_NAME(p.schema_id) COLLATE DATABASE_DEFAULT = @p1 AND tr.name = @p2`
	var parent string
	err := t.db.queryRowScan(ctx, q, []any{t.Schema, t.Name}, &parent)
	return foundRow(parent, err,
		notFoundf("gosmo: trigger %s not found in %q", qualifiedName(t.Schema, t.Name), t.db.Name), what)
}
