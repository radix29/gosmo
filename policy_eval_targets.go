package gosmo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// policy_eval_targets.go lists the targets of a policy's target sets and reads
// the properties its condition tests, for policy_evaluate.go.

// policyNameProps are the properties of the Multipart Name facet; see
// policyNamedObjects.
var policyNameProps = map[string]policyProp{"Name": {}, "Schema": {}}

// policyNamedObject says how to list a kind of object the Multipart Name facet
// applies to. o is the object's row.
type policyNamedObject struct {
	from, where string
	id          string
	system      string // the IsSystemObject expression, empty where there is none
}

const policyShippedObject = "CASE WHEN o.is_ms_shipped = 1 OR EXISTS (SELECT 1 FROM sys.extended_properties ep WHERE ep.class = 1" +
	" AND ep.major_id = o.object_id AND ep.minor_id = 0 AND ep.name = N'microsoft_database_tools_support') THEN 1 ELSE 0 END"

var policyNamedObjects = map[string]policyNamedObject{
	"Table":               {"sys.tables", "1 = 1", "o.object_id", policyShippedObject},
	"View":                {"sys.all_views", "o.type = 'V'", "o.object_id", policyShippedObject},
	"StoredProcedure":     {"sys.all_objects", "o.type IN ('P', 'RF', 'PC')", "o.object_id", policyShippedObject},
	"UserDefinedFunction": {"sys.all_objects", "o.type IN ('TF', 'FN', 'IF', 'FS', 'FT')", "o.object_id", policyShippedObject},
	"Sequence":            {"sys.sequences", "1 = 1", "o.object_id", ""},
	"Synonym":             {"sys.synonyms", "1 = 1", "o.object_id", ""},
	"UserDefinedType":     {"sys.assembly_types", "o.is_user_defined = 1", "o.user_type_id", ""},
	"XmlSchemaCollection": {"sys.xml_schema_collections", "o.schema_id <> 4", "o.xml_collection_id", ""},
}

// props are the properties a condition on the object's own level can restrict
// it by.
func (n policyNamedObject) props() map[string]policyProp {
	m := map[string]policyProp{"Name": {expr: "o.name"}, "Schema": {expr: "SCHEMA_NAME(o.schema_id)"}, "ID": {expr: n.id}}
	if n.system != "" {
		m["IsSystemObject"] = policyProp{expr: n.system}
	}
	return m
}

// ============================================================
// Restricting the targets
// ============================================================

// policyFilter writes a level's condition as a predicate, which is how the
// library applies it: the server compares, by its own rules. One difference is
// deliberate: for a bare True() the library sends a query the server refuses,
// drops the error and evaluates no target.
func (ev *policyEvaluator) policyFilter(object string, props map[string]policyProp, e PolicyExpr) (string, error) {
	info, ok := PolicyFacetInfoByName(object)
	if !ok {
		return "", unsupportedf("the facet %s is not supported", object)
	}
	if err := checkPolicyProps(object, props, e); err != nil {
		return "", err
	}
	var write func(PolicyExpr) (string, error)
	// predicate writes what stands where T-SQL takes a predicate and no value:
	// a Boolean that is not a comparison, a bare True(), becomes one.
	predicate := func(e PolicyExpr) (string, error) {
		for g, ok := e.(*PolicyGroup); ok; g, ok = e.(*PolicyGroup) {
			e = g.Expr
		}
		s, err := write(e)
		if _, ok := e.(*PolicyOperator); err != nil || ok || e.Class() != policyClassBool {
			return s, err
		}
		return "(" + s + " = CAST(1 AS bit))", nil
	}
	write = func(e PolicyExpr) (string, error) {
		switch e := e.(type) {
		case *PolicyGroup:
			return write(e.Expr)
		case *PolicyOperator:
			op := e.Op
			switch op {
			case "IN", "NOT IN":
				return "", unsupportedf("%s cannot restrict targets", op)
			case "!=":
				op = "<>"
			}
			side := write
			if e.joins() {
				side = predicate
			}
			left, err := side(e.Left)
			if err != nil {
				return "", err
			}
			right, err := side(e.Right)
			return "(" + left + " " + op + " " + right + ")", err
		case *PolicyAttribute:
			prop := props[e.Name]
			if err := ev.checkVersion(e.Name, prop); err != nil {
				return "", err
			}
			if prop.inside {
				return "", unsupportedf("the property %s cannot restrict targets", e.Name)
			}
			p, _ := info.Property(e.Name)
			if p.Type.Class == policyClassString {
				return "(" + prop.expr + ")", nil // with its own collation
			}
			return policySelect(prop.expr, p.Type), nil
		case *PolicyConstant:
			v, err := policyConstantValue(e)
			if err != nil {
				return "", err
			}
			return policyLiteral(v)
		case *PolicyFunction:
			switch e.Name {
			case "True":
				return "CAST(1 AS bit)", nil
			case "False":
				return "CAST(0 AS bit)", nil
			case "Enum":
				v, err := (&policyEvalContext{}).call(e)
				if err != nil {
					return "", err
				}
				return policyLiteral(v)
			}
		}
		return "", unsupportedf("%s cannot restrict targets", e.Text())
	}
	return predicate(e)
}

func policyLiteral(v any) (string, error) {
	switch v := v.(type) {
	case string:
		return QuoteLiteral(v), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case policyEnum:
		return strconv.FormatInt(v.value, 10), nil
	case float64:
		return strconv.FormatFloat(v, 'E', -1, 64), nil
	}
	return "", unsupportedf("%s cannot restrict targets", policyDisplay(v))
}

// policyRestricted reports what a level's condition says of its own accord:
// that it picks system objects or not, databases by access, or how many times
// it names one object. Without those the library adds its own restriction.
func policyRestricted(e PolicyExpr) (system, access bool, named int) {
	InspectPolicyExpr(e, func(e PolicyExpr) bool {
		switch e := e.(type) {
		case *PolicyAttribute: // compared or alone
			system = system || e.Name == "IsSystemObject"
			access = access || e.Name == "IsAccessible"
		case *PolicyOperator:
			if e.Op != "=" {
				break
			}
			for _, side := range []PolicyExpr{e.Left, e.Right} {
				if a, ok := side.(*PolicyAttribute); ok && (a.Name == "Name" || a.Name == "ID") {
					named++
				}
			}
		}
		return true
	})
	return system, access, named
}

// levelExpr is the expression that restricts a level, nil for "every".
func (ev *policyEvaluator) levelExpr(l *PolicyTargetSetLevel) (PolicyExpr, error) {
	if l.ConditionID == 0 {
		return nil, nil
	}
	c, err := ev.condition(l.ConditionID)
	if err != nil {
		return nil, err
	}
	// The options facets have properties of the class only.
	if c.Facet != l.Name && c.Facet != "I"+l.Name+"Options" {
		return nil, unsupportedf("the condition %s cannot restrict %s", c.Name, l.Name)
	}
	return c.expr, nil
}

// databaseFilter is the WHERE of the databases a target set covers, "" and
// false when there are none. isTarget tells a policy on databases from one on
// what is in them: only the first leaves the system databases out.
func (ev *policyEvaluator) databaseFilter(l *PolicyTargetSetLevel, isTarget bool) (string, bool, error) {
	e, err := ev.levelExpr(l)
	if err != nil {
		return "", false, err
	}
	var where []string
	var system, access bool
	var named int
	single := false
	if e != nil {
		filter, err := ev.policyFilter("Database", policyDatabaseProps, e)
		if err != nil {
			return "", false, fmt.Errorf("condition %s: %w", l.ConditionName, err)
		}
		where = append(where, filter)
		system, access, named = policyRestricted(e)
		kind, _ := PolicyNameCondition(e)
		single = kind == 1
	}
	if ev.byCategory {
		if len(ev.subscribers) == 0 {
			return "", false, nil
		}
		names := make([]string, len(ev.subscribers))
		for i, name := range ev.subscribers {
			names[i] = QuoteLiteral(name)
		}
		where = append(where, "dtb.name IN ("+strings.Join(names, ", ")+")")
		if !single {
			// The library writes the subscriptions as name comparisons.
			named += len(names)
			single = e == nil && len(names) == 1
		}
	}
	if isTarget && !single && !system && named == 0 {
		where = append(where, "("+policyDatabaseProps["IsSystemObject"].expr+") = 0")
	}
	if !single && named != 1 && !access {
		where = append(where, "HAS_DBACCESS(dtb.name) = 1")
	}
	if len(where) == 0 {
		return "1 = 1", true, nil
	}
	return strings.Join(where, " AND "), true, nil
}

// ============================================================
// Reading properties
// ============================================================

// policySelect wraps a property's expression to come back as one type per
// class.
func policySelect(expr string, t *PolicyPropertyType) string {
	switch {
	case t.Class == policyClassBool:
		return "CAST(" + expr + " AS bit)"
	case t.Class == policyClassString:
		return "CONVERT(nvarchar(max), " + expr + ")"
	case t.Class == "Guid":
		return "CONVERT(nvarchar(36), " + expr + ")"
	case t.Class == "DateTime":
		return "CAST(" + expr + " AS datetime)"
	case t.Class == policyClassArray:
		return "CAST(" + expr + " AS varbinary(max))"
	case t.Name == "System.Double" || t.Name == "System.Single" || t.Name == "System.Decimal":
		return "CAST(" + expr + " AS float)"
	}
	return "CAST(" + expr + " AS bigint)"
}

// policyValue is a scanned column as the evaluator takes it.
func policyValue(v any, t *PolicyPropertyType, p policyProp) any {
	switch v := v.(type) {
	case nil:
		if p.neverIsZero {
			return time.Time{}
		}
	case int64:
		if t.IsEnum() {
			return policyEnum{t, v}
		}
		return v
	case string:
		if t.Class == "Guid" {
			return policyGUID(strings.ToLower(v))
		}
		return v
	case []byte:
		list := make([]any, len(v))
		for i, b := range v {
			list[i] = int64(b)
		}
		return list
	default:
		return v
	}
	return nil
}

// policyColumns are the properties a read asks for.
type policyColumns struct {
	names []string
	props []policyProp
	types []*PolicyPropertyType
}

func (c *policyColumns) add(info *PolicyFacetInfo, name string, p policyProp) {
	property, _ := info.Property(name)
	c.names, c.props, c.types = append(c.names, name), append(c.props, p), append(c.types, property.Type)
}

// list is the SELECT list, each preceded by a comma.
func (c *policyColumns) list() string {
	var b strings.Builder
	for i, p := range c.props {
		b.WriteString(",\n       " + policySelect(p.expr, c.types[i]))
	}
	return b.String()
}

// scan reads the columns after the first ones, which go to dest.
func (c *policyColumns) scan(scan func(...any) error, values map[string]any, dest ...any) error {
	raw := make([]any, len(c.names))
	for i := range raw {
		dest = append(dest, &raw[i])
	}
	if err := scan(dest...); err != nil {
		return err
	}
	for i, v := range raw {
		values[c.names[i]] = policyValue(v, c.types[i], c.props[i])
	}
	return nil
}

// columns splits the properties of e into those read from the server's
// catalogue, those that change place when a database closes itself, and those
// read in the database.
func (ev *policyEvaluator) columns(info *PolicyFacetInfo, props map[string]policyProp, e PolicyExpr) (outside, closed, inside policyColumns, err error) {
	for _, name := range policyProperties(e) {
		p := props[name]
		if err := ev.checkVersion(name, p); err != nil {
			return outside, closed, inside, err
		}
		switch {
		case p.inside:
			inside.add(info, name, p)
		case p.closed:
			closed.add(info, name, p)
		default:
			outside.add(info, name, p)
		}
	}
	return outside, closed, inside, nil
}

// ============================================================
// Targets
// ============================================================

func (ev *policyEvaluator) serverTarget(ctx context.Context, _ *PolicyTargetSet) ([]policyEvalTarget, error) {
	t, err := ev.readServer(ctx, ev.facet, ev.check)
	return []policyEvalTarget{t}, err
}

// readServer reads what e tests of the server itself.
func (ev *policyEvaluator) readServer(ctx context.Context, info *PolicyFacetInfo, e PolicyExpr) (policyEvalTarget, error) {
	t := policyEvalTarget{object: "Server", values: map[string]any{}}
	columns, _, _, err := ev.columns(info, policyServerProps, e)
	if err != nil {
		return t, err
	}
	batch := []string{"SET NOCOUNT ON;"}
	for _, p := range columns.props {
		for _, stmt := range p.batch {
			if !slices.Contains(batch, stmt) {
				batch = append(batch, stmt)
			}
		}
	}
	rows, err := ev.server.query(ctx, strings.Join(batch, "\n")+`
SELECT CONVERT(nvarchar(128), ISNULL(SERVERPROPERTY('ServerName'), N'')), CONVERT(nvarchar(128), SERVERPROPERTY('Collation'))`+columns.list())
	found, err := scanRows(rows, err, "", func(scan func(...any) error) (policyEvalTarget, error) {
		return t, columns.scan(scan, t.values, &t.name, &t.collation)
	})
	if err != nil {
		return t, fmt.Errorf("read the server's properties: %w", err)
	}
	if len(found) == 0 {
		return t, errors.New("read the server's properties: no row")
	}
	return t, nil
}

func (ev *policyEvaluator) logins(ctx context.Context, ts *PolicyTargetSet) ([]policyEvalTarget, error) {
	where := `log.type IN ('U', 'G', 'S', 'C', 'K', 'E', 'X') AND log.principal_id NOT BETWEEN 101 AND 255
  AND log.name <> N'##MS_AgentSigningCertificate##'`
	var e PolicyExpr
	if n := len(ts.Levels); n > 0 {
		var err error
		if e, err = ev.levelExpr(ts.Levels[n-1]); err != nil {
			return nil, err
		}
		if e != nil {
			filter, err := ev.policyFilter("Login", policyLoginProps, e)
			if err != nil {
				return nil, fmt.Errorf("condition %s: %w", ts.Levels[n-1].ConditionName, err)
			}
			where += "\n  AND " + filter
		}
	}
	if !policyPicksObjects(e) {
		where += "\n  AND " + policyLoginProps["IsSystemObject"].expr + " = 0"
	}
	columns, _, _, err := ev.columns(ev.facet, policyLoginProps, ev.check)
	if err != nil {
		return nil, err
	}
	rows, err := ev.server.query(ctx, `
SELECT log.name, CONVERT(nvarchar(128), SERVERPROPERTY('Collation'))`+columns.list()+`
FROM   sys.server_principals log
WHERE  `+where)
	targets, err := scanRows(rows, err, "", func(scan func(...any) error) (policyEvalTarget, error) {
		t := policyEvalTarget{object: "Login", values: map[string]any{}}
		err := columns.scan(scan, t.values, &t.name, &t.collation)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the logins: %w", err)
	}
	return targets, nil
}

// policyPicksObjects reports whether a level's condition names an object or
// tests IsSystemObject. The library leaves system objects out otherwise.
func policyPicksObjects(e PolicyExpr) bool {
	if e == nil {
		return false
	}
	system, _, named := policyRestricted(e)
	return system || named > 0
}

func (ev *policyEvaluator) databases(ctx context.Context, ts *PolicyTargetSet) ([]policyEvalTarget, error) {
	if len(ts.Levels) == 0 {
		return nil, invalidf("the target set %s has no levels", ts.TypeSkeleton)
	}
	where, some, err := ev.databaseFilter(ts.Levels[0], true)
	if err != nil || !some {
		return nil, err
	}
	outside, closed, inside, err := ev.columns(ev.facet, policyDatabaseProps, ev.check)
	if err != nil {
		return nil, err
	}
	// A database that closes itself does not show these while it is closed.
	both := policyColumns{slices.Concat(outside.names, closed.names), slices.Concat(outside.props, closed.props),
		slices.Concat(outside.types, closed.types)}
	rows, err := ev.server.query(ctx, `
SELECT dtb.name, ISNULL(dtb.collation_name, N''), dtb.is_auto_close_on`+both.list()+`
FROM   sys.databases dtb
WHERE  `+where)
	type row struct {
		policyEvalTarget
		autoClose bool
	}
	found, err := scanRows(rows, err, "", func(scan func(...any) error) (row, error) {
		r := row{policyEvalTarget: policyEvalTarget{object: "Database", values: map[string]any{}}}
		err := both.scan(scan, r.values, &r.name, &r.collation, &r.autoClose)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the databases: %w", err)
	}
	var targets []policyEvalTarget
	for _, r := range found {
		t := r.policyEvalTarget
		columns := inside
		if r.autoClose {
			columns = policyColumns{slices.Concat(inside.names, closed.names), slices.Concat(inside.props, closed.props),
				slices.Concat(inside.types, closed.types)}
		}
		if len(columns.names) > 0 || t.collation == "" {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			rows, err := ev.server.DatabaseRef(t.name).query(ctx, `
SELECT ISNULL(dtb.collation_name, N'')`+columns.list()+`
FROM   sys.databases dtb
WHERE  dtb.database_id = DB_ID()`)
			_, err = scanRows(rows, err, "", func(scan func(...any) error) (struct{}, error) {
				return struct{}{}, columns.scan(scan, t.values, &t.collation)
			})
			// Without its collation, unknown outside, an unreachable database's
			// strings are compared as the default collation would.
			if err != nil && len(columns.names) > 0 {
				t.err = fmt.Errorf("read the database's properties: %w", err)
			}
		}
		targets = append(targets, t)
	}
	return targets, nil
}

// namedObjects lists the objects of one kind in the databases of a target set.
func (ev *policyEvaluator) namedObjects(ctx context.Context, ts *PolicyTargetSet) ([]policyEvalTarget, error) {
	i := slices.IndexFunc(ev.facet.Targets, func(t PolicyFacetTarget) bool { return t.TypeSkeleton == ts.TypeSkeleton })
	if i < 0 || len(ts.Levels) != 2 {
		return nil, unsupportedf("targets of type %s are not supported", ts.TypeSkeleton)
	}
	object := ev.facet.Targets[i].Object
	kind, ok := policyNamedObjects[object]
	if !ok {
		return nil, unsupportedf("targets of type %s are not supported", object)
	}

	inDatabase := kind.where
	level := ts.Levels[1]
	e, err := ev.levelExpr(level)
	if err != nil {
		return nil, err
	}
	if e != nil {
		filter, err := ev.policyFilter(object, kind.props(), e)
		if err != nil {
			return nil, fmt.Errorf("condition %s: %w", level.ConditionName, err)
		}
		inDatabase += "\n  AND " + filter
	}
	if kind.system != "" && !policyPicksObjects(e) {
		inDatabase += "\n  AND " + kind.system + " = 0"
	}

	where, some, err := ev.databaseFilter(ts.Levels[0], false)
	if err != nil || !some {
		return nil, err
	}
	rows, err := ev.server.query(ctx, "SELECT dtb.name FROM sys.databases dtb WHERE "+where+" ORDER BY dtb.name")
	databases, err := scanRows(rows, err, "", func(scan func(...any) error) (name string, err error) {
		err = scan(&name)
		return name, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the databases: %w", err)
	}
	var targets []policyEvalTarget
	for _, database := range databases {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rows, err := ev.server.DatabaseRef(database).query(ctx, `
SELECT o.name, SCHEMA_NAME(o.schema_id), CONVERT(nvarchar(128), DATABASEPROPERTYEX(DB_NAME(), 'Collation'))
FROM   `+kind.from+` o
WHERE  `+inDatabase)
		found, err := scanRows(rows, err, "", func(scan func(...any) error) (policyEvalTarget, error) {
			t := policyEvalTarget{object: object, database: database}
			err := scan(&t.name, &t.schema, &t.collation)
			t.values = map[string]any{"Name": t.name, "Schema": t.schema}
			return t, err
		})
		if err != nil {
			found = []policyEvalTarget{{object: "Database", name: database,
				err: fmt.Errorf("list the %s targets in the database: %w", object, err)}}
		}
		targets = append(targets, found...)
	}
	return targets, nil
}
