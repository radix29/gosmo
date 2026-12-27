package gosmo

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// ============================================================
// Scripter — a column's values as T-SQL literals
// ============================================================

// dataColumn is one column a data script writes: what is selected for it, and
// how a row's selected values become a literal.
//
// The literals of one INSERT form a table value constructor, whose column
// types the server derives from every row together, so each column's literals
// must agree on a type that loses nothing: decimal text always carries the
// column's scale (bare literals of mixed scales are unified, and round past
// 38 digits), and everything the server parses from text is a string in every
// row. Dates are ISO 8601 with the T, which no DATEFORMAT or LANGUAGE changes.
// Text comes as its UTF-16 code units, not as the driver's string: the driver
// replaces a lone surrogate, and decodes a varchar by its own code page tables
// rather than the server's.
type dataColumn struct {
	name string
	// base is the system type under any alias; clrType is the quoted name of
	// a CLR type, "" otherwise.
	base, clrType string
	float16       bool // a vector's base type
	identity      bool
}

// exprs is what to SELECT for c, one or more expressions.
func (c dataColumn) exprs() []string {
	q := QuoteName(c.name)
	if c.clrType != "" {
		return []string{"CONVERT(varbinary(max), " + q + ")"}
	}
	switch c.base {
	case "bit", "tinyint", "smallint", "int", "bigint", "float", "real":
		return []string{q}
	case "decimal", "numeric":
		return []string{"CONVERT(varchar(50), " + q + ")"}
	case "money", "smallmoney":
		return []string{"CONVERT(varchar(50), " + q + ", 2)"}
	case "date", "time", "datetime", "smalldatetime", "datetime2", "datetimeoffset":
		return []string{"CONVERT(varchar(50), " + q + ", 126)"}
	case "uniqueidentifier":
		return []string{"CONVERT(varchar(50), " + q + ")"}
	case "binary", "varbinary", "image":
		return []string{"CONVERT(varbinary(max), " + q + ")"}
	case "vector":
		if c.float16 {
			return []string{"CONVERT(varchar(max), " + q + ")"}
		}
		return []string{"CONVERT(varchar(max), " + q + ")", "CONVERT(varchar(max), CONVERT(json, " + q + "))"}
	case "sql_variant":
		return variantExprs(q)
	case "char", "varchar", "text", "nchar", "nvarchar", "ntext", "xml", "json":
		return []string{"CONVERT(varbinary(max), CONVERT(nvarchar(max), " + q + "))"}
	}
	return nil
}

// variantExprs selects a sql_variant: its base type, precision, scale, length
// in bytes and collation, then the value as text exact for that type.
func variantExprs(q string) []string {
	prop := func(name string) string {
		return "CONVERT(int, SQL_VARIANT_PROPERTY(" + q + ", '" + name + "'))"
	}
	text := func(typ, style string) string {
		return " THEN CONVERT(nvarchar(max), CONVERT(" + typ + ", " + q + ")" + style + ")"
	}
	var sb strings.Builder
	sb.WriteString("CONVERT(varbinary(max), CASE CONVERT(sysname, SQL_VARIANT_PROPERTY(")
	sb.WriteString(q)
	sb.WriteString(", 'BaseType'))")
	for _, t := range []string{"date", "time", "datetime", "smalldatetime", "datetime2", "datetimeoffset"} {
		sb.WriteString(" WHEN '")
		sb.WriteString(t)
		sb.WriteString("'")
		sb.WriteString(text(t, ", 126"))
	}
	for _, t := range []string{"money", "smallmoney"} {
		sb.WriteString(" WHEN '")
		sb.WriteString(t)
		sb.WriteString("'")
		sb.WriteString(text(t, ", 2"))
	}
	// Style 3 is 17 digits, enough for any float; a real is widened first.
	for _, t := range []string{"float", "real"} {
		sb.WriteString(" WHEN '")
		sb.WriteString(t)
		sb.WriteString("'")
		sb.WriteString(text("float", ", 3"))
	}
	for _, t := range []string{"binary", "varbinary"} {
		sb.WriteString(" WHEN '")
		sb.WriteString(t)
		sb.WriteString("'")
		sb.WriteString(text("varbinary(8000)", ", 1"))
	}
	sb.WriteString(" ELSE CONVERT(nvarchar(max), ")
	sb.WriteString(q)
	sb.WriteString(") END)")
	return []string{
		"CONVERT(nvarchar(128), SQL_VARIANT_PROPERTY(" + q + ", 'BaseType'))",
		prop("Precision"), prop("Scale"), prop("MaxLength"),
		"CONVERT(nvarchar(128), SQL_VARIANT_PROPERTY(" + q + ", 'Collation'))",
		sb.String(),
	}
}

// literal renders the values exprs selected for one row.
func (c dataColumn) literal(vals []any) (string, error) {
	if vals[0] == nil {
		return "NULL", nil
	}
	if c.clrType != "" {
		b, err := asBytes(vals[0])
		return "CAST(" + binaryLiteral(b) + " AS " + c.clrType + ")", err
	}
	switch c.base {
	case "bit", "tinyint", "smallint", "int", "bigint":
		switch v := vals[0].(type) {
		case bool:
			if v {
				return "1", nil
			}
			return "0", nil
		case int64:
			return strconv.FormatInt(v, 10), nil
		}
	case "float", "real":
		if v, ok := vals[0].(float64); ok {
			return floatDataLiteral(v)
		}
	case "decimal", "numeric", "money", "smallmoney":
		return numberLiteral(asText(vals[0]))
	case "date", "time", "datetime", "smalldatetime", "datetime2", "datetimeoffset", "uniqueidentifier":
		return "'" + escapeSingle(asText(vals[0])) + "'", nil
	case "binary", "varbinary", "image":
		b, err := asBytes(vals[0])
		return binaryLiteral(b), err
	case "vector":
		precise := ""
		if len(vals) > 1 {
			precise = asText(vals[1])
		}
		return vectorLiteral(asText(vals[0]), precise)
	case "sql_variant":
		return variantLiteral(vals)
	case "char", "varchar", "text", "nchar", "nvarchar", "ntext", "json", "xml":
		b, err := asBytes(vals[0])
		if err != nil {
			return "", err
		}
		lit := textLiteral(utf16Units(b))
		if c.base == "xml" {
			// Style 1 keeps white space the server would otherwise drop.
			lit = "CONVERT(xml, " + lit + ", 1)"
		}
		return lit, nil
	}
	return "", fmt.Errorf("unexpected %T value for a %s column", vals[0], c.base)
}

func asText(v any) string {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return fmt.Sprint(v)
}

func asBytes(v any) ([]byte, error) {
	if b, ok := v.([]byte); ok {
		return b, nil
	}
	return nil, fmt.Errorf("unexpected %T value for binary data", v)
}

// numberLiteral passes the server's own decimal text through, checked: it is
// written into the script unquoted.
func numberLiteral(s string) (string, error) {
	if s == "" || strings.Trim(s, "0123456789.-") != "" {
		return "", fmt.Errorf("unexpected number %q", s)
	}
	return s, nil
}

// floatDataLiteral is v with the 17 digits that identify a double. A subnormal is
// a product: SQL Server reads its literal as 0, with only a warning, while the
// product of these two is exact.
func floatDataLiteral(v float64) (string, error) {
	const smallestNormal = 0x1p-1022
	switch {
	case math.IsNaN(v) || math.IsInf(v, 0):
		return "", unsupportedf("the float value %v has no T-SQL literal", v)
	case v != 0 && math.Abs(v) < smallestNormal:
		return strconv.FormatFloat(v/smallestNormal, 'E', 16, 64) + " * 2.2250738585072014E-308", nil
	}
	return strconv.FormatFloat(v, 'E', 16, 64), nil
}

// vectorLiteral renders a vector from the server's two texts of it. The
// conversion to varchar keeps 8 significant digits, one short of what a
// float32 needs (1000.00006 came back as 1000.0001); the one to json keeps 10
// decimals, which is exact for a component of at least 0.01. So the larger
// components come from json and the rest from varchar.
func vectorLiteral(text, precise string) (string, error) {
	var a, b []float64
	if err := json.Unmarshal([]byte(text), &a); err != nil {
		return "", fmt.Errorf("read a vector: %w", err)
	}
	if precise != "" {
		if err := json.Unmarshal([]byte(precise), &b); err != nil {
			return "", fmt.Errorf("read a vector: %w", err)
		}
	}
	parts := make([]string, len(a))
	for i, v := range a {
		if len(b) == len(a) && math.Abs(b[i]) >= 0.01 {
			v = b[i]
		}
		parts[i] = strconv.FormatFloat(float64(float32(v)), 'g', -1, 32)
	}
	return "N'[" + strings.Join(parts, ",") + "]'", nil
}

// variantLiteral renders variantExprs' values: a CAST to the base type, so the
// variant keeps it, and to sql_variant, so rows of different types do not
// convert each other.
func variantLiteral(vals []any) (string, error) {
	base := strings.ToLower(asText(vals[0]))
	num := func(i int) int64 { n, _ := vals[i].(int64); return n }
	raw, err := asBytes(vals[5])
	if err != nil {
		return "", err
	}
	units := utf16Units(raw)
	text := string(utf16.Decode(units))
	var lit, typ string
	switch base {
	case "bit", "tinyint", "smallint", "int", "bigint", "money", "smallmoney":
		typ = base
		lit, err = numberLiteral(text)
	case "decimal", "numeric":
		typ = fmt.Sprintf("%s(%d,%d)", base, num(1), num(2))
		lit, err = numberLiteral(text)
	case "float", "real":
		typ = base
		var f float64
		if f, err = strconv.ParseFloat(text, 64); err == nil {
			lit, err = floatDataLiteral(f)
		}
	case "date", "datetime", "smalldatetime", "uniqueidentifier":
		typ, lit = base, "'"+escapeSingle(text)+"'"
	case "time", "datetime2", "datetimeoffset":
		typ, lit = fmt.Sprintf("%s(%d)", base, num(2)), "'"+escapeSingle(text)+"'"
	case "binary", "varbinary":
		if !strings.HasPrefix(text, "0x") || strings.Trim(text[2:], "0123456789ABCDEFabcdef") != "" {
			return "", fmt.Errorf("unexpected binary %q in a sql_variant", text)
		}
		typ, lit = fmt.Sprintf("%s(%d)", base, max(num(3), 1)), text
	case "char", "varchar", "nchar", "nvarchar":
		n := num(3)
		if base[0] == 'n' {
			n /= 2
		}
		typ, lit = fmt.Sprintf("%s(%d)", base, max(n, 1)), textLiteral(units)
		if coll := asText(vals[4]); vals[4] != nil {
			if strings.Trim(coll, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_") != "" {
				return "", fmt.Errorf("unexpected collation %q in a sql_variant", coll)
			}
			lit = "(" + lit + ") COLLATE " + coll
		}
	default:
		return "", unsupportedf("a sql_variant of type %q cannot be scripted", base)
	}
	if err != nil {
		return "", err
	}
	return "CAST(CAST(" + lit + " AS " + typ + ") AS sql_variant)", nil
}

func utf16Units(b []byte) []uint16 {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return u
}

// maxTextTerms bounds the concatenation textLiteral writes: the server limits
// how deep an expression nests.
const maxTextTerms = 40

// textLiteral renders UTF-16 text as one nvarchar expression on one line.
//
// A line break or another control character is an NCHAR term, never raw: an
// editor or a transfer may rewrite a line ending inside the literal, a line
// "GO" in it ends the batch for some tools, and T-SQL drops a backslash with
// the line break after it. "$(" is split, because sqlcmd substitutes a
// variable even inside a literal. Text needing too many terms, or holding a
// lone surrogate, which a UTF-8 file cannot, is written as its bytes.
func textLiteral(u []uint16) string {
	var sb strings.Builder
	sb.Grow(len(u) + 8)
	terms := 0
	open := false
	startTerm := func() {
		if terms++; terms > 1 {
			sb.WriteString(" + ")
		}
	}
	openText := func() {
		if !open {
			startTerm()
			sb.WriteString("N'")
			open = true
		}
	}
	closeText := func() {
		if open {
			sb.WriteByte('\'')
			open = false
		}
	}
	for i := 0; i < len(u); i++ {
		if terms > maxTextTerms {
			return textBytesLiteral(u)
		}
		r := rune(u[i])
		switch {
		case utf16.IsSurrogate(r):
			if i+1 == len(u) {
				return textBytesLiteral(u)
			}
			pair := utf16.DecodeRune(r, rune(u[i+1]))
			if pair == utf8.RuneError {
				return textBytesLiteral(u)
			}
			openText()
			sb.WriteRune(pair)
			i++
		case r < ' ' && r != '\t', r >= 0x7f && r <= 0x9f, r == 0x2028, r == 0x2029, r == 0xfeff, r >= 0xfffe:
			closeText()
			startTerm()
			fmt.Fprintf(&sb, "NCHAR(%d)", r)
		case r == '\'':
			openText()
			sb.WriteString("''")
		case r == '$' && i+1 < len(u) && u[i+1] == '(':
			openText()
			sb.WriteByte('$')
			closeText()
		default:
			openText()
			sb.WriteRune(r)
		}
	}
	closeText()
	switch {
	case terms == 0:
		return "N''"
	case terms > 1 && len(u) > 4000:
		// Without a max operand the concatenation is cut at 8,000 bytes.
		return "CAST(N'' AS nvarchar(max)) + " + sb.String()
	}
	return sb.String()
}

func textBytesLiteral(u []uint16) string {
	b := make([]byte, 0, 2*len(u))
	for _, c := range u {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return "CAST(" + binaryLiteral(b) + " AS nvarchar(max))"
}
