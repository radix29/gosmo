package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/radix29/gosmo/tsql"
)

type scriptCtxKey struct{}

// scriptServerKey carries the instance name WithScriptServer overrides.
type scriptServerKey struct{}

// ScriptEntry is one statement a ScriptCollector captured, with where it
// would have run.
type ScriptEntry struct {
	// Server is the instance the statement would have run on: the
	// connected server's @@SERVERNAME, or the name WithScriptServer gave.
	// It is "" for a Server whose info was never loaded.
	Server string
	// Database is the database a database-scoped write would have run in,
	// and "" for a server-scoped one — which runs in whatever database the
	// session is in.
	Database string
	// SQL is the statement alone, with any bound parameters substituted and
	// no USE in front of it: Database says where it goes.
	SQL string
}

// ScriptCollector accumulates the SQL statements a write method would have
// executed, instead of running them. See WithScript. The entries are
// guarded by mu since nothing stops a caller from reusing one
// collector/context across write calls issued from multiple goroutines
// concurrently — which is why they are read through Entries and Len, never
// a field.
//
// String renders the whole capture as one runnable script, which is what a
// caller handing it to a person wants. Joining the entries by hand is the
// mistake it exists to prevent: some statements must open their batch
// (CREATE SCHEMA, CREATE PROCEDURE, CREATE VIEW …), and two entries sharing a
// batch collide on anything batch-scoped, such as a second DECLARE of the
// same variable.
type ScriptCollector struct {
	mu      sync.Mutex
	entries []ScriptEntry
}

// append adds e under mu — the only way exec should touch the entries.
func (c *ScriptCollector) append(e ScriptEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = append(c.entries, e)
}

// Add appends entries as if they had been captured, in order. It is for
// statements gathered elsewhere — those a WithStatementObserver reported as
// they ran — so String renders them as the script WithScript would have
// produced: a dry run's preview and the real run's record compare as text.
func (c *ScriptCollector) Add(entries ...ScriptEntry) {
	for _, e := range entries {
		c.append(e)
	}
}

// Entries returns a copy of every captured entry, in capture order.
func (c *ScriptCollector) Entries() []ScriptEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.entries)
}

// Len returns how many entries have been captured.
func (c *ScriptCollector) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Statements returns each captured entry as a script runnable on its own: a
// database-scoped entry is preceded by "USE [db];" and a GO, so it opens its
// own batch; a server-scoped one is its SQL alone. Unlike String, nothing
// says which instance an entry belongs to.
func (c *ScriptCollector) Statements() []string {
	entries := c.Entries()
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.SQL
		if e.Database != "" {
			out[i] = scriptUse(e.Database) + e.SQL
		}
	}
	return out
}

// String renders every captured entry as one script, each statement in a
// batch of its own (followed by GO), in capture order:
//
//   - a database-scoped entry is preceded by USE whenever the database
//     differs from the one the script is already in;
//   - a server-scoped entry that follows a database-scoped one is preceded by
//     USE [master], so it does not run inside that database — DROP DATABASE
//     of the database a session is using fails;
//   - when the entries span more than one instance, a "-- on <server>" line
//     opens each run of entries for the same instance, and each run starts
//     with no database assumed, since it is a different session.
//
// It returns "" when nothing was captured.
func (c *ScriptCollector) String() string {
	entries := c.Entries()
	multi := slices.ContainsFunc(entries, func(e ScriptEntry) bool { return e.Server != entries[0].Server })
	var b strings.Builder
	cur := "" // the database the session is known to be in; "" = its default
	for i, e := range entries {
		if i > 0 {
			b.WriteString("\n")
		}
		if multi && (i == 0 || e.Server != entries[i-1].Server) {
			name := e.Server
			if name == "" {
				name = "(unknown instance)"
			}
			fmt.Fprintf(&b, "-- on %s\n", tsql.CommentSafe(name))
			cur = ""
		}
		switch {
		case e.Database != "" && e.Database != cur:
			b.WriteString(scriptUse(e.Database))
			cur = e.Database
		case e.Database == "" && cur != "":
			// An entry that starts from master itself (fromMaster) needs
			// no second USE.
			if !strings.HasPrefix(e.SQL, fromMaster("")) {
				b.WriteString(scriptUse("master"))
			}
			cur = ""
		}
		b.WriteString(e.SQL)
		b.WriteString("\nGO\n")
	}
	return b.String()
}

// scriptUse is the batch that switches a script into db. The GO is what lets
// the statement after it open a batch — CREATE SCHEMA and CREATE PROCEDURE
// refuse to run after a USE in the same one (Msg 111).
func scriptUse(db string) string {
	return "USE " + QuoteName(db) + ";\nGO\n"
}

// WithScript returns a derived context carrying a *ScriptCollector. Every
// gosmo write method invoked with the returned context appends its
// statement to the collector and returns as if it had succeeded, without
// touching the server — callers use this to preview or hand off the exact
// SQL a set of pending edits would run (e.g. an "Script Changes" action
// that opens the statements in a query editor instead of executing them).
//
// Read methods are unaffected: only the exec chokepoints
// (Server.exec, Database.exec) consult the collector.
//
// A secret a write carries — a password, a credential's secret, a key
// source and identity value — is captured as PasswordPlaceholder,
// SecretPlaceholder, KeySourcePlaceholder or IdentityValuePlaceholder, unless
// ctx also carries WithScriptSecrets.
func WithScript(ctx context.Context) (context.Context, *ScriptCollector) {
	c := &ScriptCollector{}
	return context.WithValue(ctx, scriptCtxKey{}, c), c
}

// WithScriptServer returns a derived context under which captured entries
// record server as their ScriptEntry.Server, in place of the name of the
// Server the write was issued through. Outside WithScript it has no effect.
//
// It is for a script that spans instances the caller has not connected to:
// scripting the JOIN an availability group secondary must run needs no
// connection to the secondary, so the write is issued through a handle on
// the instance that is connected, and without this the entry would claim to
// belong there.
func WithScriptServer(ctx context.Context, server string) context.Context {
	return context.WithValue(ctx, scriptServerKey{}, server)
}

// scriptServerName is the ScriptEntry.Server for a write issued through s.
func scriptServerName(ctx context.Context, s *Server) string {
	if name, ok := ctx.Value(scriptServerKey{}).(string); ok {
		return name
	}
	if s == nil || s.info == nil {
		return ""
	}
	return s.info.Name
}

// Scripting reports whether ctx came from WithScript — that is, whether
// write methods invoked with it record their statement instead of running
// it.
//
// A caller that mirrors a write into its own state needs to know: under
// WithScript a write returns success without the server ever seeing it, so
// state derived from "it worked" is wrong. The case this exists for is a
// rename — an editor that renames an object and then re-reads it by the new
// name finds nothing, because the old name is still what the server has.
// Reads are unaffected by WithScript and go to the real server either way.
func Scripting(ctx context.Context) bool {
	_, ok := scriptFrom(ctx)
	return ok
}

// setIfApplied assigns v to *dst unless ctx is a WithScript context, where
// the write that just "succeeded" was only recorded and the server still
// holds the old value.
//
// Write methods that mirror their change back onto the receiver — a rename
// updating .Name, an enable updating .Enabled — must go through this rather
// than assigning directly. Otherwise a scripted write leaves the object
// claiming state the server does not have, and the next call built from that
// object (a second rename, a delete by name) targets an object that doesn't
// exist. Scripting(ctx) documents the same hazard for callers keeping their
// own mirrored state; this is gosmo honouring it for its own.
func setIfApplied[T any](ctx context.Context, dst *T, v T) {
	if !Scripting(ctx) {
		*dst = v
	}
}

// setPtrIfApplied is setIfApplied for the batched *Changes structs, where a
// nil field means "not part of this change" and so must not be mirrored
// back onto the receiver at all.
func setPtrIfApplied[T any](ctx context.Context, dst *T, v *T) {
	if v != nil {
		setIfApplied(ctx, dst, *v)
	}
}

// observerCtxKey carries the func(ScriptEntry) WithStatementObserver installs.
// A nil value is how unobserved hides one from a bracket's own statements.
type observerCtxKey struct{}

// WithStatementObserver returns a derived context under which fn is called
// once for every statement a write method invoked with it executed
// successfully, after the server accepted it. It is the executing-side twin
// of WithScript, hooked at the same chokepoints: a caller running several
// writes in a row learns which of them reached the server before one failed,
// which the error alone cannot say. An audit trail is the other obvious use.
//
// fn never fires under WithScript, where nothing is executed, nor for a
// statement that failed — a statement that failed part-way through a
// non-atomic batch is reported by its error, not here. It is called on the
// goroutine that issued the write, so a caller writing from several at once
// synchronises fn itself. An observer already on ctx keeps firing, before fn.
//
// The entry's SQL is the statement as sent, with bound parameters substituted
// as WithScript would render them (the unbound text if they cannot be), and
// any secret replaced by its placeholder as WithScript replaces it —
// WithScriptSecrets does not change that.
//
// The two halves of a window a write opens and closes around itself — an
// audit disabled for an ALTER and re-enabled after it, a database put back to
// MULTI_USER after a failed exclusive operation — are not reported: they
// leave the server as it was, and reporting them would make a write that
// changed nothing look as if it had. A window that fails to close is the
// write's error to report.
func WithStatementObserver(ctx context.Context, fn func(ScriptEntry)) context.Context {
	if parent := observerFrom(ctx); parent != nil {
		own := fn
		fn = func(e ScriptEntry) {
			parent(e)
			own(e)
		}
	}
	return context.WithValue(ctx, observerCtxKey{}, fn)
}

func observerFrom(ctx context.Context) func(ScriptEntry) {
	fn, _ := ctx.Value(observerCtxKey{}).(func(ScriptEntry))
	return fn
}

// unobserved is ctx with any statement observer hidden, for the statements
// that open and close a window — see WithStatementObserver. The writes a
// window wraps must still get the observed context, not this one.
func unobserved(ctx context.Context) context.Context {
	if observerFrom(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, observerCtxKey{}, (func(ScriptEntry))(nil))
}

// observe reports e, a statement that ran through s, to ctx's statement
// observer, if there is one — at once, or once the transaction commits when it
// ran inside InTransaction.
func observe(ctx context.Context, s *Server, e ScriptEntry) {
	if t := txFrom(ctx, s); t != nil {
		t.hold(ctx, e)
		return
	}
	if fn := observerFrom(ctx); fn != nil {
		fn(e)
	}
}

func scriptFrom(ctx context.Context) (*ScriptCollector, bool) {
	c, ok := ctx.Value(scriptCtxKey{}).(*ScriptCollector)
	return c, ok
}

// exec is the chokepoint every server-scoped write method (and, via
// Database.exec, every database-scoped one) funnels through. It has
// Database.exec's shape, so a write moving between scopes keeps its call:
// args bind @p1, @p2, … and are substituted into the text a WithScript
// collector captures or an observer sees (see bindScriptArgs). DDL cannot
// take a parameter, so its callers pass none and build the statement complete
// via QuoteName/QuoteLiteral; a procedure's arguments can, and
// the Agent procedures bind theirs (boundArgs).
func (s *Server) exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return s.execShown(ctx, q, q, args...)
}

// execSecret is exec for a statement carrying a secret: stmt, with the
// secret, is what runs; shown, the same statement with a placeholder in its
// place (see redactSecrets), is what a statement observer sees and — unless
// ctx carries WithScriptSecrets — what a WithScript collector captures.
// Every password, credential secret and key source a write sends goes
// through here or Database.execSecret: a captured script is shown to a
// person and an observer is an audit trail, and neither may carry one.
func (s *Server) execSecret(ctx context.Context, stmt, shown string) (sql.Result, error) {
	return s.execShown(ctx, stmt, shown)
}

// execShown is Database.execShown for a server-scoped statement: q runs with
// args, shown (with args bound into its text) is what is captured or observed.
func (s *Server) execShown(ctx context.Context, q, shown string, args ...any) (sql.Result, error) {
	if c, ok := scriptFrom(ctx); ok {
		bound, err := bindScriptArgs(capturedForm(ctx, q, shown), args)
		if err != nil {
			return nil, err
		}
		c.append(ScriptEntry{Server: scriptServerName(ctx, s), SQL: bound})
		return scriptResult{}, nil
	}
	ctx, release := s.bound(ctx)
	defer release()
	var conn sqlConn = s.db
	if t := txFrom(ctx, s); t != nil {
		c, err := t.serverConn(ctx)
		if err != nil {
			return nil, err
		}
		conn = c
	}
	res, err := conn.ExecContext(ctx, q, args...)
	if err != nil {
		return nil, withAllMessages(err)
	}
	if observerFrom(ctx) != nil {
		sent, berr := bindScriptArgs(shown, args)
		if berr != nil {
			sent = shown
		}
		observe(ctx, s, ScriptEntry{Server: scriptServerName(ctx, s), SQL: sent})
	}
	return res, nil
}

// execPasswords is execSecret for a statement whose secrets are all
// passwords.
func (s *Server) execPasswords(ctx context.Context, stmt string, passwords ...string) (sql.Result, error) {
	return s.execSecret(ctx, stmt, redactSecrets(stmt, PasswordPlaceholder, passwords...))
}

// scriptSecretsKey marks a context from WithScriptSecrets.
type scriptSecretsKey struct{}

// WithScriptSecrets returns a derived context under which a WithScript
// collector captures the secrets a write carries — passwords, credential
// secrets, key sources and identity values — as they would be sent, instead
// of the placeholders it captures by default (PasswordPlaceholder and the
// rest). It is for a caller that hands the script to a
// machine to run, not to a person to read.
//
// A statement observer is unaffected: it always sees the placeholders, since
// it fires for statements that really ran and is the natural place for an
// audit trail. Outside WithScript the context has no effect.
func WithScriptSecrets(ctx context.Context) context.Context {
	return context.WithValue(ctx, scriptSecretsKey{}, true)
}

// capturedForm is what a WithScript collector records for a statement that
// runs as stmt and is shown as shown.
func capturedForm(ctx context.Context, stmt, shown string) string {
	if keep, _ := ctx.Value(scriptSecretsKey{}).(bool); keep {
		return stmt
	}
	return shown
}

// The placeholders a captured or observed statement carries in place of a
// secret, and a generated script in place of one no catalog view exposes —
// a credential's secret, a key's or a Database Mail account's password — so a
// captured write and a generated script agree. A script carries a
// placeholder rather than leaving the clause out because the clause's absence
// means something else: a credential with no secret, a key protected by the
// master key instead of a password. A placeholder cannot be mistaken for a
// real value, and fails loudly if run unreplaced.
const (
	PasswordPlaceholder  = "<insert password here>"
	SecretPlaceholder    = "<insert secret here>"
	KeySourcePlaceholder = "<insert key source here>"

	// IdentityValuePlaceholder stands in for a symmetric key's
	// IDENTITY_VALUE. Not a secret alone, but with the KEY_SOURCE it is what
	// re-creates the key, so the pair is redacted together.
	IdentityValuePlaceholder = "<insert identity value here>"
)

// redactSecrets returns stmt with every string literal whose value is one of
// secrets replaced by a literal of placeholder — the shown form execSecret
// reports. Empty secrets are ignored: an empty literal is no secret, and
// replacing it would rewrite every empty literal in the statement.
//
// It replaces whole literals, found by scanning stmt, rather than doing a
// text replace of QuoteLiteral(secret). A text replace matches inside other
// literals and tears them apart — the literal of the secret
//
//	a
//
// is a prefix of the literal of a file path a'b:
//
//	N'a'
//	N'a''b'
//
// — and a secret that is a prefix of another redacts the longer one only
// partly. The scan (tsql.Spans) skips [identifiers], "identifiers" and
// comments, where a quote opens nothing. A literal elsewhere in the statement that happens to
// equal a secret is redacted too; that costs a reader a value, never a secret.
func redactSecrets(stmt, placeholder string, secrets ...string) string {
	var out strings.Builder
	last := 0
	for sp := range tsql.Spans(stmt) {
		if !sp.IsLiteral() {
			continue
		}
		if v := sp.Unescape(stmt); v != "" && slices.Contains(secrets, v) {
			out.WriteString(stmt[last:sp.Start])
			out.WriteString(QuoteLiteral(placeholder))
			last = sp.End
		}
	}
	if last == 0 {
		return stmt
	}
	out.WriteString(stmt[last:])
	return out.String()
}

// atomicBatch renders stmts as one batch that applies all of them or none.
// It is for a multi-statement write with no single procedure behind it, whose
// half-done state is one nobody asked for. Job step reordering is the case it
// was written for: msdb cannot renumber a step in place, so a move is a
// delete followed by an insert, and a failure between the two loses the step
// outright — the delete has already committed and the step's definition only
// ever existed in gosmo's memory.
//
// Three choices here are load-bearing, each of which a plausible
// simplification removes:
//
// TRY/CATCH rather than checked return codes. msdb's job procedures raise
// before they return non-zero, so the CATCH sees the failure either way — and
// the checked form needs a batch-scoped DECLARE, which collides with itself
// as soon as a ScriptCollector concatenates two of these into one batch. That
// is the same collision bindScriptArgs describes for a second DECLARE @p1.
//
// SET XACT_ABORT ON is what rolls the transaction back when the *client* goes
// away rather than the server failing. That and the BEGIN/COMMIT around the
// statements apply outside InTransaction only: inside one, the bare ROLLBACK
// in the CATCH would end the caller's transaction too, and XACT_ABORT would
// stay on for the rest of it — so execAtomic sends atomicTxBatch there. A
// cancelled context sends an attention, which aborts the running statement
// and, with XACT_ABORT off, leaves the transaction open — and a write here
// runs on a deadline (see objectWriteTimeout on the gossms side), so that is
// not a remote case. It does not leak onto the next user of the pooled
// connection: go-mssqldb sets the TDS reset-connection bit on the first
// packet after database/sql hands the connection back out, which restores
// every SET option to its login default and rolls back anything still open.
//
// THROW, not a RAISERROR of our own, so the caller is given msdb's message
// about what actually went wrong instead of a generic one.
func atomicBatch(stmts []string) string {
	var b strings.Builder
	b.WriteString("SET XACT_ABORT ON;\nBEGIN TRY\nBEGIN TRANSACTION;\n")
	for _, stmt := range stmts {
		b.WriteString(stmt)
		b.WriteString(";\n")
	}
	b.WriteString("COMMIT TRANSACTION;\nEND TRY\nBEGIN CATCH\n" +
		"IF @@TRANCOUNT > 0 ROLLBACK TRANSACTION;\nTHROW;\nEND CATCH;")
	return b.String()
}

// atomicTxBatch is atomicBatch's form inside InTransaction: the statements in
// one batch that stops at the first failure and throws its error, with no
// transaction statements and no SET of its own. The caller's transaction is
// what makes them all-or-nothing, and serverTx.fail is what stops a failure
// that fn swallows from committing the statements before it.
func atomicTxBatch(stmts []string) string {
	var b strings.Builder
	b.WriteString("BEGIN TRY\n")
	for _, stmt := range stmts {
		b.WriteString(stmt)
		b.WriteString(";\n")
	}
	b.WriteString("END TRY\nBEGIN CATCH\nTHROW;\nEND CATCH;")
	return b.String()
}

// execAtomic runs stmts as one write that applies all of them or none:
// atomicBatch on its own, atomicTxBatch inside InTransaction on s. Under
// WithScript it is always atomicBatch — a script has no outer transaction,
// even when the context it was collected under has one. args bind the
// batch's @p1, @p2, … as exec's do, numbered across every statement.
func (s *Server) execAtomic(ctx context.Context, stmts []string, args ...any) error {
	t := txFrom(ctx, s)
	if t == nil || Scripting(ctx) {
		_, err := s.exec(ctx, atomicBatch(stmts), args...)
		return err
	}
	_, err := s.exec(ctx, atomicTxBatch(stmts), args...)
	t.fail(err)
	return err
}

// execPasswordsAtomic is execAtomic for statements whose secrets are all
// passwords (see execPasswords).
func (s *Server) execPasswordsAtomic(ctx context.Context, stmts []string, passwords ...string) error {
	t := txFrom(ctx, s)
	if t == nil || Scripting(ctx) {
		_, err := s.execPasswords(ctx, atomicBatch(stmts), passwords...)
		return err
	}
	_, err := s.execPasswords(ctx, atomicTxBatch(stmts), passwords...)
	t.fail(err)
	return err
}

// execSecretAtomic is execAtomic for statements carrying a secret that
// textual redaction cannot find, or need not: the batch runs from run and is
// observed and captured from shown, statement for statement (see
// execSecret). Mail.CreateAccount with a timeout is the case — its builder
// renders both halves already.
func (s *Server) execSecretAtomic(ctx context.Context, run, shown []string) error {
	t := txFrom(ctx, s)
	if t == nil || Scripting(ctx) {
		_, err := s.execSecret(ctx, atomicBatch(run), atomicBatch(shown))
		return err
	}
	_, err := s.execSecret(ctx, atomicTxBatch(run), atomicTxBatch(shown))
	t.fail(err)
	return err
}

// execAtomicScan is execAtomic for a write that reads a value back: stmts
// run as one atomic batch, as execAtomic sends it, followed by read — a
// SELECT of a variable the batch DECLAREd, which is batch-scoped and so
// survives END CATCH — whose one row is scanned into dest. args bind the
// batch's placeholders, as execAtomic's do. Like execScan it is never
// retried, and it does not handle Scripting(ctx): the caller collects its own
// form. It observes the batch it ran, with args bound into its text.
func (s *Server) execAtomicScan(ctx context.Context, stmts []string, read string, args []any, dest ...any) error {
	t := txFrom(ctx, s)
	batch := atomicBatch(stmts)
	if t != nil {
		batch = atomicTxBatch(stmts)
	}
	batch += "\n" + read
	err := s.execScan(ctx, batch, args, dest...)
	if t != nil {
		t.fail(err)
	}
	if err == nil {
		observeBound(ctx, s, batch, args)
	}
	return err
}

// observeBound is observe for a statement that ran with args through a path
// other than exec (execScan, execAtomicScan): the observer sees args bound
// into its text, as exec's observer does. Text that cannot be bound is
// observed as it ran.
func observeBound(ctx context.Context, s *Server, stmt string, args []any) {
	if bound, err := bindScriptArgs(stmt, args); err == nil {
		stmt = bound
	}
	observe(ctx, s, ScriptEntry{Server: scriptServerName(ctx, s), SQL: stmt})
}

// execAtomic is Server.execAtomic for a database-scoped write.
func (d *Database) execAtomic(ctx context.Context, stmts []string) error {
	t := txFrom(ctx, d.server)
	if t == nil || Scripting(ctx) {
		_, err := d.exec(ctx, atomicBatch(stmts))
		return err
	}
	_, err := d.exec(ctx, atomicTxBatch(stmts))
	t.fail(err)
	return err
}

// placeholderPat matches the driver's positional parameter placeholders
// (@p1, @p2, ...). The digits are matched greedily so "@p10" is one
// placeholder rather than "@p1" followed by a stray 0.
var placeholderPat = regexp.MustCompile(`@p([0-9]+)`)

// bindScriptArgs substitutes the literal form of each arg for its @pN
// placeholder in q, so a statement captured under WithScript is runnable on
// its own.
//
// A captured statement is handed to a query editor and run by hand, where
// nothing binds parameters — so recording the placeholder text alone produced
// a script that fails with "Must declare the scalar variable '@p1'". That was
// a real bug: Index.Rename, Table.Rename and
// Table.Drop(cascade=true) are the parameterised write methods, and
// all three are reachable from a Script Changes button.
//
// Declaring the parameters in a preamble instead would collide, not compose:
// a collector's statements are concatenated into one batch, and a second
// DECLARE @p1 in the same batch is an error.
//
// Substitution skips string literals, quoted identifiers and comments (see
// tsql.Spans). Textual replacement over the whole statement was correct
// for every statement this package binds today, and silently wrong for the
// first one to both interpolate a name and bind a parameter: an object
// actually named "@p1" reaches the statement inside a QuoteLiteral'd literal,
// and rewriting it there changes which object the DDL names — in a script the
// user is about to run by hand, which is the failure scriptLiteral refuses to
// risk for a literal it cannot render.
func bindScriptArgs(q string, args []any) (string, error) {
	if len(args) == 0 {
		return q, nil
	}
	// Checked up front rather than from inside the substitution below: a
	// named argument's placeholder is "@name", which placeholderPat does not
	// match, so a statement parameterised purely by name would otherwise
	// script with every parameter left unbound and no error to say so. No
	// method in this package binds one today (ExecProc renders its own EXEC
	// form — see scriptExecProc), which is exactly why the guard has to be
	// here and not in scriptLiteral's type switch.
	for _, a := range args {
		if na, ok := a.(sql.NamedArg); ok {
			return "", fmt.Errorf("script: named argument %q cannot be scripted positionally", na.Name)
		}
	}
	var bindErr error
	bound := make([]bool, len(args))
	var out, skipped strings.Builder
	for sp := range tsql.Spans(q) {
		text := q[sp.Start:sp.End]
		if sp.Kind != tsql.SpanCode {
			out.WriteString(text)
			skipped.WriteString(text)
			skipped.WriteByte(' ')
			continue
		}
		out.WriteString(placeholderPat.ReplaceAllStringFunc(text, func(m string) string {
			n, err := strconv.Atoi(m[2:])
			if err != nil || n < 1 || n > len(args) {
				if bindErr == nil {
					bindErr = fmt.Errorf("script: %s has no argument (%d given)", m, len(args))
				}
				return m
			}
			lit, err := scriptLiteral(args[n-1])
			if err != nil {
				if bindErr == nil {
					bindErr = fmt.Errorf("script: %s: %w", m, err)
				}
				return m
			}
			bound[n-1] = true
			return lit
		}))
	}
	if bindErr != nil {
		return "", bindErr
	}
	// A placeholder that occurs only inside skipped text is the one case the
	// skipping cannot decide: either the statement really does mention @pN in
	// a literal, or the scan mis-parsed and swallowed a live placeholder. The
	// second leaves "@p1" in a script that then fails by hand with "Must
	// declare the scalar variable" — the original bug — so it is an error here
	// rather than a statement that looks fine until it is run.
	for _, m := range placeholderPat.FindAllString(skipped.String(), -1) {
		n, err := strconv.Atoi(m[2:])
		if err != nil || n < 1 || n > len(args) || bound[n-1] {
			continue
		}
		return "", fmt.Errorf("script: %s appears only inside a literal or comment", m)
	}
	return out.String(), nil
}

// scriptLiteral renders one bound argument as the T-SQL literal that would
// have been sent for it. Only the types this package actually binds are
// supported; anything else is an error rather than a %v guess, since a
// silently wrong literal in a script the user is about to run by hand is
// worse than a refusal to produce one.
//
// Its errors carry no "script:" prefix of their own — both call sites
// (bindScriptArgs, scriptExecProc) wrap them with one plus the parameter
// they belong to, and prefixing here would put it in the middle. Neither of
// those adds "gosmo:" either: their errors reach the caller through the write
// that captured them, which wraps with "gosmo: <operation>".
func scriptLiteral(v any) (string, error) {
	if v == nil {
		return "NULL", nil
	}
	switch x := v.(type) {
	case string:
		return QuoteLiteral(x), nil
	case []byte:
		// go-mssqldb sends a nil slice as NULL and an empty non-nil one as
		// the zero-length value, so the two script differently.
		if x == nil {
			return "NULL", nil
		}
		return binaryLiteral(x), nil
	case bool:
		return strconv.Itoa(boolToInt(x)), nil
	case int:
		return strconv.Itoa(x), nil
	case int8:
		return strconv.FormatInt(int64(x), 10), nil
	case int16:
		return strconv.FormatInt(int64(x), 10), nil
	case int32:
		return strconv.FormatInt(int64(x), 10), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case uint:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint8:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint16:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint32:
		return strconv.FormatUint(uint64(x), 10), nil
	case uint64:
		return strconv.FormatUint(x, 10), nil
	case float32:
		return strconv.FormatFloat(float64(x), 'g', -1, 32), nil
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64), nil
	case time.Time:
		return timeLiteral(x), nil
	case driver.Valuer:
		dv, err := x.Value()
		if err != nil {
			return "", err
		}
		return scriptLiteral(dv)
	case sql.NamedArg:
		return "", fmt.Errorf("named argument %q cannot be scripted positionally", x.Name)
	}
	return "", fmt.Errorf("cannot script a %T argument", v)
}

// timeLiteral is the one literal form of a time.Time, for a bound argument
// (scriptLiteral) and, through datetimeLiteral, for a statement that writes a
// time as text: ISO 8601 with the T, which SQL Server reads the same whatever
// the session's DATEFORMAT or language, at t's wall-clock time.
//
//   - The offset is dropped. With it, the text no longer converts to datetime
//     or smalldatetime (Msg 241/295, live on 17); without it, a datetime,
//     datetime2 or date target reads the same wall-clock time the bound value
//     (the driver sends datetimeoffset) converts to. A datetimeoffset target
//     would read it as +00:00 — a different instant than the bound value
//     unless t is UTC — so a caller that knows its target is datetimeoffset
//     uses datetimeoffsetLiteral instead (scriptExecProc reads the
//     procedure's parameter type for that, and refuses a non-UTC time whose
//     target it cannot tell).
//   - The fraction is trimmed to the digits it needs, up to seven. datetime
//     and smalldatetime take at most three (Msg 241/295 for more), so a time
//     meant for one of them is truncated to the millisecond first
//     (datetimeLiteral), or its script will not run by hand.
func timeLiteral(t time.Time) string {
	return "'" + t.Format("2006-01-02T15:04:05.9999999") + "'"
}

// datetimeoffsetLiteral is timeLiteral with t's offset, for a datetimeoffset
// target: the same instant and offset the driver sends for a bound t.
func datetimeoffsetLiteral(t time.Time) string {
	return "'" + t.Format("2006-01-02T15:04:05.9999999-07:00") + "'"
}

// datetimeLiteral is timeLiteral truncated to the millisecond, for text whose
// target is a datetime: Database Mail's purge parameters and RESTORE's STOPAT.
func datetimeLiteral(t time.Time) string {
	return timeLiteral(t.Truncate(time.Millisecond))
}

// dereference reads through a pointer to the value it points at, so an
// output/in-out parameter's current value can be rendered as a literal. A nil
// pointer (or a non-pointer) reads as nil, which scripts as NULL.
func dereference(p any) any {
	rv := reflect.ValueOf(p)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return nil
	}
	return rv.Elem().Interface()
}

// declTypeByName maps the named destination types whose T-SQL type their Go
// kind cannot give away. Checked ahead of scriptDeclType's kind switch,
// which would otherwise send every one of them to SQL_VARIANT: the sql.Null*
// family and NullUniqueIdentifier are structs, and UniqueIdentifier is a
// [16]byte array. All of them are ordinary things to point an OUTPUT
// parameter at — sql.Null* is *the* way to receive a nullable one — and all
// of them were scripted as SQL_VARIANT, which SQL Server then refused:
// "Implicit conversion from data type sql_variant to int is not allowed."
// Verified live 2026-08-06 against every entry here.
var declTypeByName = map[reflect.Type]string{
	reflect.TypeFor[time.Time]():                  "DATETIME2",
	reflect.TypeFor[sql.NullTime]():               "DATETIME2",
	reflect.TypeFor[sql.NullBool]():               "BIT",
	reflect.TypeFor[sql.NullByte]():               "TINYINT",
	reflect.TypeFor[sql.NullInt16]():              "SMALLINT",
	reflect.TypeFor[sql.NullInt32]():              "INT",
	reflect.TypeFor[sql.NullInt64]():              "BIGINT",
	reflect.TypeFor[sql.NullFloat64]():            "FLOAT",
	reflect.TypeFor[sql.NullString]():             "NVARCHAR(MAX)",
	reflect.TypeFor[mssql.UniqueIdentifier]():     "UNIQUEIDENTIFIER",
	reflect.TypeFor[mssql.NullUniqueIdentifier](): "UNIQUEIDENTIFIER",
}

// scriptDeclType names the T-SQL type to DECLARE for an output parameter
// whose value will be written back into dest. The declared type has to be
// assignment-compatible with the procedure's own parameter, so it is derived
// from what the caller intends to read the value into rather than defaulting
// to SQL_VARIANT, which SQL Server will not accept for most typed OUTPUT
// parameters.
func scriptDeclType(dest any) string {
	rv := reflect.ValueOf(dest)
	if rv.Kind() != reflect.Pointer {
		return "SQL_VARIANT"
	}
	t := rv.Type().Elem()
	if decl, ok := declTypeByName[t]; ok {
		return decl
	}
	switch t.Kind() {
	case reflect.Bool:
		return "BIT"
	case reflect.Int8, reflect.Uint8:
		return "TINYINT"
	case reflect.Int16, reflect.Uint16:
		return "SMALLINT"
	case reflect.Int32:
		return "INT"
	case reflect.Int, reflect.Int64, reflect.Uint, reflect.Uint32, reflect.Uint64:
		return "BIGINT"
	case reflect.Float32, reflect.Float64:
		return "FLOAT"
	case reflect.String:
		return "NVARCHAR(MAX)"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return "VARBINARY(MAX)"
		}
	case reflect.Struct:
		// This arm is the kind-based fallback for a struct type that
		// declTypeByName has no entry for. Its time.Time test cannot fire
		// today — the map above is consulted first and answers for time.Time
		// and every sql.Null* — and is kept as the fallback's own statement
		// of what it would do, not as a live branch. Anything else struct-
		// shaped falls through to SQL_VARIANT below.
		if t == reflect.TypeFor[time.Time]() {
			return "DATETIME2"
		}
	}
	return "SQL_VARIANT"
}
