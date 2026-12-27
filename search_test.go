package gosmo

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Database.Search's SQL, captured off the driver — the same reach
// extended_properties_read_test.go uses, and the only one there is for a read:
// WithScript intercepts writes only.
//
// The rule under test is ObjectFilter.clause's, which this statement did not
// follow. A bare `o.name LIKE '%' + @p1 + '%'` compares under the database's
// collation, so on a case-sensitive one a search for "customer" does not find
// Customer — the search box comes up empty with nothing to say why, on the one
// kind of database where the user is least able to guess the casing.
//
// Wrapping only the column is the other half of the same mistake, and is worse:
// `LOWER(o.name) LIKE '%' + @p1 + '%'` matches nothing at all for a pattern with
// any upper-case letter in it, on every collation. Both mutants are killed here.

func TestSearchComparesCaseInsensitivelyWhateverTheCollation(t *testing.T) {
	d := captureDatabase(t)

	// The capture driver returns no rows; the statement generated on the way is
	// what is under test.
	if _, err := d.Search(context.Background(), "Customer"); err != nil {
		t.Fatalf("Search: %v", err)
	}
	q := captured.find("sys.objects")
	if q == "" {
		t.Fatal("no sys.objects statement was issued")
	}

	// The whole predicate, not a "contains LOWER" test: lowering one side only
	// still contains LOWER, and is the mutant that matches nothing.
	const want = `LOWER(o.name) LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`
	if !strings.Contains(q, want) {
		t.Errorf("statement:\n%s\nwant it to contain:\n%s\n"+
			"— both sides of the LIKE must be lowered, or the match follows the "+
			"database collation (bare) or fails outright (column only)", q, want)
	}
}

// The escaping the LIKE's ESCAPE clause exists for. Held here beside the
// case rule because the two are one decision — a pattern that is lowered but
// not escaped, or escaped but compared bare, is wrong in the same statement.
func TestSearchEscapesWildcardsInThePattern(t *testing.T) {
	d := captureDatabase(t)

	// _ is legal in an identifier and is LIKE's single-character wildcard, so
	// unescaped, a search for pct_1 also finds pct11.
	if _, err := d.Search(context.Background(), "pct_1"); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if q := captured.find("sys.objects"); !strings.Contains(q, `ESCAPE '\'`) {
		t.Errorf("statement:\n%s\nhas no ESCAPE clause — the backslashes likeEscape "+
			"adds are then matched as themselves", q)
	}
}

// SearchDefinitions and SearchColumns follow Search's matching rule: both
// sides of the LIKE lowered, and the ESCAPE clause the escaped pattern needs.
// Each is its own statement, so each is pinned — a copy that lowered only the
// column, or dropped the ESCAPE, would pass every test of Search.
// SearchDefinitions also compares ordinally (its doc has the measurement).
func TestSearchVariantsFollowSearchsMatchingRule(t *testing.T) {
	cases := []struct {
		name, from, want string
		call             func(context.Context, *Database) error
	}{
		{"SearchDefinitions", "sys.sql_modules", `LOWER(m.definition) COLLATE Latin1_General_100_BIN2 LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`,
			func(c context.Context, d *Database) error { _, err := d.SearchDefinitions(c, "Pct_1"); return err }},
		{"SearchColumns", "sys.columns", `LOWER(c.name) LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`,
			func(c context.Context, d *Database) error { _, err := d.SearchColumns(c, "Pct_1"); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := captureDatabase(t)
			if err := tc.call(context.Background(), d); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			q := captured.find(tc.from)
			if q == "" {
				t.Fatalf("no %s statement was issued", tc.from)
			}
			if !strings.Contains(q, tc.want) {
				t.Errorf("statement:\n%s\nwant it to contain:\n%s", q, tc.want)
			}
		})
	}
}

// SearchObjects is one statement in three shapes; each is pinned whole enough
// that dropping a side's LOWER, the ESCAPE, the cap or a family fails.
func TestSearchObjectsStatements(t *testing.T) {
	cases := []struct {
		name      string
		search    ObjectSearch
		want, bad []string
	}{
		{"names", ObjectSearch{Text: "Cust"}, []string{
			`LOWER(o.name) LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`,
			`LOWER(t.name) LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`,
			`LOWER(x.name) = LOWER(@p2)`, `sys.types`, `o.type IN ('U','SO','SN')`,
			`'PC'`, `'TA'`, `'FS'`, `'FT'`, `o.type = 'D' AND o.parent_object_id = 0`,
		}, []string{"TOP (", "SCHEMA_NAME(o.schema_id) COLLATE"}},
		{"qualified, capped", ObjectSearch{Text: "dbo.Cust", Limit: 7}, []string{
			`LOWER(SCHEMA_NAME(o.schema_id) COLLATE DATABASE_DEFAULT + N'.' + o.name) LIKE`,
			`LOWER(SCHEMA_NAME(t.schema_id) COLLATE DATABASE_DEFAULT + N'.' + t.name) LIKE`,
			`TOP (@p3)`,
		}, nil},
		{"columns", ObjectSearch{Text: "id", In: SearchColumnNames, Limit: 7}, []string{
			`o.type IN ('U','V') AND LOWER(c.name) LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`, `TOP (@p2)`,
		}, []string{"sys.types", "sys.sql_modules"}},
		{"module text", ObjectSearch{Text: "id", In: SearchModuleText, Limit: 7}, []string{
			`LOWER(m.definition) COLLATE Latin1_General_100_BIN2 LIKE '%' + LOWER(@p1) + '%' ESCAPE '\'`, `TOP (@p2)`,
		}, []string{"sys.types", "sys.columns"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := captureDatabase(t)
			if _, err := d.SearchObjects(context.Background(), tc.search); err != nil {
				t.Fatal(err)
			}
			q := captured.find("sys.objects")
			for _, w := range tc.want {
				if !strings.Contains(q, w) {
					t.Errorf("statement lacks %s:\n%s", w, q)
				}
			}
			for _, b := range tc.bad {
				if strings.Contains(q, b) {
					t.Errorf("statement has %s:\n%s", b, q)
				}
			}
		})
	}
}

func TestSearchObjectsRefusesABadRequest(t *testing.T) {
	d := captureDatabase(t)
	for _, s := range []ObjectSearch{{Limit: -1}, {In: 99}} {
		if _, err := d.SearchObjects(context.Background(), s); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("SearchObjects(%+v) err = %v, want ErrInvalidRequest", s, err)
		}
	}
}
