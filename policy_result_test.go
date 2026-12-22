package gosmo

import (
	"os"
	"reflect"
	"testing"
)

// The samples are ResultDetail as Microsoft's library (17.0,
// Invoke-PolicyEvaluation -OutputXml) wrote it.
func TestParsePolicyResultReadsMicrosoftsLibrary(t *testing.T) {
	type clause struct {
		text             string
		passed           bool
		actual, expected string
	}
	for _, tc := range []struct {
		file, text string
		clauses    []clause
	}{
		{"result_detail_groups.xml", "(@AutoClose = True AND @AutoShrink = True) OR @CompatibilityLevel = Version130", []clause{
			{"@AutoClose = True", false, "False", "True"},
			{"@AutoShrink = True", false, "False", "True"},
			{"@CompatibilityLevel = Version130", false, "Version110", "Version130"},
		}},
		{"result_detail_values.xml",
			"(@Name LIKE 'm%' OR @Name IN ('a''b', 'msdb')) AND @Collation != Concatenate('it''s & x', ' x') AND @Name = 'o''x'", []clause{
				{"@Name LIKE 'm%'", false, "backup_test", "m%"},
				{"@Name IN ('a''b', 'msdb')", false, "backup_test", "(a'b, msdb)"},
				{"@Collation != Concatenate('it''s & x', ' x')", true, "SQL_Latin1_General_CP1_CI_AS", "it's & x x"},
				{"@Name = 'o''x'", false, "backup_test", "o'x"},
			}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			xml, err := os.ReadFile("testdata/policy/" + tc.file)
			if err != nil {
				t.Fatal(err)
			}
			r, err := (&PolicyExecutionDetail{ResultDetail: string(xml)}).ParseResult()
			if err != nil {
				t.Fatal(err)
			}
			if got := r.Expr.Text(); got != tc.text {
				t.Errorf("expression %q, want %q", got, tc.text)
			}
			var got []clause
			for _, c := range r.Clauses {
				if !c.Evaluated {
					t.Errorf("%s has no result", c.Expr.Text())
				}
				got = append(got, clause{c.Expr.Text(), c.Passed, c.Actual, c.Expected})
			}
			if !reflect.DeepEqual(got, tc.clauses) {
				t.Errorf("clauses\n%+v, want\n%+v", got, tc.clauses)
			}
		})
	}
}

func TestParsePolicyResultOfTheUnexpected(t *testing.T) {
	const attr = `<Attribute><TypeClass>Bool</TypeClass><Name>A</Name></Attribute>`
	r, err := ParsePolicyResult(`<Operator><TypeClass>Bool</TypeClass><OpType>EQ</OpType><Count>2</Count>` + attr + attr + `</Operator>`)
	if err != nil || len(r.Clauses) != 1 || r.Clauses[0].Evaluated || r.Clauses[0].Actual != "" {
		t.Errorf("a clause without results: %+v, %v", r, err)
	}
	for _, xml := range []string{`<Operator/>`, `<Group/>`, `<Other><Count>1</Count></Other>`, attr} {
		if r, err := ParsePolicyResult(xml); err != nil || len(r.Clauses) != 0 {
			t.Errorf("%s: %+v, %v", xml, r, err)
		}
	}
	for _, bad := range []string{"", "not xml", "<A/><B/>"} {
		if _, err := ParsePolicyResult(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

// The library records a date as a number: GetDate()'s is negative, being UTC.
func TestParsePolicyResultDates(t *testing.T) {
	operand := func(name, value string) string {
		return `<Function><TypeClass>DateTime</TypeClass><FunctionType>` + name + `</FunctionType><ReturnType>DateTime</ReturnType>` +
			`<ResultObjType>System.DateTime</ResultObjType><ResultValue>` + value + `</ResultValue><Count>0</Count></Function>`
	}
	r, err := ParsePolicyResult(`<Operator><TypeClass>Bool</TypeClass><OpType>GT</OpType><ResultObjType>System.Boolean</ResultObjType><ResultValue>True</ResultValue><Count>2</Count>` +
		operand("GetDate", "-8584036341095419843") + operand("DateTime", "637407836556780000") + `</Operator>`)
	if err != nil || len(r.Clauses) != 1 {
		t.Fatalf("%+v, %v", r, err)
	}
	if c := r.Clauses[0]; c.Actual != "2026-12-22 20:52:55.935 UTC" || c.Expected != "2020-11-12 13:14:15.678" {
		t.Errorf("clause = %q, %q", c.Actual, c.Expected)
	}
}
