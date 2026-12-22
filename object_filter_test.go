package gosmo

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// testFilterCols stands in for one family's column mapping.
var testFilterCols = filterColumns{
	name:            "t.name",
	schema:          "SCHEMA_NAME(t.schema_id)",
	created:         "t.create_date",
	memoryOptimized: "t.is_memory_optimized",
}

func day(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// The clause is what makes a pushed-down filter equal the caller-side one, so
// each operator's SQL and its parameters are asserted in full rather than by
// substring: a LIKE that lost its binary collation or a class member still
// runs, still returns rows, and returns the wrong ones on some database.
func TestObjectFilterClause(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		name     string
		filter   ObjectFilter
		wantSQL  string
		wantArgs []any
	}{
		{
			name:    "an empty filter narrows nothing",
			filter:  ObjectFilter{},
			wantSQL: "",
		},
		{
			name:     "contains",
			filter:   ObjectFilter{Name: []TextCriterion{{Op: TextContains, Value: "cust"}}},
			wantSQL:  ` AND (t.name) COLLATE Latin1_General_100_BIN2 LIKE @p1 ESCAPE '\'`,
			wantArgs: []any{"%[CcＣｃ][UuＵｕ][SsＳｓ][TtＴｔ]%"},
		},
		{
			name:     "does not contain",
			filter:   ObjectFilter{Name: []TextCriterion{{Op: TextNotContains, Value: "tmp"}}},
			wantSQL:  ` AND (t.name) COLLATE Latin1_General_100_BIN2 NOT LIKE @p1 ESCAPE '\'`,
			wantArgs: []any{"%[TtＴｔ][MmＭｍ][PpＰｐ]%"},
		},
		{
			name:     "equals",
			filter:   ObjectFilter{Name: []TextCriterion{{Op: TextEquals, Value: "Orders"}}},
			wantSQL:  ` AND DATALENGTH(RTRIM(t.name)) = @p1 AND RTRIM(t.name) COLLATE Latin1_General_100_BIN2 LIKE @p2 ESCAPE '\'`,
			wantArgs: []any{12, "[OoＯｏ][RrＲｒ][DdＤｄ][EeＥｅ][RrＲｒ][SsＳｓ]"},
		},
		{
			name:     "does not equal",
			filter:   ObjectFilter{Name: []TextCriterion{{Op: TextNotEquals, Value: "Orders"}}},
			wantSQL:  ` AND RTRIM(t.name) COLLATE Latin1_General_100_BIN2 NOT LIKE @p1 ESCAPE '\'`,
			wantArgs: []any{"[OoＯｏ][RrＲｒ][DdＤｄ][EeＥｅ][RrＲｒ][SsＳｓ]"},
		},
		{
			// _ and % are legal in an identifier: unescaped, searching for
			// "pct_100" matches "pct1100" and every other one-character
			// variant, and a name containing [ matches nothing at all.
			name:     "wildcards in the search text are escaped",
			filter:   ObjectFilter{Name: []TextCriterion{{Op: TextContains, Value: "pct_100%[x]"}}},
			wantSQL:  ` AND (t.name) COLLATE Latin1_General_100_BIN2 LIKE @p1 ESCAPE '\'`,
			wantArgs: []any{`%[PpＰｐ][CcＣｃ][TtＴｔ][\_＿][1１][0０][0０][\%％][\[［][XxＸｘ][\]］]%`},
		},
		{
			name: "criteria AND together and number their own parameters",
			filter: ObjectFilter{
				Name:   []TextCriterion{{Op: TextContains, Value: "cust"}},
				Schema: []TextCriterion{{Op: TextEquals, Value: "sales"}},
			},
			wantSQL: ` AND (t.name) COLLATE Latin1_General_100_BIN2 LIKE @p1 ESCAPE '\'` +
				` AND DATALENGTH(RTRIM(SCHEMA_NAME(t.schema_id))) = @p2` +
				` AND RTRIM(SCHEMA_NAME(t.schema_id)) COLLATE Latin1_General_100_BIN2 LIKE @p3 ESCAPE '\'`,
			wantArgs: []any{"%[CcＣｃ][UuＵｕ][SsＳｓ][TtＴｔ]%", 10, "[SsＳｓ][AaＡａ][LlＬｌ][EeＥｅ][SsＳｓ]"},
		},
		{
			// A day, not an instant: the column is a timestamp, so "on the
			// 20th" is a half-open range and not an equality.
			name:     "on a day",
			filter:   ObjectFilter{Created: []DateCriterion{{Op: DateOn, Day: day(2026, 8, 20)}}},
			wantSQL:  " AND t.create_date >= @p1 AND t.create_date < @p2",
			wantArgs: []any{day(2026, 8, 20), day(2026, 8, 21)},
		},
		{
			name:     "before a day is midnight that morning",
			filter:   ObjectFilter{Created: []DateCriterion{{Op: DateBefore, Day: day(2026, 8, 20)}}},
			wantSQL:  " AND t.create_date < @p1",
			wantArgs: []any{day(2026, 8, 20)},
		},
		{
			// After the 20th excludes the 20th itself, matching a caller that
			// compares whole days.
			name:     "after a day starts the next morning",
			filter:   ObjectFilter{Created: []DateCriterion{{Op: DateAfter, Day: day(2026, 8, 20)}}},
			wantSQL:  " AND t.create_date >= @p1",
			wantArgs: []any{day(2026, 8, 21)},
		},
		{
			name:     "a criterion's time of day is discarded",
			filter:   ObjectFilter{Created: []DateCriterion{{Op: DateBefore, Day: time.Date(2026, 8, 20, 17, 45, 3, 0, time.UTC)}}},
			wantSQL:  " AND t.create_date < @p1",
			wantArgs: []any{day(2026, 8, 20)},
		},
		{
			// The calendar date in Day's own zone, sent at +00:00: go-mssqldb
			// sends a datetimeoffset, so midnight at +10:00 matched from 14:00
			// the day before (T24).
			name: "a criterion's zone is discarded",
			filter: ObjectFilter{Created: []DateCriterion{{Op: DateOn,
				Day: time.Date(2026, 8, 20, 1, 0, 0, 0, time.FixedZone("", 10*3600))}}},
			wantSQL:  " AND t.create_date >= @p1 AND t.create_date < @p2",
			wantArgs: []any{day(2026, 8, 20), day(2026, 8, 21)},
		},
		{
			name:     "memory optimized true",
			filter:   ObjectFilter{MemoryOptimized: &yes},
			wantSQL:  " AND t.is_memory_optimized = @p1",
			wantArgs: []any{1},
		},
		{
			name:     "memory optimized false",
			filter:   ObjectFilter{MemoryOptimized: &no},
			wantSQL:  " AND t.is_memory_optimized = @p1",
			wantArgs: []any{0},
		},
		{
			// An empty value is not a criterion — matching everything is what
			// a cleared filter box means, not matching the empty string.
			name:    "an empty value is dropped",
			filter:  ObjectFilter{Name: []TextCriterion{{Op: TextContains, Value: ""}}},
			wantSQL: "",
		},
		{
			name:    "a zero date is dropped",
			filter:  ObjectFilter{Created: []DateCriterion{{Op: DateOn}}},
			wantSQL: "",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			sql, args := c.filter.clause(testFilterCols)
			if sql != c.wantSQL {
				t.Errorf("sql  = %q\nwant = %q", sql, c.wantSQL)
			}
			if len(args) == 0 && len(c.wantArgs) == 0 {
				return
			}
			if !reflect.DeepEqual(args, c.wantArgs) {
				t.Errorf("args = %#v, want %#v", args, c.wantArgs)
			}
		})
	}
}

// A family with no column for a criterion drops it rather than generating SQL
// against a column that isn't there — sys.views has no is_memory_optimized,
// and a filter carrying one is still a legal filter.
func TestObjectFilterClauseDropsWhatTheFamilyLacks(t *testing.T) {
	yes := true
	f := ObjectFilter{
		Name:            []TextCriterion{{Op: TextContains, Value: "v"}},
		MemoryOptimized: &yes,
	}
	sql, args := f.clause(moduleFilterColumns)
	if strings.Contains(sql, "memory") {
		t.Errorf("sql = %q, want no memory-optimized term for a view", sql)
	}
	if len(args) != 1 {
		t.Errorf("args = %#v, want only the name pattern", args)
	}
}

func TestObjectFilterEmpty(t *testing.T) {
	yes := true
	for _, c := range []struct {
		name   string
		filter ObjectFilter
		want   bool
	}{
		{"zero", ObjectFilter{}, true},
		{"a name", ObjectFilter{Name: []TextCriterion{{Value: "x"}}}, false},
		{"a schema", ObjectFilter{Schema: []TextCriterion{{Value: "x"}}}, false},
		{"a date", ObjectFilter{Created: []DateCriterion{{Day: day(2026, 8, 20)}}}, false},
		{"memory optimized", ObjectFilter{MemoryOptimized: &yes}, false},
	} {
		if got := c.filter.Empty(); got != c.want {
			t.Errorf("%s: Empty() = %v, want %v", c.name, got, c.want)
		}
	}
}

// MatchText is the caller-side twin of clause, so each case states what the
// server answers for the same comparison. The trailing-space rows are the
// ones the twin exists for: `=`/`<>` pad, LIKE does not, and a caller that
// compared bytes hid [Orders ] from both "equals Orders" and "does not equal
// Orders".
func TestMatchText(t *testing.T) {
	for _, c := range []struct {
		op        TextOp
		got, want string
		match     bool
	}{
		{TextEquals, "CustOrders", "custorders", true},
		{TextEquals, "CustOrders", "Cust", false},
		{TextNotEquals, "CustOrders", "CUSTORDERS", false},
		{TextNotEquals, "CustOrders", "Cust", true},
		{TextContains, "CustOrders", "TORD", true},
		{TextContains, "CustOrders", "x", false},
		{TextNotContains, "CustOrders", "tord", false},
		{TextNotContains, "CustOrders", "x", true},

		// Padding: U+0020 only, either side, Equals and Not Equals only.
		{TextEquals, "Orders ", "Orders", true},
		{TextEquals, "Orders", "orders  ", true},
		{TextNotEquals, "Orders ", "Orders", false},
		{TextNotEquals, "Orders2", "Orders", true},
		{TextEquals, "Orders\t", "Orders", false},
		{TextEquals, "Orders ", "Orders", false},
		{TextEquals, " Orders", "Orders", false},
		{TextContains, "Orders ", "s ", true},
		{TextContains, "Orders", "s ", false},
		{TextNotContains, "Orders ", "s ", false},

		// Width folds like case, on both sides and for every operator; no
		// other equivalence does, whatever a collation would say (GSMO-34).
		{TextEquals, "wide_Ａ", "wide_a", true},
		{TextNotEquals, "wide_Ａ", "WIDE_A", false},
		{TextContains, "ｗｉｄｅ_A", "de_a", true},
		{TextNotContains, "wide_Ａ", "e_a", false},
		{TextEquals, "soft\u00ADhy", "softhy", false},
		{TextContains, "café", "cafe", false},

		// An empty value is a dropped criterion in clause: it matches all.
		{TextEquals, "x", "", true},
		{TextNotContains, "x", "", true},
	} {
		if got := MatchText(c.op, c.got, c.want); got != c.match {
			t.Errorf("MatchText(%d, %q, %q) = %v, want %v", c.op, c.got, c.want, got, c.match)
		}
	}
}

// A value whose fold class cannot be written as a bracket class under a
// binary collation (a cased letter outside the BMP) is not sent to the
// server; keepLocal applies it to what the read returned, so the listing
// still answers exactly as MatchText does.
func TestObjectFilterKeepsUnpushableCriteriaLocal(t *testing.T) {
	f := ObjectFilter{Name: []TextCriterion{{Op: TextContains, Value: "x\U00010400"}}}
	if sql, args := f.clause(testFilterCols); sql != "" || len(args) != 0 {
		t.Fatalf("clause = %q %v, want nothing pushed down", sql, args)
	}
	type obj struct{ schema, name string }
	items := []obj{{"dbo", "aX\U00010428b"}, {"dbo", "ax"}, {"dbo", "X\U00010400"}}
	got, err := keepLocal(items, nil, f, testFilterCols, func(o obj) (string, string) { return o.schema, o.name })
	if err != nil {
		t.Fatal(err)
	}
	if want := []obj{{"dbo", "aX\U00010428b"}, {"dbo", "X\U00010400"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("keepLocal = %v, want %v", got, want)
	}

	pushed := ObjectFilter{Name: []TextCriterion{{Op: TextContains, Value: "x"}}}
	got, _ = keepLocal(items, nil, pushed, testFilterCols, func(o obj) (string, string) { return o.schema, o.name })
	if len(got) != len(items) {
		t.Errorf("keepLocal filtered a pushed-down criterion again: %v", got)
	}
}
