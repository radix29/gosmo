package gosmo

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/radix29/gosmo/tsql"
)

// ============================================================
// Scripter — every object of a database, in dependency order
// ============================================================

// ScriptedKind names the kind of one ScriptedObject.
type ScriptedKind string

const (
	ScriptedPrincipals          ScriptedKind = "principals" // owner, roles, users, schemas, memberships
	ScriptedSchema              ScriptedKind = "schema"
	ScriptedPartitionFunction   ScriptedKind = "partition function"
	ScriptedPartitionScheme     ScriptedKind = "partition scheme"
	ScriptedXMLSchemaCollection ScriptedKind = "xml schema collection"
	ScriptedRule                ScriptedKind = "rule"
	ScriptedDefault             ScriptedKind = "default" // a CREATE DEFAULT object, not a default constraint
	ScriptedType                ScriptedKind = "type"
	ScriptedTableType           ScriptedKind = "table type"
	ScriptedSequence            ScriptedKind = "sequence"
	ScriptedTable               ScriptedKind = "table"
	ScriptedFunction            ScriptedKind = "function"
	ScriptedView                ScriptedKind = "view"
	ScriptedProcedure           ScriptedKind = "procedure"
	ScriptedSynonym             ScriptedKind = "synonym"
	ScriptedForeignKey          ScriptedKind = "foreign key"
	ScriptedEdgeConstraint      ScriptedKind = "edge constraint"
	ScriptedTrigger             ScriptedKind = "trigger"
	ScriptedDatabaseTrigger     ScriptedKind = "database trigger"
	ScriptedPermissions         ScriptedKind = "permissions"
)

// ScriptedObject is one object's script within a database script.
type ScriptedObject struct {
	Kind   ScriptedKind
	Schema string // "" for an object that has none
	Name   string
	// Table is the table a foreign key, edge constraint or trigger belongs
	// to.
	Table string
	// SQL is the object's script, or — when the object cannot be scripted
	// (an encrypted module, a definition the login cannot see) — one comment
	// saying so; Note then carries the reason.
	SQL  string
	Note string
}

// ObjectScriptOptions selects what ScriptDatabaseObjects scripts.
type ObjectScriptOptions struct {
	// Kinds restricts the output to these kinds; nil is every kind. An
	// excluded kind still takes part in the ordering of the others.
	Kinds []ScriptedKind
	// IncludePermissions adds the database owner, roles, users, role
	// memberships and every GRANT/DENY (ScriptDatabaseSecurity's content),
	// the principals first and the permissions last. Without it the custom
	// schemas are still created, as their objects need them, but under dbo:
	// their owner may be a principal the script does not create. A user
	// mapped to a certificate or asymmetric key is a comment, as is every
	// statement naming it: the script creates no certificate or key.
	IncludePermissions bool
	// Select, when set, picks the objects among those Kinds lets through: it
	// is asked once for each, with SQL and Note empty, and false leaves the
	// object out. The principals and permissions blocks are
	// IncludePermissions' and are not asked about. A foreign key, edge
	// constraint or trigger is asked about on its own, with Table set, and
	// does not follow its table. An object left out still takes part in the
	// ordering of the others, a GRANT on it becomes a comment, and each
	// selected object that needs or names it gets a Warning.
	Select func(ScriptedObject) bool
	// Progress, when set, is called once every list has been read, with done
	// 0 and the number of ScriptedObjects the script will hold, then after
	// each one is scripted, ending at done == total. Every list is read
	// before the first object is scripted, so total does not change; the
	// objects themselves are what takes the time — at least one round trip
	// each. It is called on the caller's goroutine.
	Progress func(done, total int)
}

// DatabaseObjectScript is the result of ScriptDatabaseObjects: the objects in
// creation order and what the ordering had to decide.
type DatabaseObjectScript struct {
	Objects []ScriptedObject
	// Warnings lists a degraded dependency source first (no VIEW
	// DEFINITION on the database: "dependency order read from
	// sys.sql_dependencies …"), then each dependency cycle that was broken,
	// one reference each ("dependency cycle broken: a -> b"), and each
	// scripted procedure,
	// function or synonym naming an object the script leaves out, which SQL
	// Server resolves only when it runs ("… references …, which is not
	// scripted"), and last each table statistic whose filter the login
	// cannot see ("statistic … is not scripted"). With
	// ObjectScriptOptions.Select, each reference from a selected object to
	// one that was not follows the cycles ("… needs …, which is not
	// selected"); a database trigger's are not known. Each is comment-safe (tsql.CommentSafe; built by
	// warningf): it carries object names, which may hold a CR or LF, and
	// String writes it into a -- comment, where a line break would end the
	// comment and run the rest of the name as T-SQL.
	Warnings []string
}

// String joins the objects into one script: the database context, the
// warnings as comments, then every object's script.
func (r *DatabaseObjectScript) String() string {
	var sb strings.Builder
	for _, w := range r.Warnings {
		// Warnings are made comment-safe, but the field is exported and a
		// caller may build one; a bare CR ends a -- comment as LF does.
		fmt.Fprintf(&sb, "-- %s\n", tsql.CommentSafe(w))
	}
	for _, o := range r.Objects {
		sb.WriteString(o.SQL)
		if !strings.HasSuffix(o.SQL, "\n") {
			sb.WriteString("\n")
		}
	}
	return sb.String()
}

// ScriptDatabaseObjects scripts every user object of the database as one
// string, in an order a replay into an empty database accepts. See
// ScriptDatabaseObjectList for the order and what is left out.
func (sc *Scripter) ScriptDatabaseObjects(ctx context.Context, o ObjectScriptOptions) (string, error) {
	r, err := sc.ScriptDatabaseObjectList(ctx, o)
	if err != nil {
		return "", err
	}
	return sc.DatabaseContext() + r.String(), nil
}

// ScriptDatabaseObjectList scripts every user object of the database, one
// ScriptedObject each, in creation order:
//
//  1. schemas (with IncludePermissions, the principals around them),
//     partition functions and schemes;
//  2. XML schema collections, rules and defaults, types, table types,
//     sequences, tables (without their foreign keys), functions, views,
//     procedures and synonyms, sorted by sys.sql_expression_dependencies,
//     the types columns and parameters use and the rules and defaults bound
//     to columns and types, ties by kind, schema and name. Without VIEW
//     DEFINITION on the database that view lists nothing (or is refused),
//     so the order is read from sys.sql_dependencies instead, which misses
//     a reference to an object created after the module naming it; a
//     Warning says so;
//  3. foreign keys, then edge constraints (ALTER TABLE … ADD CONSTRAINT,
//     once every table exists: the catalog records no dependency from an
//     edge table to its node tables), DML triggers;
//  4. with IncludePermissions, the permissions;
//  5. database triggers, last, so they do not fire on the script's own DDL
//     (GRANT, DENY and REVOKE are database DDL events).
//
// A cycle among references SQL Server resolves late is broken and reported in
// Warnings; schema-bound references are never broken. An object that is
// left out — an encrypted module, or one whose definition the login cannot
// see, is listed as a comment with its Note set — is followed by a note for
// everything whose creation needs it, transitively: a foreign key or edge
// constraint naming its table, a trigger on it, a table, view, table type or
// inline function selecting from or typed by it, a type or table bound to it
// (a rule or default), and any schema-bound reference. A GRANT on it becomes
// a comment in the permissions. A procedure, multi-statement or scalar
// function or synonym naming it is still scripted (SQL Server resolves the
// name when it runs), with a Warning. The Scripter's verb must be
// ScriptCreate. Not scripted: system objects, a system-versioned or ledger
// table's history table and ledger view (its parent creates them), CLR
// assemblies, full-text and Service Broker objects, external objects,
// credentials, certificates and keys, and any dependency across databases;
// a permission on one of them is a comment in the permissions too.
func (sc *Scripter) ScriptDatabaseObjectList(ctx context.Context, o ObjectScriptOptions) (*DatabaseObjectScript, error) {
	if sc.opts.verb() != ScriptCreate {
		return nil, invalidf("gosmo: script database objects: only the CREATE verb is supported")
	}
	b := sc.newObjectListBuild(ctx, o)

	// Every list is read first and every object queued in script order, so
	// the total is known before the first object is scripted (Progress).
	if err := b.queuePrincipalsAndPartitioning(); err != nil {
		return nil, err
	}
	if err := b.collectOrderedObjects(); err != nil {
		return nil, err
	}
	statWarnings := hiddenStatisticWarnings(b.s.tables, b.scriptedTables)
	res, err := b.queueOrderedObjects()
	if err != nil {
		return nil, err
	}
	if err := b.queueTableDependents(); err != nil {
		return nil, err
	}
	if err := b.queuePermissionsAndDatabaseTriggers(); err != nil {
		return nil, err
	}

	selectWarnings, err := b.applySelection()
	if err != nil {
		return nil, err
	}
	res.Warnings = append(res.Warnings, selectWarnings...)

	var lateWarnings []string
	if res.Objects, lateWarnings, err = scriptQueue(ctx, b.queue, b.missing, o.Progress); err != nil {
		return nil, err
	}
	res.Warnings = append(res.Warnings, lateWarnings...)
	res.Warnings = append(res.Warnings, statWarnings...)
	return res, nil
}

// ListDatabaseObjects lists what ScriptDatabaseObjectList would script under
// the same options, without scripting it: one ScriptedObject each, SQL and
// Note empty. The order is by kind, then schema and name, not the script's
// dependency order. An object that will turn out to be a note (an encrypted
// module) is listed like any other. It is a fixed number of reads, whatever
// the database holds; with neither ScriptedForeignKey nor
// ScriptedEdgeConstraint in o.Kinds it does not read the tables' columns
// either. o.Progress is not called.
func (sc *Scripter) ListDatabaseObjects(ctx context.Context, o ObjectScriptOptions) ([]ScriptedObject, error) {
	b := sc.newObjectListBuild(ctx, o)
	b.listing = true
	if err := b.queuePrincipalsAndPartitioning(); err != nil {
		return nil, err
	}
	if err := b.collectOrderedObjects(); err != nil {
		return nil, err
	}
	nodes := slices.Clone(b.nodes)
	slices.SortFunc(nodes, func(x, y orderNode) int {
		return cmp.Or(cmp.Compare(x.rank, y.rank), cmp.Compare(x.schema, y.schema), cmp.Compare(x.name, y.name))
	})
	for _, n := range nodes {
		if it := b.items[n.key]; b.want(it.kind) {
			b.queue = append(b.queue, pendingObject{obj: ScriptedObject{Kind: it.kind, Schema: n.schema, Name: n.name}})
		}
	}
	if err := b.queueTableDependents(); err != nil {
		return nil, err
	}
	if err := b.queuePermissionsAndDatabaseTriggers(); err != nil {
		return nil, err
	}
	out := make([]ScriptedObject, 0, len(b.queue))
	for _, p := range b.queue {
		if b.selected(p.obj) {
			out = append(out, p.obj)
		}
	}
	return out, nil
}

// newObjectListBuild is a build with nothing read yet.
func (sc *Scripter) newObjectListBuild(ctx context.Context, o ObjectScriptOptions) *objectListBuild {
	opts := sc.opts
	opts.DeferReferences = true
	return &objectListBuild{
		ctx: ctx, o: o, d: sc.db,
		s:     &Scripter{db: sc.db, opts: opts},
		items: map[string]orderedObject{},
	}
}

// objectListBuild is one ScriptDatabaseObjectList call's state, filled by its
// stages in script order: each stage reads its lists and appends to queue.
type objectListBuild struct {
	ctx context.Context
	o   ObjectScriptOptions
	d   *Database
	// s is the call's own Scripter: the caller's options with
	// DeferReferences, and the table prefetch.
	s     *Scripter
	queue []pendingObject
	// listing is ListDatabaseObjects: nothing queued will be scripted.
	listing bool

	// sec is the database's principals and permissions, read only with
	// IncludePermissions.
	sec *databaseSecurity

	// items and nodes are the dependency-ordered objects of stage 2, by
	// objectKey and in reading order.
	items map[string]orderedObject
	nodes []orderNode
	// byParent is the objects a parent table's CREATE creates (a history
	// table, a ledger view), true where the parent is a dropped ledger table.
	byParent       map[string]bool
	scriptedTables []*Table

	// missing is every object the script leaves out, by objectKey: the
	// dropped ledger objects nothing creates, then whatever scriptQueue notes.
	missing map[string]bool
	// listed is every object the script lists and what their CREATE TABLEs
	// create, by objectKey, less what Select left out.
	listed map[string]bool
	// edges is stage 2's dependencies.
	edges []orderEdge
}

// orderedObject is one dependency-ordered object of stage 2.
type orderedObject struct {
	node orderNode
	kind ScriptedKind
	gen  func() (string, error)
	// late marks an object whose CREATE does not resolve the objects
	// its body names (deferred name resolution): a procedure, a
	// multi-statement or scalar function, a synonym.
	late bool
}

func (b *objectListBuild) want(k ScriptedKind) bool {
	return b.o.Kinds == nil || slices.Contains(b.o.Kinds, k)
}

func (b *objectListBuild) queue1(obj ScriptedObject, gen func() (string, error)) {
	b.queue = append(b.queue, pendingObject{obj: obj, gen: gen})
}

func sqlOf(sql string) func() (string, error) { return func() (string, error) { return sql, nil } }

// queuePrincipalsAndPartitioning is stage 1: principals and schemas,
// partitioning.
func (b *objectListBuild) queuePrincipalsAndPartitioning() error {
	ctx, d, s := b.ctx, b.d, b.s
	if b.o.IncludePermissions && (b.want(ScriptedPrincipals) || b.want(ScriptedPermissions)) {
		var err error
		if b.sec, err = s.readDatabaseSecurity(ctx); err != nil {
			return err
		}
		if b.want(ScriptedPrincipals) {
			if err := hiddenSecurityOwnersRefusal(b.sec); err != nil {
				return err
			}
		}
		// A scope, though its maps are filled only at stage 4: the principals
		// block reads none of them, only that this is a whole-database script
		// (a certificate-mapped user is left out).
		head, _ := buildDatabaseSecurityParts(d.Name, b.sec, &grantScope{})
		if b.want(ScriptedPrincipals) {
			b.queue1(ScriptedObject{Kind: ScriptedPrincipals, Name: d.Name}, sqlOf(head))
		}
	}
	// The principals block creates the schemas with their owners; without it
	// (no IncludePermissions, or ScriptedPrincipals excluded by Kinds) they
	// are created bare, under dbo.
	if (b.sec == nil || !b.want(ScriptedPrincipals)) && b.want(ScriptedSchema) {
		schemas, err := d.Schemas(ctx)
		if err != nil {
			return err
		}
		for _, sch := range schemas {
			if sch.ID <= 4 || sch.ID >= 16384 {
				continue
			}
			c := *sch
			c.Owner = "dbo"
			opts := s.opts
			opts.IncludeIfNotExists = true
			b.queue1(ScriptedObject{Kind: ScriptedSchema, Name: sch.Name}, sqlOf(buildSchemaScript(&c, opts)))
		}
	}
	// Fabric has no partition functions or schemes; even an empty listing
	// fails because its boundary query uses SQL_VARIANT_PROPERTY.
	if b.want(ScriptedPartitionFunction) && !d.server.IsFabricDW() {
		pfs, err := d.PartitionFunctions(ctx)
		if err != nil {
			return err
		}
		for _, pf := range pfs {
			b.queue1(ScriptedObject{Kind: ScriptedPartitionFunction, Name: pf.Name},
				func() (string, error) { return s.ScriptPartitionFunction(ctx, pf.Name) })
		}
	}
	if b.want(ScriptedPartitionScheme) && !d.server.IsFabricDW() {
		pss, err := d.PartitionSchemes(ctx)
		if err != nil {
			return err
		}
		for _, ps := range pss {
			b.queue1(ScriptedObject{Kind: ScriptedPartitionScheme, Name: ps.Name},
				func() (string, error) { return s.ScriptPartitionScheme(ctx, ps.Name) })
		}
	}
	return nil
}

func (b *objectListBuild) put(prefix byte, rank int, kind ScriptedKind, schema, name string, gen func() (string, error)) {
	n := orderNode{key: objectKey(prefix, schema, name), rank: rank, schema: schema, name: name}
	b.nodes = append(b.nodes, n)
	late := kind == ScriptedProcedure || kind == ScriptedSynonym
	b.items[n.key] = orderedObject{n, kind, gen, late}
}

// collectOrderedObjects reads stage 2's objects into items and nodes, and
// prefetches the tables among them.
func (b *objectListBuild) collectOrderedObjects() error {
	ctx, d, s := b.ctx, b.d, b.s
	xmls, err := d.XMLSchemaCollections(ctx)
	if err != nil {
		return err
	}
	for _, x := range xmls {
		b.put('x', 0, ScriptedXMLSchemaCollection, x.Schema, x.Name, func() (string, error) { return s.ScriptXMLSchemaCollection(ctx, x.Schema, x.Name) })
	}
	rules, err := d.Rules(ctx)
	if err != nil {
		return err
	}
	for _, r := range rules {
		b.put('o', 0, ScriptedRule, r.Schema, r.Name, func() (string, error) { return s.ScriptRule(ctx, r.Schema, r.Name) })
	}
	defaults, err := d.Defaults(ctx)
	if err != nil {
		return err
	}
	for _, df := range defaults {
		b.put('o', 0, ScriptedDefault, df.Schema, df.Name, func() (string, error) { return s.ScriptDefault(ctx, df.Schema, df.Name) })
	}
	types, err := d.UserDefinedDataTypes(ctx)
	if err != nil {
		return err
	}
	for _, t := range types {
		b.put('t', 1, ScriptedType, t.Schema, t.Name, func() (string, error) { return s.ScriptUserDefinedDataType(ctx, t.Schema, t.Name) })
	}
	ttypes, err := d.UserDefinedTableTypes(ctx)
	if err != nil {
		return err
	}
	for _, t := range ttypes {
		b.put('t', 2, ScriptedTableType, t.Schema, t.Name, func() (string, error) { return s.ScriptUserDefinedTableType(ctx, t.Schema, t.Name) })
	}
	seqs, err := d.Sequences(ctx)
	if err != nil {
		return err
	}
	for _, q := range seqs {
		b.put('o', 3, ScriptedSequence, q.Schema, q.Name, func() (string, error) { return s.ScriptSequence(ctx, q.Schema, q.Name) })
	}
	if b.byParent, err = d.createdByParent(ctx); err != nil {
		return err
	}
	tables, err := d.Tables(ctx, TableQuery{})
	if err != nil {
		return err
	}
	for _, t := range tables {
		if _, ok := b.byParent[objectKey('o', t.Schema, t.Name)]; ok {
			continue
		}
		b.scriptedTables = append(b.scriptedTables, t)
		b.put('o', 4, ScriptedTable, t.Schema, t.Name, func() (string, error) { return s.scriptTable(ctx, t) })
	}
	if b.listing && !b.want(ScriptedForeignKey) && !b.want(ScriptedEdgeConstraint) {
		// Nothing reads the prefetch.
	} else if s.tables, err = d.prefetchTables(ctx, b.scriptedTables, s.opts.Statistics && s.opts.verb() != ScriptDrop,
		s.wantsExtendedProperties()); err != nil {
		return err
	}
	funcs, err := d.UserDefinedFunctions(ctx, ObjectFilter{})
	if err != nil {
		return err
	}
	for _, f := range funcs {
		b.put('o', 5, ScriptedFunction, f.Schema, f.Name, func() (string, error) { return s.ScriptFunction(ctx, f.Schema, f.Name) })
		if f.FuncType != FunctionTypeInlineTable {
			// An inline function's SELECT is compiled by its CREATE, like
			// a view's; the other forms' bodies resolve when they run.
			k := objectKey('o', f.Schema, f.Name)
			it := b.items[k]
			it.late = true
			b.items[k] = it
		}
	}
	views, err := d.Views(ctx, ObjectFilter{})
	if err != nil {
		return err
	}
	for _, v := range views {
		gen := func() (string, error) { return s.ScriptView(ctx, v.Schema, v.Name) }
		switch dropped, ok := b.byParent[objectKey('o', v.Schema, v.Name)]; {
		case ok && dropped:
			// Its dropped ledger table gets a refusal note; a CREATE VIEW
			// would select from a table the replay never creates.
			gen = func() (string, error) {
				return "", unsupportedf("gosmo: script view %s: a dropped ledger view cannot be scripted", qualifiedName(v.Schema, v.Name))
			}
		case ok:
			continue
		}
		b.put('o', 6, ScriptedView, v.Schema, v.Name, gen)
	}
	procs, err := d.StoredProcedures(ctx, ObjectFilter{})
	if err != nil {
		return err
	}
	for _, p := range procs {
		b.put('o', 7, ScriptedProcedure, p.Schema, p.Name, func() (string, error) { return s.ScriptStoredProcedure(ctx, p.Schema, p.Name) })
	}
	syns, err := d.Synonyms(ctx)
	if err != nil {
		return err
	}
	for _, y := range syns {
		b.put('o', 8, ScriptedSynonym, y.Schema, y.Name, func() (string, error) { return s.ScriptSynonym(ctx, y.Schema, y.Name) })
	}
	return nil
}

// queueOrderedObjects is the rest of stage 2: read the dependency edges, sort
// items by them, and queue each with what its creation needs. The result
// carries the ordering's warnings.
func (b *objectListBuild) queueOrderedObjects() (*DatabaseObjectScript, error) {
	d := b.d
	edges, sourceWarning, err := readOrderEdges(b.ctx,
		func(ctx context.Context) (bool, error) { return d.HasPermission(ctx, "VIEW DEFINITION") },
		func(ctx context.Context) ([]orderEdge, error) {
			return d.dependencyOrderEdges(ctx, expressionDependencyRefs)
		},
		func(ctx context.Context) ([]orderEdge, error) {
			return d.dependencyOrderEdges(ctx, legacyDependencyRefs)
		})
	if err != nil {
		return nil, err
	}
	b.edges = edges
	order, warnings, err := orderObjects(b.nodes, edges)
	if err != nil {
		return nil, err
	}
	res := &DatabaseObjectScript{Warnings: warnings}
	if sourceWarning != "" {
		res.Warnings = append([]string{sourceWarning}, warnings...)
	}
	// Every reference a CREATE resolves is a need: a schema-bound one, any
	// from a table, view, table type or inline function, and any to a type
	// or XML schema collection (a parameter's type is resolved too). A late
	// object's other references are only warned about.
	needs, lateRefs := map[string][]string{}, map[string][]string{}
	for _, e := range edges {
		it, ok := b.items[e.from]
		if !ok || e.from == e.to {
			continue
		}
		if e.bound || !it.late || e.to[0] != 'o' {
			needs[e.from] = append(needs[e.from], e.to)
		} else {
			lateRefs[e.from] = append(lateRefs[e.from], e.to)
		}
	}
	for _, n := range order {
		it := b.items[n.key]
		if b.want(it.kind) {
			b.queue = append(b.queue, pendingObject{obj: ScriptedObject{Kind: it.kind, Schema: n.schema, Name: n.name},
				gen: it.gen, key: n.key, needs: needs[n.key], late: lateRefs[n.key]})
		}
	}
	return res, nil
}

// queueTableDependents is stage 3: what needs every table — foreign keys,
// edge constraints, then DML triggers. The keys and edge constraints come
// from the table prefetch: a ScriptForeignKey each re-read the table and its
// keys, 1 + 2×keys round trips per table.
func (b *objectListBuild) queueTableDependents() error {
	ctx, s := b.ctx, b.s
	if b.want(ScriptedForeignKey) {
		for _, t := range b.scriptedTables {
			fks, err := s.tableForeignKeys(ctx, t)
			if err != nil {
				return err
			}
			for _, fk := range fks {
				b.queue = append(b.queue, pendingObject{
					obj:   ScriptedObject{Kind: ScriptedForeignKey, Schema: t.Schema, Name: fk.Name, Table: t.Name},
					gen:   func() (string, error) { return s.scriptTableForeignKey(ctx, t, fk) },
					key:   objectKey('o', t.Schema, fk.Name),
					needs: []string{objectKey('o', t.Schema, t.Name), objectKey('o', fk.ReferencedSchema, fk.ReferencedTable)},
				})
			}
		}
	}
	if b.want(ScriptedEdgeConstraint) {
		for _, t := range b.scriptedTables {
			if !t.IsEdge {
				continue
			}
			ecs, err := s.tableEdgeConstraints(ctx, t)
			if err != nil {
				return err
			}
			for _, ec := range ecs {
				ecNeeds := []string{objectKey('o', t.Schema, t.Name)}
				for _, c := range ec.Clauses {
					ecNeeds = append(ecNeeds, objectKey('o', c.FromSchema, c.FromTable), objectKey('o', c.ToSchema, c.ToTable))
				}
				b.queue = append(b.queue, pendingObject{
					obj: ScriptedObject{Kind: ScriptedEdgeConstraint, Schema: t.Schema, Name: ec.Name, Table: t.Name},
					// No extended properties: an edge constraint cannot
					// carry one (see withTableExtendedProperties).
					gen:   sqlOf(scriptEdgeConstraint(ec, qualifiedName(t.Schema, t.Name), s.opts)),
					key:   objectKey('o', t.Schema, ec.Name),
					needs: ecNeeds,
				})
			}
		}
	}
	if b.want(ScriptedTrigger) {
		trs, err := b.d.Triggers(ctx)
		if err != nil {
			return err
		}
		for _, tr := range trs {
			b.queue = append(b.queue, pendingObject{
				obj:   ScriptedObject{Kind: ScriptedTrigger, Schema: tr.Schema, Name: tr.Name, Table: tr.TableName},
				gen:   func() (string, error) { return s.ScriptTrigger(ctx, tr.Schema, tr.Name) },
				key:   objectKey('o', tr.Schema, tr.Name),
				needs: []string{objectKey('o', tr.Schema, tr.TableName)},
			})
		}
	}
	return nil
}

// queuePermissionsAndDatabaseTriggers is stages 4 and 5, and sets missing.
func (b *objectListBuild) queuePermissionsAndDatabaseTriggers() error {
	ctx, d, s := b.ctx, b.d, b.s
	missing, listed := map[string]bool{}, make(map[string]bool, len(b.items)+len(b.byParent))
	for k, dropped := range b.byParent {
		listed[k] = true
		if dropped {
			missing[k] = true
		}
	}
	for k := range b.items {
		listed[k] = true
	}
	b.missing, b.listed = missing, listed

	// 4. permissions, built at their turn: a GRANT on a securable the script
	// does not create would fail the replay (Msg 15151), so it becomes a
	// comment.
	if sec := b.sec; sec != nil && b.want(ScriptedPermissions) {
		b.queue1(ScriptedObject{Kind: ScriptedPermissions, Name: d.Name}, func() (string, error) {
			_, tail := buildDatabaseSecurityParts(d.Name, sec, &grantScope{listed: listed, missing: missing})
			return tail, nil
		})
	}

	// 5. database triggers, last: GRANT, DENY and REVOKE are database DDL
	// events, so a trigger created before the permissions would fire on each
	// of them in the replay (a "no DDL" ROLLBACK guard aborts the first, Msg
	// 3609; an audit trigger logs them as if someone had run them).
	if b.want(ScriptedDatabaseTrigger) {
		trs, err := d.DatabaseTriggers(ctx)
		if err != nil {
			return err
		}
		for _, tr := range trs {
			b.queue1(ScriptedObject{Kind: ScriptedDatabaseTrigger, Name: tr.Name},
				func() (string, error) { return s.ScriptDatabaseTrigger(ctx, tr.Name) })
		}
	}
	return nil
}

// hiddenStatisticWarnings is a Warning for each prefetched statistic whose
// filter the login cannot see, which the table's script leaves as a comment
// (scriptTableStatistic). A view's are not checked: a login without VIEW
// DEFINITION on a view cannot script the view at all.
func hiddenStatisticWarnings(pre *tablePrefetch, tables []*Table) []string {
	if pre == nil {
		return nil
	}
	var out []string
	for _, t := range tables {
		for _, st := range pre.stats[t.ObjectID] {
			if st.st.HasFilter && st.st.FilterDef == "" {
				out = append(out, warningf("statistic %s on %s is not scripted: its filter is not visible to the login",
					QuoteName(st.st.Name), qualifiedName(t.Schema, t.Name)))
			}
		}
	}
	return out
}

// pendingObject is one object of a database script, queued with the call
// that scripts it.
type pendingObject struct {
	obj ScriptedObject
	gen func() (string, error)
	// key is the objectKey of what obj creates, "" when nothing can need it.
	key string
	// needs is the objectKeys obj cannot be created without; late is those
	// it names but SQL Server resolves only when it runs.
	needs, late []string
}

// scriptQueue scripts each queued object in order, reporting to progress (if
// set) first with 0 and then after each object. An object that cannot be
// scripted (ErrUnsupported: an encrypted module, a definition the login
// cannot see) becomes a comment with its Note set, rather than failing the
// whole database; any other error, and a done ctx, ends the script.
//
// missing (nil for none) holds the objectKeys of what the script leaves out.
// scriptQueue adds each noted object's key, and an object needing a missing
// one is noted without being scripted, its key added in turn: the queue is
// in dependency order, so one pass carries the cascade. A scripted object
// with a late reference to a missing one returns a warning.
func scriptQueue(ctx context.Context, queue []pendingObject, missing map[string]bool, progress func(done, total int)) ([]ScriptedObject, []string, error) {
	if progress == nil {
		progress = func(int, int) {}
	}
	if missing == nil {
		missing = map[string]bool{}
	}
	out := make([]ScriptedObject, 0, len(queue))
	var warnings []string
	progress(0, len(queue))
	for _, p := range queue {
		if err := ctx.Err(); err != nil {
			return nil, nil, fmt.Errorf("gosmo: script database objects: %w", err)
		}
		obj := p.obj
		var sql string
		var err error
		if i := slices.IndexFunc(p.needs, func(k string) bool { return missing[k] }); i >= 0 {
			err = unsupportedf("gosmo: script %s %s: needs %s, which is not scripted", obj.Kind, obj.display(), p.needs[i][2:])
		} else {
			sql, err = p.gen()
		}
		if err != nil {
			if !errors.Is(err, ErrUnsupported) {
				return nil, nil, err
			}
			obj.Note = err.Error()
			sql = "-- not scripted: " + tsql.CommentSafe(err.Error()) + "\n"
			if p.key != "" {
				missing[p.key] = true
			}
		} else {
			for _, k := range p.late {
				if missing[k] {
					warnings = append(warnings, warningf("%s %s references %s, which is not scripted", obj.Kind, obj.display(), k[2:]))
				}
			}
		}
		obj.SQL = sql
		out = append(out, obj)
		progress(len(out), len(queue))
	}
	return out, warnings, nil
}

// warningf formats one DatabaseObjectScript warning, comment-safe: the
// names in it are user data, and String writes it into a -- comment.
func warningf(format string, args ...any) string {
	return tsql.CommentSafe(fmt.Sprintf(format, args...))
}

// display is o's name as a script shows it: schema-qualified where it has a
// schema, and for a foreign key, edge constraint or trigger with its table.
func (o ScriptedObject) display() string {
	if o.Schema == "" {
		return QuoteName(o.Name)
	}
	n := qualifiedName(o.Schema, o.Name)
	if o.Table != "" {
		n += " on " + qualifiedName(o.Schema, o.Table)
	}
	return n
}

// objectKey identifies a node: prefix o for sys.objects, t for a type, x for
// an XML schema collection. The parts are bracket-quoted so the key is
// injective: joined bare, [a.b].[c] and [a].[b.c] both gave "o:a.b.c", and the
// script created one twice and the other never.
func objectKey(prefix byte, schema, name string) string {
	return string(prefix) + ":" + qualifiedName(schema, name)
}

// createdByParent is what another table's CREATE TABLE creates, by objectKey:
// a system-versioned table's history table (temporal_type 1), an updatable
// ledger table's history table (ledger_type 1 — its temporal_type is 0) and a
// ledger table's ledger view. Scripted on their own, the history table was a
// "not scripted" note and the ledger view a CREATE VIEW the replay refused
// (Msg 2714: its table had already created it). The value is true for a
// dropped ledger table's ledger view and history table: nothing creates them
// (the view is noted, not skipped), so nothing in the script may need them.
func (d *Database) createdByParent(ctx context.Context) (map[string]bool, error) {
	rows, err := d.query(ctx, d.createdByParentSelect())
	type row struct {
		key     string
		dropped bool
	}
	list, err := scanRows(rows, err, fmt.Sprintf("list history tables and ledger views in %q", d.Name), func(scan func(...any) error) (row, error) {
		var s, n string
		var dropped bool
		err := scan(&s, &n, &dropped)
		return row{objectKey('o', s, n), dropped}, err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(list))
	for _, r := range list {
		out[r.key] = r.dropped
	}
	return out, nil
}

// createdByParentSelect is createdByParent's query. Ledger tables, and the
// three columns naming them, are SQL Server 2022's.
func (d *Database) createdByParentSelect() string {
	major := d.serverMajorVersion()
	return `
SELECT SCHEMA_NAME(t.schema_id), t.name,
       CAST(CASE WHEN EXISTS (SELECT 1 FROM sys.tables p
                              WHERE p.history_table_id = t.object_id AND ` + bitSince(major, SQLServer2022, "p.is_dropped_ledger_table") + ` = 1)
                 THEN 1 ELSE 0 END AS bit)
FROM   sys.tables t
WHERE  t.temporal_type = 1 OR ` + colSince(major, SQLServer2022, "t.ledger_type", "CAST(0 AS tinyint)") + ` = 1
UNION ALL
SELECT SCHEMA_NAME(v.schema_id), v.name, ` + bitSince(major, SQLServer2022, "v.is_dropped_ledger_view") + `
FROM   sys.views v
WHERE  v.object_id IN (SELECT ` + colSince(major, SQLServer2022, "t.ledger_view_id", "CAST(NULL AS int)") + ` FROM sys.tables t)`
}

// legacyDependencyWarning is the Warning a script whose order came from
// sys.sql_dependencies carries.
const legacyDependencyWarning = "dependency order read from sys.sql_dependencies (no VIEW DEFINITION on the database): " +
	"a reference to an object created after the module naming it is not seen"

// readOrderEdges picks the source of the dependency order. Without VIEW
// DEFINITION on the database, sys.sql_expression_dependencies returns no rows
// and no error (db_datareader with VIEW DEFINITION on a schema), and without
// SELECT on it, which public lacks, it is refused with Msg 229 (VIEW
// DEFINITION alone). Either way the same login reads sys.sql_dependencies,
// the deprecated view SQL Server still maintains (13 through 17), and the
// result says so in a warning rather than ordering by name in silence.
func readOrderEdges(ctx context.Context, viewDefinition func(context.Context) (bool, error),
	expression, legacy func(context.Context) ([]orderEdge, error)) ([]orderEdge, string, error) {
	held, err := viewDefinition(ctx)
	if err != nil {
		return nil, "", err
	}
	if held {
		edges, err := expression(ctx)
		if err == nil || !IsPermissionDenied(err) {
			return edges, "", err
		}
	}
	edges, err := legacy(ctx)
	if err != nil {
		return nil, "", err
	}
	return edges, legacyDependencyWarning, nil
}

// expressionDependencyRefs is dependencyOrderEdges's object, type and XML
// schema collection references from sys.sql_expression_dependencies.
const expressionDependencyRefs = `
    SELECT sed.referencing_id AS rid, 'o' AS k, SCHEMA_NAME(o.schema_id) AS s, o.name AS n,
           CAST(sed.is_schema_bound_reference AS int) AS b
    FROM   sys.sql_expression_dependencies sed
    JOIN   sys.objects o ON o.object_id = sed.referenced_id
    WHERE  sed.referenced_class = 1 AND sed.referenced_database_name IS NULL AND o.is_ms_shipped = 0
    UNION ALL
    SELECT sed.referencing_id, 't', SCHEMA_NAME(t.schema_id), t.name, CAST(sed.is_schema_bound_reference AS int)
    FROM   sys.sql_expression_dependencies sed
    JOIN   sys.types t ON t.user_type_id = sed.referenced_id
    WHERE  sed.referenced_class = 6 AND t.is_user_defined = 1
    UNION ALL
    SELECT sed.referencing_id, 'x', SCHEMA_NAME(c.schema_id), c.name, CAST(sed.is_schema_bound_reference AS int)
    FROM   sys.sql_expression_dependencies sed
    JOIN   sys.xml_schema_collections c ON c.xml_collection_id = sed.referenced_id
    WHERE  sed.referenced_class = 10 AND c.schema_id <> 4`

// legacyDependencyRefs is the same from sys.sql_dependencies, one row per
// referenced column. Its classes, checked on 13 and 17 (2026-11-07): 0 an
// object reference, 1 a schema-bound one, 3 an XML schema collection
// (schema-bound, a typed xml parameter's included). It records no alias type
// at all, which the columns and parameters branches cover, and nothing for a
// synonym or for a name that did not exist when the module was created.
const legacyDependencyRefs = `
    SELECT DISTINCT d.object_id AS rid, 'o' AS k, SCHEMA_NAME(o.schema_id) AS s, o.name AS n,
           CAST(d.class AS int) AS b
    FROM   sys.sql_dependencies d
    JOIN   sys.objects o ON o.object_id = d.referenced_major_id
    WHERE  d.class IN (0, 1) AND o.is_ms_shipped = 0
    UNION ALL
    SELECT DISTINCT d.object_id, 'x', SCHEMA_NAME(c.schema_id), c.name, 1
    FROM   sys.sql_dependencies d
    JOIN   sys.xml_schema_collections c ON c.xml_collection_id = d.referenced_major_id
    WHERE  d.class = 3 AND c.schema_id <> 4`

// dependencyOrderEdges reads every reference one object's creation needs from
// another, within the database: refs, the catalog's dependencies
// (expressionDependencyRefs or legacyDependencyRefs; a default or check
// constraint counts for its table), the types and XML schema collections
// columns and parameters use, and the rule or default (sp_bindrule,
// sp_bindefault) bound to a table's column or to an alias type. A binding is
// bound: the type's or table's script calls sp_bind*, which fails without the
// rule or default. A column inheriting its type's binding repeats the edge.
func (d *Database) dependencyOrderEdges(ctx context.Context, refs string) ([]orderEdge, error) {
	q := `
SELECT 'o', SCHEMA_NAME(ro.schema_id), ro.name, x.k, x.s, x.n, x.b
FROM (` + refs + `
    UNION ALL
    SELECT col.object_id, 't', SCHEMA_NAME(t.schema_id), t.name, 0
    FROM   sys.columns col
    JOIN   sys.types t ON t.user_type_id = col.user_type_id
    WHERE  t.is_user_defined = 1 AND t.is_table_type = 0
    UNION ALL
    SELECT col.object_id, 'x', SCHEMA_NAME(c.schema_id), c.name, 0
    FROM   sys.columns col
    JOIN   sys.xml_schema_collections c ON c.xml_collection_id = col.xml_collection_id
    WHERE  c.schema_id <> 4
    UNION ALL
    SELECT p.object_id, 't', SCHEMA_NAME(t.schema_id), t.name, 0
    FROM   sys.parameters p
    JOIN   sys.types t ON t.user_type_id = p.user_type_id
    WHERE  t.is_user_defined = 1
    UNION ALL
    SELECT col.object_id, 'o', SCHEMA_NAME(r.schema_id), r.name, 1
    FROM   sys.columns col
    JOIN   sys.objects r ON r.object_id IN (col.rule_object_id, col.default_object_id)
    WHERE  r.type IN ('R', 'D') AND r.parent_object_id = 0
) x
JOIN sys.objects o2 ON o2.object_id = x.rid
JOIN sys.objects ro ON ro.object_id = CASE WHEN o2.type IN ('D', 'C') THEN o2.parent_object_id ELSE o2.object_id END
WHERE ro.is_ms_shipped = 0
UNION ALL
SELECT 't', SCHEMA_NAME(tt.schema_id), tt.name, x.k, x.s, x.n, 0
FROM   sys.table_types tt
JOIN   sys.columns col ON col.object_id = tt.type_table_object_id
CROSS APPLY (
    SELECT 't' AS k, SCHEMA_NAME(t.schema_id) AS s, t.name AS n
    FROM   sys.types t WHERE t.user_type_id = col.user_type_id AND t.is_user_defined = 1 AND t.is_table_type = 0
    UNION ALL
    SELECT 'x', SCHEMA_NAME(c.schema_id), c.name
    FROM   sys.xml_schema_collections c WHERE c.xml_collection_id = col.xml_collection_id AND c.schema_id <> 4
) x
UNION ALL
SELECT 't', SCHEMA_NAME(t.schema_id), t.name, 'o', SCHEMA_NAME(r.schema_id), r.name, 1
FROM   sys.types t
JOIN   sys.objects r ON r.object_id IN (t.rule_object_id, t.default_object_id)
WHERE  t.is_user_defined = 1 AND r.type IN ('R', 'D') AND r.parent_object_id = 0`
	rows, err := d.query(ctx, q)
	return scanRows(rows, err, fmt.Sprintf("list dependencies in %q", d.Name), func(scan func(...any) error) (orderEdge, error) {
		var fk, tk, fs, fn, ts, tn string
		var bound int
		if err := scan(&fk, &fs, &fn, &tk, &ts, &tn, &bound); err != nil {
			return orderEdge{}, err
		}
		return orderEdge{from: objectKey(fk[0], fs, fn), to: objectKey(tk[0], ts, tn), bound: bound != 0}, nil
	})
}
