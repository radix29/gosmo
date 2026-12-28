package gosmo

import (
	"errors"
	"testing"
)

func TestValueLiteral(t *testing.T) {
	for _, tc := range []struct{ typ, text, want string }{
		{"bit", "1", "1"},
		{"bigint", "-9223372036854775808", "-9223372036854775808"},
		{"decimal(18,2)", "-3.25", "-3.25"},
		{"MONEY", "12.50", "12.50"},
		{"float", "1.5", "1.5000000000000000E+00"},
		{"real", "0.1", "1.0000000000000001E-01"},
		{"date", "2024-03-05", "'2024-03-05'"},
		{"time(7)", "10:11:12.1234567", "'10:11:12.1234567'"},
		{"datetime", "2024-03-05 10:11:12.123", "'2024-03-05T10:11:12.123'"},
		{"smalldatetime", "2024-03-05 10:11:00", "'2024-03-05T10:11:00'"},
		{"datetimeoffset(3)", "2024-03-05 10:11:12.123 -07:00", "'2024-03-05T10:11:12.123-07:00'"},
		{"uniqueidentifier", "6F9619FF-8B86-D011-B42D-00C04FC964FF", "'6F9619FF-8B86-D011-B42D-00C04FC964FF'"},
		{"varchar(50)", "O'Neil", "'O''Neil'"},
		{"varchar(50)", "é", "N'é'"},
		{"varchar(50)", "a\nb", "N'a' + NCHAR(10) + N'b'"},
		{"varchar(50)", "$(x)", "N'$' + N'(x)'"},
		{"nvarchar(max)", "a", "N'a'"},
		{"nvarchar(50)", "", "N''"},
		{"sql_variant", "5", "N'5'"},
		{"", "0x1F", "N'0x1F'"},
		{"xml", "<a> </a>", "CONVERT(xml, N'<a> </a>', 1)"},
		{"varbinary(max)", "0x00ff", "0x00FF"},
		{"binary(2)", "0x", "0x"},
		{"hierarchyid", "0x58", "0x58"},
	} {
		if got, err := ValueLiteral(tc.typ, tc.text); got != tc.want || err != nil {
			t.Errorf("%s %q: %s, %v; want %s", tc.typ, tc.text, got, err, tc.want)
		}
	}
	for _, tc := range [][2]string{{"int", "1; DROP TABLE t"}, {"decimal(9,2)", "1)"}, {"float", "x"}, {"varbinary(8)", "0x1G"}, {"geometry", "POINT"}} {
		if got, err := ValueLiteral(tc[0], tc[1]); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s %q: %s, %v; want ErrInvalidRequest", tc[0], tc[1], got, err)
		}
	}
}
