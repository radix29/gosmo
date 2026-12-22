package gosmo

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// policy_result.go reads what an evaluation recorded for one target: the
// condition's expression with the value each element had. It needs no
// connection.

// PolicyResult is an evaluated expression.
type PolicyResult struct {
	// Expr is the expression as evaluated, without the values.
	Expr PolicyExpr
	// Clauses are its comparisons, left to right. An expression that is a bare
	// function has none.
	Clauses []PolicyClauseResult
}

// PolicyClauseResult is one comparison and what it compared.
type PolicyClauseResult struct {
	// Expr is the comparison, a *PolicyOperator unless it holds something
	// ParsePolicyExpr does not recognize.
	Expr PolicyExpr
	// Evaluated is false when no result was recorded for the comparison; Passed
	// then says nothing.
	Evaluated bool
	Passed    bool
	// Actual and Expected are the values of the left and right operand as
	// recorded, a list in parentheses and a date as yyyy-mm-dd hh:mm:ss. Empty
	// when none was.
	Actual, Expected string
}

// ParseResult parses the target's ResultDetail.
func (d *PolicyExecutionDetail) ParseResult() (*PolicyResult, error) {
	return ParsePolicyResult(d.ResultDetail)
}

// ParsePolicyResult parses an evaluated expression as
// PolicyExecutionDetail.ResultDetail holds it. Only text that is not one XML
// element is an error, as for ParsePolicyExpr.
func ParsePolicyResult(s string) (*PolicyResult, error) {
	n, err := parsePolicyXML(s)
	if err != nil {
		return nil, invalidf("gosmo: parse policy result: %w", err)
	}
	return &PolicyResult{Expr: n.withoutResults().expr(), Clauses: n.clauses(nil)}, nil
}

// withoutResults is the element as the condition stores it: a result is two
// elements added to it, ResultObjType and ResultValue.
func (n *policyXMLNode) withoutResults() *policyXMLNode {
	out := *n
	out.children = nil
	for _, c := range n.children {
		if c.name != "ResultObjType" && c.name != "ResultValue" {
			out.children = append(out.children, c.withoutResults())
		}
	}
	return &out
}

func (n *policyXMLNode) child(name string) *policyXMLNode {
	i := slices.IndexFunc(n.children, func(c *policyXMLNode) bool { return c.name == name })
	if i < 0 {
		return nil
	}
	return n.children[i]
}

// clauses appends the comparisons in the element.
func (n *policyXMLNode) clauses(out []PolicyClauseResult) []PolicyClauseResult {
	// The operands are what follows the Count.
	count := slices.IndexFunc(n.children, func(c *policyXMLNode) bool { return c.name == "Count" })
	if count < 0 || n.name != "Operator" && n.name != "Group" {
		return out
	}
	operands := n.children[count+1:]
	op := n.child("OpType")
	if n.name == "Group" || op != nil && (op.text == "AND" || op.text == "OR") {
		for _, c := range operands {
			out = c.clauses(out)
		}
		return out
	}
	r := PolicyClauseResult{Expr: n.withoutResults().expr()}
	if v := n.child("ResultValue"); v != nil {
		r.Evaluated, r.Passed = true, v.text == "True"
	}
	if len(operands) == 2 {
		r.Actual, r.Expected = operands[0].value(), operands[1].value()
	}
	return append(out, r)
}

// value is what an operand evaluated to. A constant has no result: it is its
// own value, and only there are a string's quotes doubled.
func (n *policyXMLNode) value() string {
	if n.name == "Constant" {
		v, typ := n.child("Value"), n.child("ObjType")
		switch {
		case v == nil:
			return ""
		case typ != nil && typ.text == "System.String":
			return decodePolicyString(v.text)
		}
		return v.text
	}
	if v := n.child("ResultValue"); v != nil {
		return v.resultText(n.child("ResultObjType"))
	}
	return ""
}

// resultText is a ResultValue's text. A list's holds a Count, then the type and
// value of each item. typ is the ResultObjType that goes with it, or nil.
func (n *policyXMLNode) resultText(typ *policyXMLNode) string {
	if len(n.children) == 0 {
		if typ != nil && typ.text == "System.DateTime" {
			return policyBinaryDate(n.text)
		}
		return n.text
	}
	var items []string
	for _, c := range n.children {
		switch c.name {
		case "ResultObjType":
			typ = c
		case "ResultValue":
			items = append(items, c.resultText(typ))
		}
	}
	return "(" + strings.Join(items, ", ") + ")"
}

// policyBinaryDate reads a date as the library records it, .NET's
// DateTime.ToBinary: 62 bits of 100 ns since year 1, below 2 bits that say
// whether it is in UTC. GetDate() is; a property's date has no zone.
func policyBinaryDate(s string) string {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return s
	}
	const perSecond, year1 = 10_000_000, -62135596800
	ticks := n & (1<<62 - 1)
	d := time.Unix(ticks/perSecond+year1, ticks%perSecond*100).UTC().Format(policyDisplayTime)
	if n>>62 != 0 {
		d += " UTC"
	}
	return d
}
