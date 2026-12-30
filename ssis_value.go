package gosmo

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
)

// ssis_value.go converts between the text form of an SSIS parameter or
// environment variable value and the sql_variant the catalog stores it in.
// The catalog accepts a value only in a base type its data_type_mapping table
// lists for the SSIS type (Msg 27147 otherwise), so a string cannot stand in
// for an Int32.

// SSISDataTypes are the types a parameter or an environment variable may
// have, as the catalog spells them. Char, DBNull and Object exist in the
// designer but the catalog refuses them.
var SSISDataTypes = []string{
	"Boolean", "Byte", "DateTime", "Decimal", "Double", "Int16", "Int32",
	"Int64", "SByte", "Single", "String", "UInt32", "UInt64",
}

// ssisDataType is name as SSISDataTypes spells it. The catalog takes a type in
// any case and stores it as given: int32 stays int32.
func ssisDataType(name string) string {
	for _, t := range SSISDataTypes {
		if strings.EqualFold(t, name) {
			return t
		}
	}
	return name
}

// ssisMaxString is the longest nvarchar a sql_variant holds.
const ssisMaxString = 4000

var ssisDateLayouts = []string{
	"2006-01-02T15:04:05.9999999", "2006-01-02 15:04:05.9999999",
	"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02",
}

// ssisIntTypes maps an SSIS integer type to its T-SQL type and range.
var ssisIntTypes = map[string]struct {
	sql  string
	bits int
	min  int64
	max  uint64
}{
	"byte":   {"tinyint", 8, 0, 255},
	"sbyte":  {"smallint", 16, -128, 127},
	"int16":  {"smallint", 16, -32768, 32767},
	"int32":  {"int", 32, -2147483648, 2147483647},
	"uint32": {"bigint", 64, 0, 4294967295},
	"int64":  {"bigint", 64, -9223372036854775808, 9223372036854775807},
	// The catalog converts a UInt64 to bigint, so its upper half is out of
	// reach.
	"uint64": {"bigint", 64, 0, 9223372036854775807},
}

// ssisLiteral renders text as the T-SQL expression that stores it as a value
// of the SSIS type dataType. Its errors name the type and never the value,
// which may be a secret.
func ssisLiteral(dataType, text string) (string, error) {
	bad := func() (string, error) { return "", invalidf("the value is not a valid %s", dataType) }
	kind := strings.ToLower(dataType)
	if t, ok := ssisIntTypes[kind]; ok {
		n, ok := new(big.Int).SetString(strings.TrimSpace(text), 10)
		if !ok || n.Cmp(big.NewInt(t.min)) < 0 || n.Cmp(new(big.Int).SetUint64(t.max)) > 0 {
			return bad()
		}
		return "CAST(" + n.String() + " AS " + t.sql + ")", nil
	}
	switch kind {
	case "string":
		if utf16Longer(text, ssisMaxString) {
			return "", invalidf("the value is longer than the %d characters the catalog stores", ssisMaxString)
		}
		return "CAST(" + QuoteLiteral(text) + " AS nvarchar(4000))", nil
	case "boolean":
		b, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(text)))
		if err != nil {
			return bad()
		}
		return fmt.Sprintf("CAST(%d AS bit)", boolToInt(b)), nil
	case "single", "double":
		bits, sqlType := 64, "float"
		if kind == "single" {
			bits, sqlType = 32, "real"
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(text), bits)
		if err != nil || f-f != 0 { // Inf and NaN parse, and T-SQL has neither
			return bad()
		}
		return "CAST(" + strconv.FormatFloat(f, 'e', -1, bits) + " AS " + sqlType + ")", nil
	case "decimal":
		whole, frac, ok := decimalDigits(strings.TrimSpace(text))
		if !ok || whole+frac > 38 {
			return bad()
		}
		return fmt.Sprintf("CAST(%s AS decimal(38, %d))", QuoteLiteral(strings.TrimSpace(text)), frac), nil
	case "datetime":
		for _, layout := range ssisDateLayouts {
			if t, err := time.Parse(layout, strings.TrimSpace(text)); err == nil {
				return "CAST(" + QuoteLiteral(t.Format("2006-01-02T15:04:05.0000000")) + " AS datetime2)", nil
			}
		}
		return bad()
	}
	return "", unsupportedf("the catalog stores no value of type %q", dataType)
}

// decimalDigits counts the digits either side of the point of a plain decimal
// number, or reports that s is not one.
func decimalDigits(s string) (whole, frac int, ok bool) {
	if s != "" && (s[0] == '-' || s[0] == '+') {
		s = s[1:]
	}
	if !strings.ContainsAny(s, "0123456789") {
		return 0, 0, false
	}
	w, f, _ := strings.Cut(s, ".")
	w = strings.TrimLeft(w, "0")
	for _, r := range w + f {
		if r < '0' || r > '9' {
			return 0, 0, false
		}
	}
	return len(w), len(f), true
}

// CheckSSISValue reports whether text is a value the catalog can store as
// the SSIS type dataType: nil, or an error wrapping ErrInvalidRequest or
// ErrUnsupported. It asks the server nothing, and its error never quotes text.
func CheckSSISValue(dataType, text string) error {
	if _, err := ssisLiteral(dataType, text); err != nil {
		return fmt.Errorf("gosmo: %w", err)
	}
	return nil
}

// ssisText is the text form of a value of the SSIS type dataType the catalog
// returned: nil for a NULL, which is a value not set, or a sensitive one the
// catalog does not show. ssisLiteral reads every form it writes.
func ssisText(dataType string, v any) *string {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		return &x
	case []byte: // a decimal
		return new(string(x))
	case bool:
		if x {
			return new("True")
		}
		return new("False")
	case float64:
		return new(ssisFloatText(dataType, x))
	case time.Time:
		return new(x.Format("2006-01-02 15:04:05.9999999"))
	}
	return new(fmt.Sprint(v))
}

// ssisFloatText writes f as a person would: an exponent only for a magnitude
// that needs one, and never for a Decimal, which ssisLiteral reads without. The
// driver returns the real in a sql_variant as a float64, so a Single is rounded
// back to its own digits: 0.1, not 0.10000000149011612.
func ssisFloatText(dataType string, f float64) string {
	bits := 64
	if strings.EqualFold(dataType, "Single") {
		bits = 32
	}
	format := byte('g')
	if abs := math.Abs(f); strings.EqualFold(dataType, "Decimal") || abs >= 1e-5 && abs < 1e15 {
		format = 'f'
	}
	return strconv.FormatFloat(f, format, -1, bits)
}
