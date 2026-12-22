package gosmo

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// policy_eval_expr.go computes a condition's expression, given the values of
// the properties it names (policy_evaluate.go reads them). It needs no
// connection.
//
// The rules are those of Microsoft's policy library (17.0), oddities included:
// a condition must not pass here and fail in SSMS. Its answers are in
// testdata/policy/evaluations.json. The oddities worth knowing:
//
//   - AND and OR compute both sides, so an error in either is the result.
//   - Trailing blanks count in a string comparison; case does as the target's
//     collation says.
//   - A list equals another with the same items in any order, case sensitively.
//   - LIKE takes "\" as an escape. A pattern with an unclosed bracket matches
//     nothing, so NOT LIKE is true for it.
//   - WEEK and QUARTER are not date parts.
//
// One it does not copy: with a combining enum's constant on the left the
// library compares the wrong way round for the first target, and only for it.
//
// Where the library compares strings by .NET's linguistic rules this compares
// letters: 'STRASSE' is not 'straße'. A comparison under an accent-insensitive
// collation that hinges on it is refused, not guessed.

// policyEvalContext is what an expression is computed against: one target.
type policyEvalContext struct {
	// property returns a property's value: nil, int64, float64, string, bool,
	// time.Time, policyGUID, policyEnum or []any.
	property func(name string) (any, error)
	// collation decides whether strings are compared by case.
	collation string
	// now is GetDate().
	now time.Time
}

type policyGUID string

// policyEnum is a member, or a combination of members, of an enum.
type policyEnum struct {
	t     *PolicyPropertyType
	value int64
}

// String is .NET's Enum.ToString: the member's name, a combination's names, or
// the number when there is no name for it.
func (e policyEnum) String() string {
	for _, v := range e.t.EnumValues {
		if v.Value == e.value {
			return v.Name
		}
	}
	if e.t.IsFlags {
		var names []string
		rest := e.value
		for _, v := range slices.Backward(e.t.EnumValues) {
			if v.Value != 0 && rest&v.Value == v.Value {
				names = append(names, v.Name)
				rest &^= v.Value
			}
		}
		if rest == 0 && len(names) > 0 {
			slices.Reverse(names)
			return strings.Join(names, ", ")
		}
	}
	return strconv.FormatInt(e.value, 10)
}

// evaluatePolicyExpr computes e for one target. The result's clauses hold what
// was computed even when it returns an error, which then is the first one met.
func evaluatePolicyExpr(e PolicyExpr, c *policyEvalContext) (bool, *PolicyResult, error) {
	r := &PolicyResult{Expr: e}
	v, err := c.join(e, r)
	return v, r, err
}

// join computes the part of an expression above its comparisons.
func (c *policyEvalContext) join(e PolicyExpr, r *PolicyResult) (bool, error) {
	switch e := e.(type) {
	case *PolicyGroup:
		return c.join(e.Expr, r)
	case *PolicyOperator:
		if e.joins() {
			left, lerr := c.join(e.Left, r)
			right, rerr := c.join(e.Right, r)
			if err := cmp.Or(lerr, rerr); err != nil {
				return false, err
			}
			if e.Op == "AND" {
				return left && right, nil
			}
			return left || right, nil
		}
		clause := PolicyClauseResult{Expr: e}
		left, lerr := c.value(e.Left)
		right, rerr := c.value(e.Right)
		if lerr == nil {
			clause.Actual = policyDisplay(left)
		}
		if rerr == nil {
			clause.Expected = policyDisplay(right)
		}
		err := cmp.Or(lerr, rerr)
		var ok bool
		if err == nil {
			if ok, err = c.compare(e, left, right); err != nil {
				ok = false
			}
		}
		clause.Evaluated, clause.Passed = err == nil, ok
		r.Clauses = append(r.Clauses, clause)
		return ok, err
	}
	v, err := c.value(e)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, invalidf("%s is not a comparison", e.Text())
	}
	return b, nil
}

// value computes an operand.
func (c *policyEvalContext) value(e PolicyExpr) (any, error) {
	switch e := e.(type) {
	case *PolicyGroup:
		return c.value(e.Expr)
	case *PolicyOperator:
		return c.join(e, &PolicyResult{})
	case *PolicyAttribute:
		return c.property(e.Name)
	case *PolicyConstant:
		return policyConstantValue(e)
	case *PolicyFunction:
		return c.call(e)
	}
	return nil, unsupportedf("%s cannot be evaluated", e.Text())
}

func policyConstantValue(k *PolicyConstant) (any, error) {
	switch k.Type {
	case "System.String":
		return k.Value, nil
	case "System.Double", "System.Single", "System.Decimal":
		f, err := strconv.ParseFloat(k.Value, 64)
		if err != nil {
			return nil, invalidf("%q is not a number", k.Value)
		}
		return f, nil
	case "System.Int32", "System.Int64", "System.Int16", "System.Byte":
		n, err := strconv.ParseInt(k.Value, 10, 64)
		if err != nil {
			return nil, invalidf("%q is not a whole number", k.Value)
		}
		return n, nil
	}
	return policyEnumMember(k.Type, k.Value)
}

func policyEnumMember(typ, member string) (any, error) {
	t := policyFacetCatalog().types[typ]
	if t == nil || !t.IsEnum() {
		return nil, unsupportedf("unknown enumeration %s", typ)
	}
	for _, v := range t.EnumValues {
		if v.Name == member {
			return policyEnum{t, v.Value}, nil
		}
	}
	return nil, invalidf("%s has no member %q", typ, member)
}

// ============================================================
// Comparing
// ============================================================

// policyClassOf is the type class of a value.
func policyClassOf(v any) string {
	switch v.(type) {
	case int64, float64, policyEnum:
		return policyClassNumeric
	case string:
		return policyClassString
	case bool:
		return policyClassBool
	case time.Time:
		return "DateTime"
	case policyGUID:
		return "Guid"
	case []any:
		return policyClassArray
	}
	return ""
}

func (c *policyEvalContext) compare(o *PolicyOperator, left, right any) (bool, error) {
	for _, side := range []struct {
		e PolicyExpr
		v any
	}{{o.Left, left}, {o.Right, right}} {
		if side.v == nil {
			return false, fmt.Errorf("%s has no value here", side.e.Text())
		}
	}
	refuse := func() (bool, error) {
		return false, invalidf("%s cannot compare %s with %s", o.Op, policyClassOf(left), policyClassOf(right))
	}

	lEnum, lIsEnum := left.(policyEnum)
	rEnum, rIsEnum := right.(policyEnum)
	if o.Op == "IN" || o.Op == "NOT IN" {
		list, ok := right.([]any)
		if !ok || lIsEnum || policyClassOf(left) != policyClassNumeric && policyClassOf(left) != policyClassString {
			return refuse()
		}
		for _, item := range list {
			var same bool
			var err error
			if s, ok := left.(string); ok {
				same, err = c.sameString(s, policyText(item))
			} else {
				same, err = policySameNumber(left, item)
			}
			if err != nil {
				return false, err
			}
			if same {
				return o.Op == "IN", nil
			}
		}
		return o.Op == "NOT IN", nil
	}

	equality := o.Op == "=" || o.Op == "!="
	// Members that combine: a property has the member it is compared with.
	flags := lIsEnum && lEnum.t.IsFlags || rIsEnum && rEnum.t.IsFlags
	if equality && flags && isPolicyConstant(o.Left) != isPolicyConstant(o.Right) {
		if !lIsEnum || !rIsEnum {
			return refuse()
		}
		have, want := lEnum.value, rEnum.value
		if isPolicyConstant(o.Left) {
			have, want = want, have
		}
		// A member that is 0 is in every value, for the library.
		return (have&want == want) == (o.Op == "="), nil
	}

	if policyClassOf(left) != policyClassOf(right) {
		return refuse()
	}
	order := 0
	switch l := left.(type) {
	case string:
		r := right.(string)
		switch o.Op {
		case "LIKE", "NOT LIKE":
			like, err := c.like(l, r)
			return like == (o.Op == "LIKE"), err
		case "=", "!=":
			same, err := c.sameString(l, r)
			return same == (o.Op == "="), err
		}
		return refuse()
	case bool:
		if !equality {
			return refuse()
		}
		return (l == right.(bool)) == (o.Op == "="), nil
	case policyGUID:
		if !equality {
			return refuse()
		}
		return (l == right.(policyGUID)) == (o.Op == "="), nil
	case []any:
		if !equality {
			return refuse()
		}
		same, err := policySameList(l, right.([]any))
		return same == (o.Op == "="), err
	case time.Time:
		order = l.Compare(right.(time.Time))
	default:
		if !equality && (lIsEnum || rIsEnum) {
			return refuse()
		}
		a, err := policyFloat(left)
		if err != nil {
			return false, err
		}
		b, err := policyFloat(right)
		if err != nil {
			return false, err
		}
		if math.IsNaN(a) || math.IsNaN(b) {
			return o.Op == "!=", nil
		}
		order = cmp.Compare(a, b)
	}
	switch o.Op {
	case "=":
		return order == 0, nil
	case "!=":
		return order != 0, nil
	case "<":
		return order < 0, nil
	case "<=":
		return order <= 0, nil
	case ">":
		return order > 0, nil
	case ">=":
		return order >= 0, nil
	}
	return refuse()
}

// isPolicyConstant reports what the library takes for the constant side of a
// comparison with an enum whose members combine.
func isPolicyConstant(e PolicyExpr) bool {
	switch e := e.(type) {
	case *PolicyConstant:
		return true
	case *PolicyFunction:
		return e.Name == "Enum"
	}
	return false
}

func policySameNumber(a, b any) (bool, error) {
	x, err := policyFloat(a)
	if err != nil {
		return false, err
	}
	y, err := policyFloat(b)
	return x == y, err
}

// sameString compares by case as the collation does. NameKey ignores trailing
// blanks, which count here: a closing character keeps them.
func (c *policyEvalContext) sameString(a, b string) (bool, error) {
	if NameKey(c.collation, a+"|") == NameKey(c.collation, b+"|") {
		return true, nil
	}
	return false, c.checkAccents(a, b)
}

// checkAccents refuses strings an accent-insensitive collation could call the
// same where this does not.
func (c *policyEvalContext) checkAccents(a, b string) error {
	if slices.Contains(strings.Split(strings.ToUpper(c.collation), "_"), "AI") &&
		strings.ContainsFunc(a+b, func(r rune) bool { return r > 0x7f }) {
		return unsupportedf("%q and %q cannot be compared under the accent-insensitive collation %s", a, b, c.collation)
	}
	return nil
}

// policySameList reports whether two lists have the same items, in any order.
// The first one's items decide how: a list of anything but numbers or strings
// is not comparable.
func policySameList(a, b []any) (bool, error) {
	i := slices.IndexFunc(a, func(v any) bool { return v != nil })
	if i < 0 || policyClassOf(a[i]) != policyClassNumeric && policyClassOf(a[i]) != policyClassString {
		return false, invalidf("lists of this kind cannot be compared")
	}
	if len(a) != len(b) {
		return false, nil
	}
	if policyClassOf(a[i]) == policyClassString {
		text := func(list []any) []string {
			out := make([]string, len(list))
			for i, v := range list {
				out[i] = policyText(v)
			}
			slices.Sort(out)
			return out
		}
		return slices.Equal(text(a), text(b)), nil
	}
	var sorted [2][]float64
	for i, list := range [][]any{a, b} {
		for _, v := range list {
			f, err := policyFloat(v)
			if err != nil {
				return false, err
			}
			sorted[i] = append(sorted[i], f)
		}
		slices.Sort(sorted[i])
	}
	return slices.Equal(sorted[0], sorted[1]), nil
}

// like is LIKE, which the library turns into a regular expression.
func (c *policyEvalContext) like(s, pattern string) (bool, error) {
	expr, ok := policyLikeRegexp(pattern)
	if !ok {
		return false, nil
	}
	if CollationIgnoresCase(c.collation) {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return false, unsupportedf("the pattern %q cannot be evaluated", pattern)
	}
	if re.MatchString(s) {
		return true, nil
	}
	return false, c.checkAccents(s, pattern)
}

// policyLikeRegexp is the regular expression the library makes of a LIKE
// pattern; ok is false for an unclosed bracket. Characters it forgets to
// escape, such as "|", keep their meaning in a regular expression.
func policyLikeRegexp(pattern string) (expr string, ok bool) {
	const special = `*.()^$+?`
	p := []rune(strings.ReplaceAll(pattern, "''", "'"))
	var b strings.Builder
	b.WriteString(`\A`)
	escaped, open := false, false
	for i := 0; i < len(p); i++ {
		r, wasEscaped := p[i], escaped
		escaped = false
		switch {
		case r == '\\':
			if wasEscaped {
				b.WriteString(`\\`)
			} else {
				escaped = true
			}
		case r == '%' && !wasEscaped:
			b.WriteString(".*")
		case r == '_' && !wasEscaped:
			b.WriteByte('.')
		case r == '[' && !wasEscaped:
			// [x] is the character x.
			if i+2 < len(p) && p[i+2] == ']' && p[i+1] != '\n' {
				if strings.ContainsRune(`*[].\^$+?`, p[i+1]) {
					b.WriteByte('\\')
				}
				b.WriteRune(p[i+1])
				i += 2
				continue
			}
			b.WriteByte('[')
			if i+1 < len(p) && p[i+1] == '^' {
				b.WriteByte('^')
				i++
			}
			open = true
		case r == ']' && !wasEscaped:
			b.WriteByte(']')
			open = false
		case (r == '[' || r == ']') || strings.ContainsRune(special, r):
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	// .NET's \Z also matches before a last line break.
	b.WriteString(`\n?\z`)
	return b.String(), !open
}

// ============================================================
// Converting
// ============================================================

// policyFloat is .NET's Convert.ToDouble.
func policyFloat(v any) (float64, error) {
	switch v := v.(type) {
	case nil:
		return 0, nil
	case int64:
		return float64(v), nil
	case float64:
		return v, nil
	case policyEnum:
		return float64(v.value), nil
	case bool:
		if v {
			return 1, nil
		}
		return 0, nil
	case string:
		if s := strings.TrimSpace(v); policyNumber.MatchString(s) {
			return strconv.ParseFloat(s, 64)
		}
		return 0, invalidf("%q is not a number", v)
	}
	return 0, invalidf("%s is not a number", policyDisplay(v))
}

// policyInt is .NET's Convert.ToInt64, which rounds a half to the even number.
func policyInt(v any) (int64, error) {
	switch v := v.(type) {
	case int64:
		return v, nil
	case policyEnum:
		return v.value, nil
	}
	f, err := policyFloat(v)
	if err != nil {
		return 0, err
	}
	if f = math.RoundToEven(f); !(f >= -1<<63 && f < 1<<63) {
		return 0, invalidf("%s is out of range", policyDisplay(v))
	}
	return int64(f), nil
}

// policyText is .NET's Convert.ToString in the en-US culture.
func policyText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case policyGUID:
		return string(v)
	case policyEnum:
		return v.String()
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return policyFloatText(v)
	case bool:
		if v {
			return "True"
		}
		return "False"
	case time.Time:
		return v.Format("1/2/2006 3:04:05 PM")
	}
	return "System.Object[]"
}

// policyFloatText is .NET Framework's Double.ToString: 15 digits.
func policyFloatText(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "∞"
	case math.IsInf(f, -1):
		return "-∞"
	case math.IsNaN(f):
		return "NaN"
	case f == 0:
		return "0"
	}
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'E', 14, 64), "E")
	exp, _ := strconv.Atoi(exponent)
	if exp < -4 || exp >= 15 {
		return strings.TrimRight(strings.TrimRight(mantissa, "0"), ".") + "E" + exponent
	}
	s := strconv.FormatFloat(f, 'f', max(14-exp, 0), 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

const policyDisplayTime = "2006-01-02 15:04:05.999"

// policyDisplay is a value as PolicyClauseResult shows it.
func policyDisplay(v any) string {
	switch v := v.(type) {
	case time.Time:
		return v.Format(policyDisplayTime)
	case []any:
		items := make([]string, len(v))
		for i, item := range v {
			items[i] = policyDisplay(item)
		}
		return "(" + strings.Join(items, ", ") + ")"
	}
	return policyText(v)
}

// ============================================================
// Functions
// ============================================================

// policyFunctionArgs are the classes of the arguments of the functions
// evaluated here. A function with any number of arguments has none listed.
var policyFunctionArgs = map[string][]string{
	"IsNull": {"", ""}, "True": {}, "False": {}, "Enum": {policyClassString, policyClassString}, "Guid": {policyClassString},
	"GetDate": {}, "DateTime": {policyClassString}, "DateAdd": {policyClassString, policyClassNumeric, "DateTime"},
	"DatePart": {policyClassString, "DateTime"},
	"Add":      {policyClassNumeric, policyClassNumeric}, "Subtract": {policyClassNumeric, policyClassNumeric},
	"Multiply": {policyClassNumeric, policyClassNumeric}, "Divide": {policyClassNumeric, policyClassNumeric},
	"BitwiseAnd": {policyClassNumeric, policyClassNumeric}, "BitwiseOr": {policyClassNumeric, policyClassNumeric},
	"Power": {policyClassNumeric, policyClassNumeric}, "Mod": {policyClassNumeric, policyClassNumeric},
	"Round": {policyClassNumeric, policyClassNumeric},
	"Len":   {policyClassString}, "String": {""}, "Upper": {policyClassString}, "Lower": {policyClassString},
	"Concatenate": {policyClassString, policyClassString}, "Escape": {policyClassString, policyClassString, policyClassString},
	"Array": nil, "Sum": nil, "Avg": nil, "Count": nil,
}

// call computes a function. The caller has refused ExecuteSql and ExecuteWql.
func (c *policyEvalContext) call(f *PolicyFunction) (any, error) {
	classes, ok := policyFunctionArgs[f.Name]
	if !ok {
		return nil, unsupportedf("%s cannot be evaluated", f.Name)
	}
	if classes != nil && len(f.Args) != len(classes) {
		return nil, invalidf("%s takes %d arguments, not %d", f.Name, len(classes), len(f.Args))
	}
	args := make([]any, len(f.Args))
	listClass := ""
	for i, arg := range f.Args {
		v, err := c.value(arg)
		if err != nil {
			return nil, err
		}
		args[i] = v
		if v == nil {
			continue
		}
		class := policyClassOf(v)
		want := ""
		if classes != nil {
			want = classes[i]
		} else {
			// A list's items are all of the first one's class.
			listClass = cmp.Or(listClass, class)
			want = listClass
		}
		if want != "" && class != want {
			return nil, invalidf("%s got a value of type %s where it takes %s", f.Name, class, want)
		}
	}
	text := func(i int) string { return policyText(args[i]) }

	switch f.Name {
	case "True":
		return true, nil
	case "False":
		return false, nil
	case "Enum":
		return policyEnumMember(text(0), text(1))
	case "Guid":
		return parsePolicyGUID(text(0))
	case "IsNull":
		if args[0] == nil {
			return args[1], nil
		}
		return args[0], nil
	case "Array":
		return args, nil
	case "Count":
		return float64(len(args)), nil
	case "GetDate":
		return c.now, nil
	case "DateTime":
		return parsePolicyDate(text(0))
	case "DateAdd", "DatePart":
		date, _ := args[len(args)-1].(time.Time) // none is .NET's first day, Go's too
		if f.Name == "DatePart" {
			return policyDatePart(text(0), date)
		}
		n, err := policyInt(args[1])
		if err != nil {
			return nil, err
		}
		return policyDateAdd(text(0), n, date)
	case "Len":
		return int64(len(utf16.Encode([]rune(text(0))))), nil
	case "Upper":
		return strings.ToUpper(text(0)), nil
	case "Lower":
		return strings.ToLower(text(0)), nil
	case "String":
		return text(0), nil
	case "Concatenate":
		return text(0) + text(1), nil
	case "Escape":
		if text(1) == "" {
			return nil, invalidf("%s was given nothing to escape", f.Name)
		}
		return strings.ReplaceAll(text(0), text(1), text(2)+text(1)), nil
	case "BitwiseAnd", "BitwiseOr":
		a, err := policyInt(args[0])
		if err != nil {
			return nil, err
		}
		b, err := policyInt(args[1])
		if err != nil {
			return nil, err
		}
		if f.Name == "BitwiseAnd" {
			return a & b, nil
		}
		return a | b, nil
	}

	n := make([]float64, len(args))
	sum := 0.0
	for i, arg := range args {
		v, err := policyFloat(arg)
		if err != nil {
			return nil, err
		}
		n[i] = v
		sum += v
	}
	switch f.Name {
	case "Sum":
		return sum, nil
	case "Avg":
		return sum / float64(len(n)), nil
	case "Add":
		return n[0] + n[1], nil
	case "Subtract":
		return n[0] - n[1], nil
	case "Multiply":
		return n[0] * n[1], nil
	case "Divide":
		return n[0] / n[1], nil
	case "Power":
		return math.Pow(n[0], n[1]), nil
	case "Mod":
		return math.Mod(n[0], n[1]), nil
	default: // Round
		digits := math.RoundToEven(n[1])
		if !(digits >= 0 && digits <= 15) {
			return nil, invalidf("%s takes 0 to 15 digits, not %s", f.Name, policyDisplay(args[1]))
		}
		if math.Abs(n[0]) >= 1e16 {
			return n[0], nil
		}
		scale := math.Pow10(int(digits))
		return math.RoundToEven(n[0]*scale) / scale, nil
	}
}

var policyGUIDText = regexp.MustCompile(`^[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$`)

func parsePolicyGUID(s string) (any, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	if inner, ok := strings.CutPrefix(t, "{"); ok && strings.HasSuffix(inner, "}") {
		t = strings.TrimSuffix(inner, "}")
	} else if inner, ok := strings.CutPrefix(t, "("); ok && strings.HasSuffix(inner, ")") {
		t = strings.TrimSuffix(inner, ")")
	}
	digits := strings.ReplaceAll(t, "-", "")
	if n := strings.Count(t, "-"); !policyGUIDText.MatchString(t) || n != 0 && n != 4 {
		return nil, invalidf("%q is not a GUID", s)
	}
	return policyGUID(digits[:8] + "-" + digits[8:12] + "-" + digits[12:16] + "-" + digits[16:20] + "-" + digits[20:]), nil
}

// parsePolicyDate reads a date the way .NET's invariant culture does, month
// before day, in the forms that say a full date. It refuses the others .NET
// takes: a time alone, a two-digit year, a time zone.
func parsePolicyDate(s string) (any, error) {
	t := strings.Join(strings.Fields(s), " ")
	for _, date := range []string{"2006-1-2", "2006/1/2", "1/2/2006", "1-2-2006",
		"Jan 2, 2006", "January 2, 2006", "Jan 2 2006", "January 2 2006", "2 Jan 2006", "2 January 2006"} {
		for _, clock := range []string{"", " 15:04", " 15:04:05", "T15:04", "T15:04:05", " 3:04 PM", " 3:04:05 PM"} {
			if v, err := time.Parse(date+clock, t); err == nil {
				return v, nil
			}
		}
	}
	return nil, invalidf("%q is not a date that can be read", s)
}

// policyDateUnit maps a date part's names to one.
func policyDateUnit(part string) (string, error) {
	switch strings.ToUpper(part) {
	case "YEAR", "YY", "YYYY":
		return "year", nil
	case "MONTH", "MM", "M":
		return "month", nil
	case "DAYOFYEAR", "DY", "Y":
		return "dayofyear", nil
	case "DAY", "DD", "D":
		return "day", nil
	case "WEEKDAY", "DW":
		return "weekday", nil
	case "HOUR", "HH":
		return "hour", nil
	case "MINUTE", "MI", "N":
		return "minute", nil
	case "SECOND", "SS", "S":
		return "second", nil
	case "MILLISECOND", "MS":
		return "millisecond", nil
	}
	return "", invalidf("%q is not a date part", part)
}

func policyDateAdd(part string, n int64, d time.Time) (any, error) {
	unit, err := policyDateUnit(part)
	if err != nil {
		return nil, err
	}
	if n != int64(int32(n)) {
		return nil, invalidf("DateAdd cannot add %d", n)
	}
	var out time.Time
	switch unit {
	case "year", "month":
		if unit == "year" {
			n *= 12
		}
		// A day the month does not have is its last day.
		first := time.Date(d.Year(), d.Month()+time.Month(n), 1, d.Hour(), d.Minute(), d.Second(), d.Nanosecond(), d.Location())
		last := first.AddDate(0, 1, -1).Day()
		out = first.AddDate(0, 0, min(d.Day(), last)-1)
	case "day", "dayofyear", "weekday":
		out = d.AddDate(0, 0, int(n))
	case "millisecond":
		out = d.Add(time.Duration(n) * time.Millisecond)
	default:
		// Not d.Add: a Duration ends at 292 years.
		seconds := map[string]int64{"hour": 3600, "minute": 60, "second": 1}[unit]
		out = time.Unix(d.Unix()+n*seconds, int64(d.Nanosecond())).In(d.Location())
	}
	if out.Year() < 1 || out.Year() > 9999 {
		return nil, invalidf("adding %d %ss leaves the range of dates", n, unit)
	}
	return out, nil
}

func policyDatePart(part string, d time.Time) (any, error) {
	unit, err := policyDateUnit(part)
	if err != nil {
		return nil, err
	}
	var n int
	switch unit {
	case "year":
		n = d.Year()
	case "month":
		n = int(d.Month())
	case "dayofyear":
		n = d.YearDay()
	case "day":
		n = d.Day()
	case "weekday":
		n = int(d.Weekday()) + 1
	case "hour":
		n = d.Hour()
	case "minute":
		n = d.Minute()
	case "second":
		n = d.Second()
	default:
		n = d.Nanosecond() / int(time.Millisecond)
	}
	return int64(n), nil
}
