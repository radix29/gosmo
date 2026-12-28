package gosmo

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
)

// ValueLiteral renders one non-NULL value of a query's result as a T-SQL
// expression, from its column's declared type ("decimal(18,2)", in any case)
// and its text as a results grid shows it: digits for a number (a bit's are 0
// and 1), "2006-01-02 15:04:05.000" for a date or time with a datetimeoffset's
// offset after a space, 0x… for binary and CLR types. An unknown type, "" or
// sql_variant (whose base type the text does not carry), is text.
//
// The literals are Scripter.ScriptData's, so those of one column can share the
// VALUES list of an INSERT, and no DATEFORMAT or LANGUAGE setting changes what
// a date means. A char, varchar or text value of plain ASCII is '…' rather than N'…',
// so a comparison with it does not convert the column. Text that is not a
// value of its type is refused with ErrInvalidRequest.
func ValueLiteral(columnType, text string) (string, error) {
	base, _, _ := strings.Cut(strings.ToLower(columnType), "(")
	base = strings.TrimSpace(base)
	refused := func() (string, error) {
		return "", invalidf("gosmo: value literal: %q is not a %s value", text, base)
	}
	switch base {
	case "bit", "tinyint", "smallint", "int", "bigint":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return refused()
		}
		return strconv.FormatInt(n, 10), nil
	case "decimal", "numeric", "money", "smallmoney":
		if lit, err := numberLiteral(text); err == nil {
			return lit, nil
		}
		return refused()
	case "float", "real":
		v, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return refused()
		}
		lit, err := floatDataLiteral(v)
		if err != nil {
			return "", fmt.Errorf("gosmo: value literal: %w", err)
		}
		return lit, nil
	case "datetime", "smalldatetime", "datetime2", "datetimeoffset":
		date, clock, _ := strings.Cut(text, " ")
		if clock == "" {
			return QuoteAnsiLiteral(text), nil
		}
		return QuoteAnsiLiteral(date + "T" + strings.ReplaceAll(clock, " ", "")), nil
	case "date", "time", "uniqueidentifier":
		return QuoteAnsiLiteral(text), nil
	case "char", "varchar", "text":
		if plainASCII(text) {
			return QuoteAnsiLiteral(text), nil
		}
		return textLiteral(utf16.Encode([]rune(text))), nil
	case "", "nchar", "nvarchar", "ntext", "sysname", "sql_variant", "json", "vector":
		return textLiteral(utf16.Encode([]rune(text))), nil
	case "xml":
		return "CONVERT(xml, " + textLiteral(utf16.Encode([]rune(text))) + ", 1)", nil
	}
	// binary, varbinary, image and the CLR types, which convert from binary.
	digits, ok := strings.CutPrefix(text, "0x")
	b, err := hex.DecodeString(digits)
	if !ok || err != nil {
		return refused()
	}
	return binaryLiteral(b), nil
}

// plainASCII reports text textLiteral would write as one raw literal and any
// code page holds.
func plainASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' && r != '\t' || r > '~' }) &&
		!strings.Contains(s, "$(")
}
