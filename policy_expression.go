package gosmo

import (
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// policy_expression.go is the expression tree of a policy condition: the XML in
// PolicyCondition.Expression, parsed, written back and rendered as text. It
// needs no connection.
//
// The XML is Microsoft's policy library's own, and the only reader that matters
// is that library, in SSMS and in the server's CLR host. It wants the elements
// in one order and nothing else among them, so FormatPolicyExpr writes what it
// writes, byte for byte. testdata/policy/expressions.json holds its answers.

// PolicyExpr is a node of a condition's expression: a *PolicyOperator,
// *PolicyGroup, *PolicyAttribute, *PolicyConstant, *PolicyFunction or
// *PolicyUnknownExpr. The operands of a node must not be nil.
type PolicyExpr interface {
	// Class is the type class of the node's value, as PolicyPropertyType.Class:
	// Bool for a comparison. Empty when it cannot be told.
	Class() string
	// String is the expression as Microsoft's library spells it, which is what
	// SSMS's Advanced Edit takes: @RecoveryModel = Enum('…RecoveryModel',
	// 'Simple'). Like the library, it does not show how AND and OR nest where
	// the tree has no group; Text does.
	String() string
	// Text is the expression for reading: @RecoveryModel = Simple. AND and OR
	// nested in one another are parenthesized, grouped or not.
	Text() string

	policyExpr()
}

// PolicyOperator compares two operands, or joins two expressions.
type PolicyOperator struct {
	// Op is AND, OR or a comparison, spelled as in
	// PolicyPropertyType.Operators: "=", "NOT IN".
	Op          string
	Left, Right PolicyExpr
}

// PolicyGroup is an expression in parentheses: SSMS's Group Clauses.
type PolicyGroup struct{ Expr PolicyExpr }

// PolicyAttribute is a property of the facet, @AutoClose.
type PolicyAttribute struct {
	// Name is PolicyFacetProperty.Name.
	Name string
	// TypeClass is the property's PolicyPropertyType.Class.
	TypeClass string
}

// PolicyConstant is a string or a number. A Boolean, date, GUID or enum member
// is a PolicyFunction: True(), DateTime('…'), Guid('…'), Enum('type', 'member').
type PolicyConstant struct {
	// Type is the .NET type. SSMS writes System.String or, for any number,
	// System.Double.
	Type string
	// Value is the value itself, its quotes not doubled. A number is digits as
	// .NET writes them, with a point and no separators.
	Value string
}

// PolicyFunction is a function call.
type PolicyFunction struct {
	// Name is as the library spells it: Enum, ExecuteSql.
	Name string
	Args []PolicyExpr
}

// PolicyUnknownExpr is an element ParsePolicyExpr does not recognize in full,
// with everything inside it. FormatPolicyExpr writes it back unchanged.
type PolicyUnknownExpr struct {
	Name string // the element's name
	XML  string // the element as stored
}

// policyOperators maps the stored OpType to PolicyOperator.Op.
var policyOperators = map[string]string{
	"AND": "AND", "OR": "OR", "EQ": "=", "NE": "!=", "LT": "<", "GT": ">", "LE": "<=", "GE": ">=",
	"IN": "IN", "NOT_IN": "NOT IN", "LIKE": "LIKE", "NOT_LIKE": "NOT LIKE",
}

func policyOpType(op string) (string, bool) {
	for stored, o := range policyOperators {
		if o == op {
			return stored, true
		}
	}
	return "", false
}

const (
	policyClassNumeric = "Numeric"
	policyClassString  = "String"
	policyClassBool    = "Bool"
	policyClassArray   = "Array"
	// policyClassVariant marks a function whose class depends on its arguments.
	policyClassVariant = "Variant"
)

var policyClasses = []string{policyClassNumeric, policyClassString, policyClassBool, "DateTime", "Guid", policyClassArray, policyClassVariant}

// policyFunctions is the library's function table. args is -1 for any number.
var policyFunctions = map[string]struct {
	class string
	args  int
}{
	"ExecuteSql": {policyClassVariant, 2}, "ExecuteWql": {policyClassVariant, 3}, "IsNull": {policyClassVariant, 2},
	"True": {policyClassBool, 0}, "False": {policyClassBool, 0},
	"Array": {policyClassArray, -1}, "Enum": {policyClassNumeric, 2}, "Guid": {"Guid", 1},
	"GetDate": {"DateTime", 0}, "DateTime": {"DateTime", 1}, "DateAdd": {"DateTime", 3}, "DatePart": {policyClassNumeric, 2},
	"Sum": {policyClassNumeric, -1}, "Avg": {policyClassNumeric, -1}, "Count": {policyClassNumeric, -1},
	"Add": {policyClassNumeric, 2}, "Subtract": {policyClassNumeric, 2}, "Multiply": {policyClassNumeric, 2}, "Divide": {policyClassNumeric, 2},
	"BitwiseAnd": {policyClassNumeric, 2}, "BitwiseOr": {policyClassNumeric, 2},
	"Power": {policyClassNumeric, 2}, "Mod": {policyClassNumeric, 2}, "Round": {policyClassNumeric, 2},
	"Len": {policyClassNumeric, 1}, "String": {policyClassString, 1}, "Upper": {policyClassString, 1}, "Lower": {policyClassString, 1},
	"Concatenate": {policyClassString, 2}, "Escape": {policyClassString, 3},
}

func (*PolicyOperator) policyExpr()    {}
func (*PolicyGroup) policyExpr()       {}
func (*PolicyAttribute) policyExpr()   {}
func (*PolicyConstant) policyExpr()    {}
func (*PolicyFunction) policyExpr()    {}
func (*PolicyUnknownExpr) policyExpr() {}

// ============================================================
// Type classes
// ============================================================

// Class is Bool.
func (*PolicyOperator) Class() string { return policyClassBool }

// Class is the class of the expression in the parentheses.
func (g *PolicyGroup) Class() string { return g.Expr.Class() }

// Class is TypeClass.
func (a *PolicyAttribute) Class() string { return a.TypeClass }

// Class is String or Numeric.
func (c *PolicyConstant) Class() string {
	if c.Type == "System.String" || c.Type == "System.Char" {
		return policyClassString
	}
	return policyClassNumeric
}

// Class is what the function returns: for IsNull its first argument's class,
// for ExecuteSql and ExecuteWql the class their first argument names.
func (f *PolicyFunction) Class() string {
	def := policyFunctions[f.Name]
	if def.class != policyClassVariant {
		return def.class
	}
	if len(f.Args) == 0 {
		return ""
	}
	if f.Name == "IsNull" {
		return f.Args[0].Class()
	}
	if c, ok := f.Args[0].(*PolicyConstant); ok {
		for _, class := range policyClasses {
			if strings.EqualFold(class, c.Value) {
				return class
			}
		}
	}
	return ""
}

// Class is empty.
func (*PolicyUnknownExpr) Class() string { return "" }

// ============================================================
// Text
// ============================================================

func (o *PolicyOperator) String() string {
	return o.Left.String() + " " + o.Op + " " + o.Right.String()
}
func (g *PolicyGroup) String() string     { return "(" + g.Expr.String() + ")" }
func (a *PolicyAttribute) String() string { return "@" + a.Name }
func (c *PolicyConstant) String() string {
	if c.Type == "System.String" {
		return "'" + escapeSingle(c.Value) + "'"
	}
	return c.Value
}
func (f *PolicyFunction) String() string {
	return f.Name + "(" + joinPolicyExprs(f.Args, PolicyExpr.String) + ")"
}
func (u *PolicyUnknownExpr) String() string { return "<" + u.Name + " …>" }

func joinPolicyExprs(exprs []PolicyExpr, text func(PolicyExpr) string) string {
	parts := mapSlice(exprs, text)
	return strings.Join(parts, ", ")
}

// Text is described on PolicyExpr.
func (o *PolicyOperator) Text() string {
	return o.operandText(o.Left) + " " + o.Op + " " + o.operandText(o.Right)
}

// operandText parenthesizes an operand that could be read as belonging to a
// different operator.
func (o *PolicyOperator) operandText(e PolicyExpr) string {
	if child, ok := e.(*PolicyOperator); ok && !(o.joins() && (child.Op == o.Op || !child.joins())) {
		return "(" + e.Text() + ")"
	}
	return e.Text()
}

func (o *PolicyOperator) joins() bool { return o.Op == "AND" || o.Op == "OR" }

// Text is described on PolicyExpr.
func (g *PolicyGroup) Text() string { return "(" + g.Expr.Text() + ")" }

// Text is String.
func (a *PolicyAttribute) Text() string { return a.String() }

// Text is String.
func (c *PolicyConstant) Text() string { return c.String() }

// Text is True or False, an enum's member name, an Array's values in
// parentheses, or the call.
func (f *PolicyFunction) Text() string {
	switch {
	case (f.Name == "True" || f.Name == "False") && len(f.Args) == 0:
		return f.Name
	case f.Name == "Enum" && len(f.Args) == 2:
		if member, ok := f.Args[1].(*PolicyConstant); ok {
			return member.Value
		}
	case f.Name == "Array":
		return "(" + joinPolicyExprs(f.Args, PolicyExpr.Text) + ")"
	}
	return f.Name + "(" + joinPolicyExprs(f.Args, PolicyExpr.Text) + ")"
}

// Text is String: the element's name.
func (u *PolicyUnknownExpr) Text() string { return u.String() }

// ============================================================
// Walking
// ============================================================

// InspectPolicyExpr calls fn for e and, where fn returns true, for each node
// below it, left to right. An editor finds with it whether an expression has a
// *PolicyUnknownExpr, which it must not offer to edit.
func InspectPolicyExpr(e PolicyExpr, fn func(PolicyExpr) bool) {
	if !fn(e) {
		return
	}
	switch e := e.(type) {
	case *PolicyOperator:
		InspectPolicyExpr(e.Left, fn)
		InspectPolicyExpr(e.Right, fn)
	case *PolicyGroup:
		InspectPolicyExpr(e.Expr, fn)
	case *PolicyFunction:
		for _, arg := range e.Args {
			InspectPolicyExpr(arg, fn)
		}
	}
}

// PolicyNameCondition returns the PolicyCondition.NameConditionType and
// ObjectName that go with an expression: for @Name compared with a string by =
// (1), LIKE (2), != (3) or NOT LIKE (4), and 0 and empty for any other. The
// server cannot evaluate an expression, so when it picks the on-change policies
// to run for a database it goes by these two alone.
//
// Parentheses make no difference. Microsoft's library stores an empty name for
// a parenthesized comparison, and the server then compares with that.
func PolicyNameCondition(e PolicyExpr) (nameConditionType int, objectName string) {
	for {
		g, ok := e.(*PolicyGroup)
		if !ok {
			break
		}
		e = g.Expr
	}
	o, ok := e.(*PolicyOperator)
	if !ok {
		return 0, ""
	}
	a, isAttribute := o.Left.(*PolicyAttribute)
	c, isConstant := o.Right.(*PolicyConstant)
	if !isAttribute || a.Name != "Name" || !isConstant || c.Type != "System.String" {
		return 0, ""
	}
	i := slices.Index([]string{"=", "LIKE", "!=", "NOT LIKE"}, o.Op)
	if i < 0 {
		return 0, ""
	}
	return i + 1, c.Value
}

// ============================================================
// Reading XML
// ============================================================

// ParseExpression parses the condition's Expression.
func (c *PolicyCondition) ParseExpression() (PolicyExpr, error) {
	return ParsePolicyExpr(c.Expression)
}

// ParsePolicyExpr parses a condition's expression as PolicyCondition.Expression
// holds it. An element that is not entirely as Microsoft's library writes it
// becomes a *PolicyUnknownExpr, so that nothing is lost when the expression is
// written back; what surrounds it is parsed as usual. Only text that is not one
// XML element is an error.
//
// PolicyExecutionDetail.ResultDetail is not such an expression: its elements
// also carry results, and parse as unknown. ParsePolicyResult
// reads it.
func ParsePolicyExpr(s string) (PolicyExpr, error) {
	e, err := parsePolicyExpr(s)
	if err != nil {
		return nil, invalidf("gosmo: parse policy expression: %w", err)
	}
	return e, nil
}

// parsePolicyExpr is ParsePolicyExpr with its error unprefixed.
func parsePolicyExpr(s string) (PolicyExpr, error) {
	n, err := parsePolicyXML(s)
	if err != nil {
		return nil, invalidf("the expression is not XML: %w", err)
	}
	return n.expr(), nil
}

// policyXMLNode is an XML element.
type policyXMLNode struct {
	name     string
	raw      string
	text     string // of an element with no children
	children []*policyXMLNode
	// odd is set when the element holds what the tree cannot: attributes, a
	// comment, a namespace, or text next to child elements.
	odd bool
}

func parsePolicyXML(s string) (*policyXMLNode, error) {
	d := xml.NewDecoder(strings.NewReader(s))
	var root *policyXMLNode
	var open []*policyXMLNode
	var starts []int64
	for {
		start := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			if root == nil {
				return nil, invalidf("no element")
			}
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		var parent *policyXMLNode
		if len(open) > 0 {
			parent = open[len(open)-1]
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			n := &policyXMLNode{name: tok.Name.Local, odd: tok.Name.Space != "" || len(tok.Attr) > 0}
			switch {
			case parent != nil:
				parent.children = append(parent.children, n)
			case root != nil:
				return nil, invalidf("a second element, %s, after the expression", n.name)
			default:
				root = n
			}
			open, starts = append(open, n), append(starts, start)
		case xml.EndElement:
			parent.raw = s[starts[len(starts)-1]:d.InputOffset()]
			if len(parent.children) > 0 {
				parent.odd = parent.odd || strings.TrimSpace(parent.text) != ""
				parent.text = ""
			}
			open, starts = open[:len(open)-1], starts[:len(starts)-1]
		case xml.CharData:
			if parent != nil {
				parent.text += string(tok)
			} else if strings.TrimSpace(string(tok)) != "" {
				return nil, invalidf("text outside the expression")
			}
		default: // a comment, processing instruction or directive
			if parent == nil {
				return nil, invalidf("markup outside the expression")
			}
			parent.odd = true
		}
	}
}

// expr is the node the element stands for.
func (n *policyXMLNode) expr() PolicyExpr {
	if e, class := n.known(); e != nil && checkPolicyNode(e) == nil && e.Class() == class {
		return e
	}
	return &PolicyUnknownExpr{Name: n.name, XML: n.raw}
}

// known reads an element laid out as the library writes it, and the type class
// stored with it. It returns nil for any other.
func (n *policyXMLNode) known() (e PolicyExpr, class string) {
	if n.odd {
		return nil, ""
	}
	// Each element starts with fixed text elements; a node with operands ends
	// them with their Count.
	fields := map[string][]string{
		"Attribute": {"TypeClass", "Name"},
		"Constant":  {"TypeClass", "ObjType", "Value"},
		"Operator":  {"TypeClass", "OpType", "Count"},
		"Group":     {"TypeClass", "Count"},
		"Function":  {"TypeClass", "FunctionType", "ReturnType", "Count"},
	}[n.name]
	if fields == nil || len(n.children) < len(fields) {
		return nil, ""
	}
	text := make(map[string]string, len(fields))
	for i, name := range fields {
		c := n.children[i]
		if c.name != name || c.odd || len(c.children) > 0 {
			return nil, ""
		}
		text[name] = c.text
	}
	rest := n.children[len(fields):]
	count, hasCount := text["Count"]
	if hasCount && count != strconv.Itoa(len(rest)) || !hasCount && len(rest) > 0 {
		return nil, ""
	}
	class = text["TypeClass"]

	switch n.name {
	case "Attribute":
		return &PolicyAttribute{Name: text["Name"], TypeClass: class}, class
	case "Constant":
		c := &PolicyConstant{Type: text["ObjType"], Value: text["Value"]}
		if c.Type == "System.String" {
			c.Value = decodePolicyString(c.Value)
		}
		return c, class
	case "Operator":
		op, ok := policyOperators[text["OpType"]]
		if !ok || len(rest) != 2 {
			return nil, ""
		}
		return &PolicyOperator{Op: op, Left: rest[0].expr(), Right: rest[1].expr()}, class
	case "Group":
		if len(rest) != 1 {
			return nil, ""
		}
		g := &PolicyGroup{Expr: rest[0].expr()}
		if class == policyClassBool && g.Class() == "" {
			return g, "" // an unknown expression: the writer restores Bool
		}
		return g, class
	default: // Function
		if text["ReturnType"] != class {
			return nil, ""
		}
		f := &PolicyFunction{Name: text["FunctionType"]}
		for _, c := range rest {
			f.Args = append(f.Args, c.expr())
		}
		return f, class
	}
}

// ============================================================
// Writing XML
// ============================================================

// FormatPolicyExpr writes an expression as Microsoft's library does, for a
// condition's Expression. It refuses, with ErrInvalidRequest, a tree the library
// could not read back: a missing operand, an operator or function it does not
// have, a function with the wrong number of arguments, a number that is not one.
// It does not check that the two sides of a comparison are of the same class.
func FormatPolicyExpr(e PolicyExpr) (string, error) {
	xml, err := formatPolicyExpr(e)
	if err != nil {
		return "", invalidf("gosmo: format policy expression: %w", err)
	}
	return xml, nil
}

// formatPolicyExpr is FormatPolicyExpr with its error unprefixed.
func formatPolicyExpr(e PolicyExpr) (string, error) {
	var b strings.Builder
	err := writePolicyExpr(&b, e, "")
	return b.String(), err
}

func writePolicyExpr(b *strings.Builder, e PolicyExpr, indent string) error {
	if err := checkPolicyNode(e); err != nil {
		return err
	}
	b.WriteString(indent)
	var name string
	var operands []PolicyExpr
	field := func(name, value string) {
		b.WriteString(indent)
		b.WriteString("  ")
		if value == "" {
			b.WriteString("<")
			b.WriteString(name)
			b.WriteString(" />\r\n") // <Value></Value> makes the library fail
			return
		}
		b.WriteString("<")
		b.WriteString(name)
		b.WriteString(">")
		b.WriteString(policyXMLText.Replace(value))
		b.WriteString("</")
		b.WriteString(name)
		b.WriteString(">\r\n")
	}
	start := func(element, class string) {
		name = element
		b.WriteString("<")
		b.WriteString(name)
		b.WriteString(">\r\n")
		field("TypeClass", class)
	}
	switch e := e.(type) {
	case *PolicyUnknownExpr:
		b.WriteString(e.XML)
		return nil
	case *PolicyAttribute:
		start("Attribute", e.TypeClass)
		field("Name", e.Name)
	case *PolicyConstant:
		start("Constant", e.Class())
		field("ObjType", e.Type)
		value := e.Value
		if e.Type == "System.String" {
			value = encodePolicyString(value)
		}
		field("Value", value)
	case *PolicyOperator:
		start("Operator", e.Class())
		stored, _ := policyOpType(e.Op)
		field("OpType", stored)
		operands = []PolicyExpr{e.Left, e.Right}
	case *PolicyGroup:
		class := e.Class()
		if class == "" { // an unknown expression
			class = policyClassBool
		}
		start("Group", class)
		operands = []PolicyExpr{e.Expr}
	case *PolicyFunction:
		start("Function", e.Class())
		field("FunctionType", e.Name)
		field("ReturnType", e.Class())
		operands = e.Args
	}
	switch e.(type) {
	case *PolicyOperator, *PolicyGroup, *PolicyFunction:
		field("Count", strconv.Itoa(len(operands)))
	}
	for _, o := range operands {
		if err := writePolicyExpr(b, o, indent+"  "); err != nil {
			return err
		}
		b.WriteString("\r\n")
	}
	b.WriteString(indent)
	b.WriteString("</")
	b.WriteString(name)
	b.WriteString(">")
	return nil
}

// policyXMLText escapes text the way .NET's writer does.
var policyXMLText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\n", "\r\n")

var policyNumber = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

// checkPolicyNode reports what keeps the library from reading the node,
// leaving out the nodes below it. The reader uses it too: whatever is not
// written is not recognized either.
func checkPolicyNode(e PolicyExpr) error {
	switch e := e.(type) {
	case *PolicyOperator:
		if _, ok := policyOpType(e.Op); !ok {
			return invalidf("unknown operator %q", e.Op)
		}
		if e.Left == nil || e.Right == nil {
			return invalidf("operator %s lacks an operand", e.Op)
		}
	case *PolicyGroup:
		if e.Expr == nil {
			return invalidf("empty group")
		}
	case *PolicyAttribute:
		if !isPolicyName(e.Name) {
			return invalidf("invalid property name %q", e.Name)
		}
		if !slices.Contains(policyClasses, e.TypeClass) {
			return invalidf("property %s has unknown type class %q", e.Name, e.TypeClass)
		}
	case *PolicyConstant:
		switch {
		case !isPolicyName(e.Type):
			return invalidf("invalid constant type %q", e.Type)
		case e.Type == "System.String":
			if !utf8.ValidString(e.Value) || strings.ContainsAny(e.Value, "\x00\ufffe\uffff") {
				return invalidf("string %q has a character XML cannot hold", e.Value)
			}
		case e.Class() == policyClassNumeric && strings.HasPrefix(e.Type, "System."):
			if !policyNumber.MatchString(e.Value) {
				return invalidf("%q is not a number", e.Value)
			}
		case !isPolicyName(e.Value): // an enum member or a character
			return invalidf("invalid %s %q", e.Type, e.Value)
		}
	case *PolicyFunction:
		def, ok := policyFunctions[e.Name]
		if !ok {
			return invalidf("unknown function %q", e.Name)
		}
		if def.args >= 0 && len(e.Args) != def.args {
			return invalidf("function %s takes %d arguments, not %d", e.Name, def.args, len(e.Args))
		}
		if slices.Contains(e.Args, nil) {
			return invalidf("function %s lacks an argument", e.Name)
		}
		if e.Class() == "" {
			return invalidf("function %s has no known return type", e.Name)
		}
	case *PolicyUnknownExpr:
		if n, err := parsePolicyXML(e.XML); err != nil {
			return fmt.Errorf("unknown element %s: %w", e.Name, err)
		} else if n.name != e.Name {
			return invalidf("unknown element %s holds %s", e.Name, n.name)
		}
	default:
		return invalidf("no expression")
	}
	return nil
}

// isPolicyName reports whether s can be written as the text of an element and
// read back the same.
func isPolicyName(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.ValidString(s) &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == '\ufffe' || r == '\uffff' })
}

// Microsoft's library writes a control character as the text <?char 13?>, XML
// having no form for most: in a string constant and in a policy file's texts.
var policyCharCode = regexp.MustCompile(`<\?char ([0-9]+)\?>`)

func decodePolicyChars(s string) string {
	return policyCharCode.ReplaceAllStringFunc(s, func(m string) string {
		code, err := strconv.ParseUint(policyCharCode.FindStringSubmatch(m)[1], 10, 16)
		if err != nil || !utf8.ValidRune(rune(code)) {
			return m
		}
		return string(rune(code))
	})
}

func encodePolicyChars(s string) string {
	var b strings.Builder
	// The library writes a string of blanks as it is and then cannot read it,
	// taking the element for an empty one. It does read a character code.
	blank := strings.Trim(s, " \t\n") == ""
	for i, r := range s {
		switch {
		case blank && i == 0,
			unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\u0085':
			fmt.Fprintf(&b, "<?char %d?>", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// A string constant also has its quotes doubled.
func decodePolicyString(s string) string {
	return strings.ReplaceAll(decodePolicyChars(s), "''", "'")
}

func encodePolicyString(s string) string { return escapeSingle(encodePolicyChars(s)) }
