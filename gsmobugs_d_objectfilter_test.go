//go:build livedb && (gsmobugs || gsmobugs_d)

// GSMO-34: ObjectFilter.clause (SQL LOWER + =/<>/LIKE under the database's
// collation) and MatchText (Go strings.ToLower + ==/Contains) disagree for
// names the collation folds and Go does not, e.g. fullwidth U+FF21 vs "A".
// goSSMS runs the SQL filter and then MatchText on the result, so such an
// object vanishes under both Equals and Not Equals.
package gosmo

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var gsmod34Ops = []struct {
	op   TextOp
	name string
}{
	{TextEquals, "Equals"}, {TextNotEquals, "NotEquals"},
	{TextContains, "Contains"}, {TextNotContains, "NotContains"},
}

func TestGSMO34_SQLAndGoObjectFilterAgree(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 5*time.Minute)
	defer done()
	cases := []struct{ table, want string }{
		{"wide_\uFF21", "wide_A"},  // fullwidth LATIN CAPITAL LETTER A
		{"soft\u00ADhy", "softhy"}, // SOFT HYPHEN, ignorable in Windows collations
	}
	for _, coll := range []string{"SQL_Latin1_General_CP1_CI_AS", "Latin1_General_CS_AS"} {
		t.Run(coll, func(t *testing.T) {
			d := gsmodScratchDB(t, db, ctx, "gd34", coll)
			for _, c := range cases {
				liveExecIn(t, d, ctx, "CREATE TABLE dbo."+QuoteName(c.table)+" (id int)")
			}
			for _, c := range cases {
				got := map[TextOp]bool{} // shown after SQL pushdown AND MatchText
				for _, o := range gsmod34Ops {
					// Oracle: the same predicate run by hand under the column's collation.
					oracle := liveScalar(t, d, ctx, fmt.Sprintf(
						"SELECT COUNT(*) FROM sys.tables WHERE name = %s AND %s",
						QuoteLiteral(c.table), gsmod34Pred(o.op, c.want)))
					ts, err := d.Tables(ctx, TableQuery{Filter: ObjectFilter{Name: []TextCriterion{{Op: o.op, Value: c.want}}}})
					if err != nil {
						t.Fatalf("Tables %s %q: %v", o.name, c.want, err)
					}
					sqlHit := false
					for _, tb := range ts {
						if tb.Name == c.table {
							sqlHit = true
						}
					}
					if sqlHit != (oracle == "1") {
						t.Fatalf("precondition: Tables(%s %q) returned %v but the hand-run predicate says %s", o.name, c.want, sqlHit, oracle)
					}
					goHit := MatchText(o.op, c.table, c.want)
					got[o.op] = sqlHit && goHit
					if sqlHit != goHit {
						t.Errorf("GSMO-34: %s, table %+q, %s %q: Database.Tables (SQL) = %v, MatchText (Go) = %v; want the same answer from both",
							coll, c.table, o.name, c.want, sqlHit, goHit)
					}
				}
				if got[TextEquals] == got[TextNotEquals] {
					t.Errorf("GSMO-34: %s, table %+q, criterion %q: shown under Equals=%v and NotEquals=%v (SQL then Go); want exactly one",
						coll, c.table, c.want, got[TextEquals], got[TextNotEquals])
				}
				if got[TextContains] == got[TextNotContains] {
					t.Errorf("GSMO-34: %s, table %+q, criterion %q: shown under Contains=%v and NotContains=%v (SQL then Go); want exactly one",
						coll, c.table, c.want, got[TextContains], got[TextNotContains])
				}
			}
		})
	}
}

// gsmod34Pred is the predicate for op written independently of clause: plain
// comparison under the column collation (case handled by LOWER as documented).
func gsmod34Pred(op TextOp, want string) string {
	lit := QuoteLiteral(want)
	pat := QuoteLiteral("%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`, "[", `\[`).Replace(want) + "%")
	switch op {
	case TextEquals:
		return "LOWER(name) = LOWER(" + lit + ")"
	case TextNotEquals:
		return "LOWER(name) <> LOWER(" + lit + ")"
	case TextNotContains:
		return "LOWER(name) NOT LIKE LOWER(" + pat + `) ESCAPE '\'`
	default:
		return "LOWER(name) LIKE LOWER(" + pat + `) ESCAPE '\'`
	}
}

func TestPerfGSMO34_TablesFilter(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 15*time.Minute)
	defer done()
	const n = 5000
	schema := gsmoName("gd34p")
	S := QuoteName(schema)
	gsmodCleanupSQL(t, db, gsmodDropSchemaSQL(schema))
	gsmoExec(t, ctx, db, "CREATE SCHEMA "+S+" AUTHORIZATION dbo")
	start := time.Now()
	gsmoExec(t, ctx, db, fmt.Sprintf(`DECLARE @i int = 1, @s nvarchar(max);
WHILE @i <= %d
BEGIN
  SET @s = N'CREATE TABLE %s.' + QUOTENAME(N't' + RIGHT(N'0000' + CAST(@i AS nvarchar(10)), 5)
         + CASE WHEN @i %% 10 = 0 THEN N'_wide_' + NCHAR(65313) ELSE N'' END) + N' (id int)';
  EXEC (@s);
  SET @i += 1;
END`, n, strings.ReplaceAll(S, "'", "''")))
	if c := gsmoCount(t, ctx, db, "SELECT COUNT(*) FROM sys.tables WHERE schema_id = SCHEMA_ID(@p1)", schema); c != n {
		t.Fatalf("fixture: %d tables, want %d", c, n)
	}
	t.Logf("fixture: %d tables in %s built in %v", n, schema, time.Since(start).Round(time.Millisecond))
	_, d := gsmodAdmin(t, ctx)
	for _, o := range gsmod34Ops {
		q := TableQuery{Filter: ObjectFilter{
			Schema: []TextCriterion{{Op: TextEquals, Value: schema}},
			Name:   []TextCriterion{{Op: o.op, Value: "wide_A"}},
		}}
		gsmoMeasure(t, "GSMO-34", "Database.Tables("+o.name+")", func() error {
			_, err := d.Tables(ctx, q)
			return err
		})
	}
}
