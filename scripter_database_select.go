package gosmo

import (
	"context"
	"fmt"
	"slices"
)

// ============================================================
// Scripter — picking objects of a database script
// ============================================================

// selected reports whether the script keeps obj (ObjectScriptOptions.Select).
func (b *objectListBuild) selected(obj ScriptedObject) bool {
	return b.o.Select == nil || obj.Kind == ScriptedPrincipals || obj.Kind == ScriptedPermissions || b.o.Select(obj)
}

// selectionKey is the key obj is referred to by: the objectKey, extended to
// the kinds a table's or a schema's object needs but no dependency edge names.
func selectionKey(obj ScriptedObject) string {
	switch obj.Kind {
	case ScriptedSchema:
		return "s:" + QuoteName(obj.Name)
	case ScriptedPartitionFunction:
		return "f:" + QuoteName(obj.Name)
	case ScriptedPartitionScheme:
		return "p:" + QuoteName(obj.Name)
	case ScriptedXMLSchemaCollection:
		return objectKey('x', obj.Schema, obj.Name)
	case ScriptedType, ScriptedTableType:
		return objectKey('t', obj.Schema, obj.Name)
	case ScriptedDatabaseTrigger, ScriptedPrincipals, ScriptedPermissions:
		return ""
	}
	return objectKey('o', obj.Schema, obj.Name)
}

// applySelection takes what Select left out off the queue, and returns a
// warning for each reference to it from what stays. Unlike a missing object,
// one left out by choice does not take its dependents with it: the target
// may already hold it.
func (b *objectListBuild) applySelection() ([]string, error) {
	if b.o.Select == nil {
		return nil, nil
	}
	left := map[string]ScriptedObject{}
	kept := make([]pendingObject, 0, len(b.queue))
	for _, p := range b.queue {
		if b.selected(p.obj) {
			kept = append(kept, p)
		} else if k := selectionKey(p.obj); k != "" {
			left[k] = p.obj
		}
	}
	b.queue = kept
	if len(left) == 0 {
		return nil, nil
	}

	links, err := b.d.selectionLinks(b.ctx)
	if err != nil {
		return nil, err
	}
	parentOf := map[string]string{} // a history table or ledger view → its table
	extra := map[string][]string{}  // object → partition scheme or function
	for _, l := range links {
		if l.child {
			parentOf[l.from] = l.to
		} else {
			extra[l.from] = append(extra[l.from], l.to)
		}
	}
	for k := range left {
		delete(b.listed, k)
	}
	for child, parent := range parentOf {
		if _, ok := left[parent]; ok {
			delete(b.listed, child)
		}
	}
	// A trigger's body is no part of its needs; the edges hold it.
	triggers := map[string]bool{}
	for _, p := range kept {
		if p.obj.Kind == ScriptedTrigger {
			triggers[p.key] = true
		}
	}
	bodyRefs := map[string][]string{}
	for _, e := range b.edges {
		if triggers[e.from] {
			bodyRefs[e.from] = append(bodyRefs[e.from], e.to)
		}
	}

	var warnings []string
	schemas := map[string]int{}
	for _, p := range kept {
		seen := map[string]bool{}
		warn := func(verb string, keys []string) {
			for _, k := range keys {
				if parent, ok := parentOf[k]; ok {
					k = parent
				}
				dep, ok := left[k]
				if !ok || seen[k] {
					continue
				}
				seen[k] = true
				warnings = append(warnings, warningf("%s %s %s %s %s, which is not selected",
					p.obj.Kind, p.obj.display(), verb, dep.Kind, dep.display()))
			}
		}
		key := selectionKey(p.obj)
		warn("needs", p.needs)
		warn("needs", extra[key])
		warn("references", p.late)
		if p.obj.Kind == ScriptedTrigger {
			warn("references", bodyRefs[key])
		}
		if p.obj.Schema != "" {
			if _, ok := left["s:"+QuoteName(p.obj.Schema)]; ok {
				schemas[p.obj.Schema]++
			}
		}
	}
	names := make([]string, 0, len(schemas))
	for n := range schemas {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		warnings = append(warnings, warningf("schema %s is not selected; selected objects in it: %d", QuoteName(n), schemas[n]))
	}
	return warnings, nil
}

// selectionLink is one dependency only a selection asks about.
type selectionLink struct {
	from, to string // selectionKey
	// child marks from as created by to's CREATE TABLE.
	child bool
}

// selectionLinks reads the partition scheme each table is on, the function
// each scheme uses, and the table each history table and ledger view comes
// with.
func (d *Database) selectionLinks(ctx context.Context) ([]selectionLink, error) {
	rows, err := d.query(ctx, d.selectionLinksSelect())
	return scanRows(rows, err, fmt.Sprintf("list partitioning and history tables in %q", d.Name),
		func(scan func(...any) error) (selectionLink, error) {
			var kind, fs, fn, ts, tn string
			if err := scan(&kind, &fs, &fn, &ts, &tn); err != nil {
				return selectionLink{}, err
			}
			switch kind {
			case "p":
				return selectionLink{from: objectKey('o', fs, fn), to: "p:" + QuoteName(tn)}, nil
			case "f":
				return selectionLink{from: "p:" + QuoteName(fn), to: "f:" + QuoteName(tn)}, nil
			}
			return selectionLink{from: objectKey('o', fs, fn), to: objectKey('o', ts, tn), child: true}, nil
		})
}

func (d *Database) selectionLinksSelect() string {
	q := `
SELECT 'h', SCHEMA_NAME(h.schema_id), h.name, SCHEMA_NAME(t.schema_id), t.name
FROM   sys.tables t
JOIN   sys.objects h ON h.object_id IN (t.history_table_id, ` +
		colSince(d.serverMajorVersion(), SQLServer2022, "t.ledger_view_id", "CAST(NULL AS int)") + `)`
	if d.server.IsFabricDW() {
		return q
	}
	return q + `
UNION ALL
SELECT DISTINCT 'p', SCHEMA_NAME(o.schema_id), o.name, '', ps.name
FROM   sys.indexes i
JOIN   sys.objects o ON o.object_id = i.object_id AND o.type IN ('U', 'V')
JOIN   sys.partition_schemes ps ON ps.data_space_id = i.data_space_id
UNION ALL
SELECT 'f', '', ps.name, '', pf.name
FROM   sys.partition_schemes ps
JOIN   sys.partition_functions pf ON pf.function_id = ps.function_id`
}
