package gosmo

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

func hasUnknownPolicyExpr(e PolicyExpr) bool {
	found := false
	InspectPolicyExpr(e, func(e PolicyExpr) bool {
		_, unknown := e.(*PolicyUnknownExpr)
		found = found || unknown
		return true
	})
	return found
}

// The text, the XML written back and the name condition are what Microsoft's
// policy library answered for the same XML (scripts/policy-expressions.ps1).
// The file has the 17 system conditions, every operator and most functions.
func TestPolicyExprMatchesMicrosoftsLibrary(t *testing.T) {
	data, err := os.ReadFile("testdata/policy/expressions.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, XML, Text, Written, ObjectName string
		NameType                             int
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 60 {
		t.Fatalf("%d cases, want the whole file", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			e, err := ParsePolicyExpr(tc.XML)
			if err != nil {
				t.Fatal(err)
			}
			if hasUnknownPolicyExpr(e) {
				t.Errorf("not recognized in full: %s", e)
			}
			if got := e.String(); got != tc.Text {
				t.Errorf("String = %q\nlibrary: %q", got, tc.Text)
			}
			written, err := FormatPolicyExpr(e)
			if err != nil || written != tc.Written {
				t.Errorf("FormatPolicyExpr = %q, %v\nlibrary: %q", written, err, tc.Written)
			}
			if again, err := ParsePolicyExpr(written); err != nil || !reflect.DeepEqual(again, e) {
				t.Errorf("read back as %v, %v", again, err)
			}
			wantName := tc.ObjectName
			if tc.Name == "name in group" {
				wantName = "x" // the library loses it; see PolicyNameCondition
			}
			if kind, name := PolicyNameCondition(e); kind != tc.NameType || name != wantName {
				t.Errorf("PolicyNameCondition = %d %q, library %d %q", kind, name, tc.NameType, wantName)
			}
		})
	}
}

func policyBool(name, function string) *PolicyOperator {
	return &PolicyOperator{Op: "=", Left: &PolicyAttribute{Name: name, TypeClass: "Bool"}, Right: &PolicyFunction{Name: function}}
}

func policyString(s string) *PolicyConstant { return &PolicyConstant{Type: "System.String", Value: s} }

func TestPolicyExprText(t *testing.T) {
	a, b, c := policyBool("A", "True"), policyBool("B", "False"), policyBool("C", "True")
	recovery := &PolicyAttribute{Name: "RecoveryModel", TypeClass: "Numeric"}
	enum := func(member string) PolicyExpr {
		return &PolicyFunction{Name: "Enum", Args: []PolicyExpr{policyString("Smo.RecoveryModel"), policyString(member)}}
	}
	for _, tc := range []struct {
		e    PolicyExpr
		want string
	}{
		{a, "@A = True"},
		{&PolicyOperator{"=", recovery, enum("Simple")}, "@RecoveryModel = Simple"},
		{&PolicyOperator{"NOT IN", recovery, &PolicyFunction{Name: "Array", Args: []PolicyExpr{enum("Simple"), enum("Full")}}}, "@RecoveryModel NOT IN (Simple, Full)"},
		{&PolicyOperator{"LIKE", &PolicyFunction{Name: "Upper", Args: []PolicyExpr{recovery}}, policyString("it's")}, "Upper(@RecoveryModel) LIKE 'it''s'"},
		{&PolicyOperator{"AND", &PolicyOperator{"OR", a, b}, c}, "(@A = True OR @B = False) AND @C = True"},
		{&PolicyOperator{"OR", a, &PolicyOperator{"AND", b, c}}, "@A = True OR (@B = False AND @C = True)"},
		{&PolicyOperator{"AND", &PolicyGroup{&PolicyOperator{"OR", a, b}}, c}, "(@A = True OR @B = False) AND @C = True"},
		{&PolicyOperator{"AND", a, &PolicyOperator{"AND", b, c}}, "@A = True AND @B = False AND @C = True"},
		{&PolicyOperator{"=", a, b}, "(@A = True) = (@B = False)"},
	} {
		if got := tc.e.Text(); got != tc.want {
			t.Errorf("Text = %s, want %s", got, tc.want)
		}
	}
}

// What the parser does not know stays as stored, and only that: its
// neighbours are still parsed.
func TestPolicyExprKeepsWhatItDoesNotKnow(t *testing.T) {
	const known = `<Attribute><TypeClass>Bool</TypeClass><Name>A</Name></Attribute>`
	const number = `<Constant><TypeClass>Numeric</TypeClass><ObjType>System.Double</ObjType><Value>1</Value></Constant>`
	for name, unknown := range map[string]string{
		"element":                     `<Foo a="1">x<!-- c --><Bar/></Foo>`,
		"attribute":                   `<Attribute x="1"><TypeClass>Bool</TypeClass><Name>A</Name></Attribute>`,
		"namespace":                   `<Attribute xmlns="urn:x"><TypeClass>Bool</TypeClass><Name>A</Name></Attribute>`,
		"comment":                     `<Attribute><!-- c --><TypeClass>Bool</TypeClass><Name>A</Name></Attribute>`,
		"comment in a field":          `<Attribute><TypeClass>Bool</TypeClass><Name>A<!-- c --></Name></Attribute>`,
		"stray text":                  `<Attribute>x<TypeClass>Bool</TypeClass><Name>A</Name></Attribute>`,
		"extra field":                 `<Attribute><TypeClass>Bool</TypeClass><Name>A</Name><Foo>1</Foo></Attribute>`,
		"field order":                 `<Attribute><Name>A</Name><TypeClass>Bool</TypeClass></Attribute>`,
		"missing field":               `<Attribute><TypeClass>Bool</TypeClass></Attribute>`,
		"empty name":                  `<Attribute><TypeClass>Bool</TypeClass><Name /></Attribute>`,
		"type class":                  `<Attribute><TypeClass>Blob</TypeClass><Name>A</Name></Attribute>`,
		"constant's class":            `<Constant><TypeClass>Bool</TypeClass><ObjType>System.Double</ObjType><Value>1</Value></Constant>`,
		"number":                      `<Constant><TypeClass>Numeric</TypeClass><ObjType>System.Double</ObjType><Value>1,000</Value></Constant>`,
		"operator":                    `<Operator><TypeClass>Bool</TypeClass><OpType>BEQ</OpType><Count>2</Count>` + known + known + `</Operator>`,
		"three operands":              `<Operator><TypeClass>Bool</TypeClass><OpType>AND</OpType><Count>3</Count>` + known + known + known + `</Operator>`,
		"operator's class":            `<Operator><TypeClass>Numeric</TypeClass><OpType>EQ</OpType><Count>2</Count>` + known + known + `</Operator>`,
		"wrong count":                 `<Group><TypeClass>Bool</TypeClass><Count>2</Count>` + known + `</Group>`,
		"group of two":                `<Group><TypeClass>Bool</TypeClass><Count>2</Count>` + known + known + `</Group>`,
		"group's class":               `<Group><TypeClass>Numeric</TypeClass><Count>1</Count>` + known + `</Group>`,
		"class of a group of unknown": `<Group><TypeClass>Numeric</TypeClass><Count>1</Count><Foo/></Group>`,
		"function":                    `<Function><TypeClass>Bool</TypeClass><FunctionType>Nope</FunctionType><ReturnType>Bool</ReturnType><Count>0</Count></Function>`,
		"argument count":              `<Function><TypeClass>Bool</TypeClass><FunctionType>True</FunctionType><ReturnType>Bool</ReturnType><Count>1</Count>` + number + `</Function>`,
		"return type":                 `<Function><TypeClass>Bool</TypeClass><FunctionType>True</FunctionType><ReturnType>String</ReturnType><Count>0</Count></Function>`,
		"script's class":              `<Function><TypeClass>Bool</TypeClass><FunctionType>ExecuteSql</FunctionType><ReturnType>Bool</ReturnType><Count>2</Count>` + number + number + `</Function>`,
		"results":                     `<Attribute><TypeClass>Bool</TypeClass><Name>A</Name><ResultObjType>System.Boolean</ResultObjType><ResultValue>True</ResultValue></Attribute>`,
	} {
		t.Run(name, func(t *testing.T) {
			e, err := ParsePolicyExpr(`<Operator><TypeClass>Bool</TypeClass><OpType>AND</OpType><Count>2</Count>` + known +
				`<Group><TypeClass>Bool</TypeClass><Count>1</Count>` + unknown + `</Group></Operator>`)
			if err != nil {
				t.Fatal(err)
			}
			element := strings.FieldsFunc(unknown, func(r rune) bool { return strings.ContainsRune("< />", r) })[0]
			want := &PolicyOperator{Op: "AND", Left: &PolicyAttribute{Name: "A", TypeClass: "Bool"},
				Right: &PolicyGroup{&PolicyUnknownExpr{Name: element, XML: unknown}}}
			if !reflect.DeepEqual(e, want) {
				t.Fatalf("parsed as %s, want the %s kept", e, element)
			}
			if got, want := e.Text(), "@A AND (<"+element+" …>)"; got != want {
				t.Errorf("Text = %s, want %s", got, want)
			}
			written, err := FormatPolicyExpr(e)
			if err != nil || !strings.Contains(written, unknown) {
				t.Errorf("written as %s, %v; want the element unchanged", written, err)
			}
			if again, err := ParsePolicyExpr(written); err != nil || !reflect.DeepEqual(again, e) {
				t.Errorf("read back as %v, %v", again, err)
			}
		})
	}
}

func TestParsePolicyExprRefusesWhatIsNotOneElement(t *testing.T) {
	for _, s := range []string{"", "  ", "x", "<Attribute>", "<A/><B/>", "<A/>x", "<!-- c --><A/>", `<?xml version="1.0"?><A/>`} {
		if e, err := ParsePolicyExpr(s); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("ParsePolicyExpr(%q) = %v, %v; want ErrInvalidRequest", s, e, err)
		}
	}
	c := &PolicyCondition{Expression: "\r\n<Attribute><TypeClass>Bool</TypeClass><Name>A</Name></Attribute>\r\n"}
	if e, err := c.ParseExpression(); err != nil || e.String() != "@A" {
		t.Errorf("blanks around the expression: %v, %v", e, err)
	}
}

// The library cannot read back a string of blanks it wrote itself, so the first
// goes out as a character code, which it does read.
func TestPolicyExprStringOfBlanks(t *testing.T) {
	for in, stored := range map[string]string{
		" ": "&lt;?char 32?&gt;", "  ": "&lt;?char 32?&gt; ", "\n\t": "&lt;?char 10?&gt;\t", " x": " x",
	} {
		got, err := FormatPolicyExpr(policyString(in))
		if err != nil || !strings.Contains(got, "<Value>"+stored+"</Value>") {
			t.Errorf("%q written as %s, %v; want %s", in, got, err, stored)
		}
		if e, err := ParsePolicyExpr(got); err != nil || !reflect.DeepEqual(e, policyString(in)) {
			t.Errorf("%q read back as %v, %v", in, e, err)
		}
	}
	// Stored by SSMS, both forms of blank are still read.
	for in, want := range map[string]string{"<Value>  </Value>": "  ", "<Value></Value>": ""} {
		e, err := ParsePolicyExpr("<Constant><TypeClass>String</TypeClass><ObjType>System.String</ObjType>" + in + "</Constant>")
		if err != nil || !reflect.DeepEqual(e, policyString(want)) {
			t.Errorf("%s read as %v, %v", in, e, err)
		}
	}
}

func TestFormatPolicyExprRefuses(t *testing.T) {
	a := policyBool("A", "True")
	number := func(s string) PolicyExpr { return &PolicyConstant{Type: "System.Double", Value: s} }
	for name, e := range map[string]PolicyExpr{
		"nil":               nil,
		"nil operand":       &PolicyOperator{Op: "AND", Left: a},
		"empty group":       &PolicyGroup{},
		"nil argument":      &PolicyFunction{Name: "Len", Args: []PolicyExpr{nil}},
		"operator":          &PolicyOperator{"EQ", a, a}, // the stored spelling
		"function":          &PolicyFunction{Name: "len", Args: []PolicyExpr{policyString("x")}},
		"argument count":    &PolicyFunction{Name: "Enum", Args: []PolicyExpr{policyString("x")}},
		"script class":      &PolicyFunction{Name: "ExecuteSql", Args: []PolicyExpr{policyString("int"), policyString("select 1")}},
		"property name":     &PolicyAttribute{TypeClass: "Bool"},
		"property class":    &PolicyAttribute{Name: "A"},
		"constant type":     &PolicyConstant{Value: "x"},
		"no number":         number(""),
		"decimal comma":     number("1,5"),
		"hexadecimal":       number("0x10"),
		"NUL":               policyString("a\x00"),
		"invalid UTF-8":     policyString("a\xff"),
		"broken unknown":    &PolicyUnknownExpr{Name: "Foo", XML: "<Foo>"},
		"unknown's name":    &PolicyUnknownExpr{Name: "Foo", XML: "<Bar/>"},
		"below other nodes": &PolicyOperator{"AND", a, &PolicyGroup{number("x")}},
	} {
		if got, err := FormatPolicyExpr(e); got != "" || !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %q, %v; want ErrInvalidRequest", name, got, err)
		}
	}
}
