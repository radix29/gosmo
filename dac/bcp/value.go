package bcp

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Text is UTF-16, little-endian, as all text is in the data whatever its
// collation. It can hold half a surrogate pair, which a Go string cannot.
type Text []byte

// NewText encodes a string, which must be valid UTF-8.
func NewText(s string) (Text, error) {
	if !utf8.ValidString(s) {
		return nil, fmt.Errorf("bcp: %w: text that is not UTF-8", ErrValue)
	}
	t := make(Text, 0, 2*len(s))
	for _, r := range s {
		if r1, r2 := utf16.EncodeRune(r); r1 != utf8.RuneError {
			t = binary.LittleEndian.AppendUint16(t, uint16(r1))
			r = r2
		}
		t = binary.LittleEndian.AppendUint16(t, uint16(r))
	}
	return t, nil
}

// String decodes t. Half a surrogate pair becomes U+FFFD.
func (t Text) String() string {
	u := make([]uint16, len(t)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(t[2*i:])
	}
	return string(utf16.Decode(u))
}

// Money is a money or smallmoney in units of 0.0001.
type Money int64

func (m Money) String() string {
	sign, u := "", uint64(m)
	if m < 0 {
		sign, u = "-", -u
	}
	return fmt.Sprintf("%s%d.%04d", sign, u/10000, u%10000)
}

// Decimal is a decimal or numeric: Hi and Lo are the digits as one whole number,
// Scale of them after the point.
type Decimal struct {
	Precision, Scale int
	Negative         bool
	Hi, Lo           uint64
}

func (d Decimal) String() string {
	n := new(big.Int).SetUint64(d.Hi)
	n.Lsh(n, 64).Or(n, new(big.Int).SetUint64(d.Lo))
	s := n.String()
	if len(s) <= d.Scale {
		s = strings.Repeat("0", d.Scale-len(s)+1) + s
	}
	if d.Scale > 0 {
		s = s[:len(s)-d.Scale] + "." + s[len(s)-d.Scale:]
	}
	if d.Negative {
		s = "-" + s
	}
	return s
}

// ParseDecimal reads a number such as "-12.50" as a decimal(precision, scale).
// It refuses one that would have to be rounded.
func ParseDecimal(s string, precision, scale int) (Decimal, error) {
	d := Decimal{Precision: precision, Scale: scale}
	fail := func() (Decimal, error) {
		return Decimal{}, fmt.Errorf("bcp: %w: %q as decimal(%d,%d)", ErrValue, s, precision, scale)
	}
	if precision < 1 || precision > maxPrecision || scale < 0 || scale > precision {
		return fail()
	}
	digits := strings.TrimPrefix(s, "-")
	d.Negative = digits != s
	whole, frac, _ := strings.Cut(digits, ".")
	frac = strings.TrimRight(frac, "0")
	if whole == "" && !strings.ContainsAny(digits, "0123456789") || len(frac) > scale {
		return fail()
	}
	for _, r := range whole + frac + strings.Repeat("0", scale-len(frac)) {
		if r < '0' || r > '9' || !d.addDigit(uint64(r-'0')) {
			return fail()
		}
	}
	if d.tooLong() {
		return fail()
	}
	if d.Hi|d.Lo == 0 {
		d.Negative = false
	}
	return d, nil
}

const maxPrecision = 38

// addDigit multiplies by ten and adds n; false when that is over 128 bits.
func (d *Decimal) addDigit(n uint64) bool {
	carry, lo := bits.Mul64(d.Lo, 10)
	over, hi := bits.Mul64(d.Hi, 10)
	lo, c := bits.Add64(lo, n, 0)
	hi, c = bits.Add64(hi, carry, c)
	d.Hi, d.Lo = hi, lo
	return over == 0 && c == 0
}

// powers holds 10ⁿ for every precision.
var powers = func() (p [maxPrecision + 1]Decimal) {
	p[0].Lo = 1
	for i := 1; i < len(p); i++ {
		p[i] = p[i-1]
		p[i].addDigit(0)
	}
	return p
}()

// tooLong reports whether d has more digits than its precision.
func (d *Decimal) tooLong() bool {
	p := &powers[d.Precision]
	return d.Hi > p.Hi || d.Hi == p.Hi && d.Lo >= p.Lo
}

func getDecimal(b []byte, precision, scale int) (Decimal, error) {
	d := Decimal{Precision: precision, Scale: scale, Negative: b[0] == 0,
		Lo: binary.LittleEndian.Uint64(b[1:]), Hi: binary.LittleEndian.Uint64(b[9:])}
	if precision < 1 || precision > maxPrecision || scale > precision || b[0] > 1 || d.tooLong() {
		return d, fmt.Errorf("a decimal(%d,%d) of % x", precision, scale, b)
	}
	return d, nil
}

func (d Decimal) put() []byte {
	b := make([]byte, 17)
	if !d.Negative {
		b[0] = 1
	}
	binary.LittleEndian.PutUint64(b[1:], d.Lo)
	binary.LittleEndian.PutUint64(b[9:], d.Hi)
	return b
}

// GUID is a uniqueidentifier in the server's byte order.
type GUID [16]byte

// guidOrder is the place of each byte in the text form.
var guidOrder = [16]int{3, 2, 1, 0, 5, 4, 7, 6, 8, 9, 10, 11, 12, 13, 14, 15}

func (g GUID) String() string {
	var t [16]byte
	for i, j := range guidOrder {
		t[i] = g[j]
	}
	return fmt.Sprintf("%X-%X-%X-%X-%X", t[:4], t[4:6], t[6:8], t[8:10], t[10:])
}

// ParseGUID reads the form that [GUID.String] gives, in either case.
func ParseGUID(s string) (GUID, error) {
	var g GUID
	if len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' {
		if t, err := hex.DecodeString(s[:8] + s[9:13] + s[14:18] + s[19:23] + s[24:]); err == nil {
			for i, j := range guidOrder {
				g[j] = t[i]
			}
			return g, nil
		}
	}
	return g, fmt.Errorf("bcp: %w: %q is not a GUID", ErrValue, s)
}

// conversion is what a type's bytes mean. check, or get without one, refuses
// bytes that are no value of the type; put refuses a Go value that is none.
type conversion struct {
	size  int // of every value, 0 when it varies
	text  bool
	check func(c *column, b []byte) error
	get   func(c *column, b []byte) (any, error)
	put   func(c *column, v any) ([]byte, error)
}

var conversions map[string]*conversion

func init() { // a sql_variant holds values of the other types
	text := &conversion{text: true, get: getText, put: putText}
	raw := &conversion{get: getBytes, put: putBytes}
	decimal := &conversion{size: 19, check: checked(getDecimalColumn), get: getDecimalColumn, put: putDecimalColumn}
	conversions = map[string]*conversion{
		"tinyint":  integer(1, 0, math.MaxUint8),
		"smallint": integer(2, math.MinInt16, math.MaxInt16),
		"int":      integer(4, math.MinInt32, math.MaxInt32),
		"bigint":   integer(8, math.MinInt64, math.MaxInt64),
		"bit":      {size: 1, check: checked(getBit), get: getBit, put: putBit},
		"real":     {size: 4, get: getReal, put: putReal},
		"float":    {size: 8, get: getFloat, put: putFloat},
		"money":    {size: 8, get: getMoney, put: putMoney}, "smallmoney": {size: 4, get: getSmallMoney, put: putSmallMoney},
		"decimal": decimal, "numeric": decimal,
		"uniqueidentifier": {size: 16, get: getGUID, put: putGUID},
		"date":             moment(3, getDate, putDate),
		"datetime2":        moment(8, getDateTime2, putDateTime2),
		"datetimeoffset":   moment(10, getDateTimeOffset, putDateTimeOffset),
		"datetime":         moment(8, getDateTime, putDateTime),
		"smalldatetime":    moment(4, getSmallDateTime, putSmallDateTime),
		"time":             {size: 5, check: checked(getTime), get: getTime, put: putTime},
		"char":             text, "nchar": text, "varchar": text, "nvarchar": text, "sysname": text,
		"text": text, "ntext": text, "xml": text, "json": text, "vector": text,
		"binary": raw, "varbinary": raw, "image": raw, "rowversion": raw, "timestamp": raw,
		"geometry": raw, "geography": raw, "hierarchyid": raw,
		"sql_variant": {check: checked(getVariant), get: getVariant, put: putVariant},
	}
}

func checked(get func(*column, []byte) (any, error)) func(*column, []byte) error {
	return func(c *column, b []byte) error {
		_, err := get(c, b)
		return err
	}
}

// Decode gives a value of column i as a Go value, nil for NULL:
//
//	tinyint, smallint, int, bigint             int64
//	bit                                        bool
//	real, float                                float32, float64
//	money, smallmoney                          Money
//	decimal, numeric                           Decimal
//	uniqueidentifier                           GUID
//	date, datetime2, datetime, smalldatetime   time.Time in UTC
//	datetimeoffset                             time.Time at its offset
//	time                                       time.Duration since midnight
//	character types, xml, json, vector         Text
//	binary types, rowversion, CLR types        []byte
//	sql_variant                                Variant
//
// A datetime counts 1/300 s; as the server shows it, it is rounded to the
// millisecond. Text and []byte share the memory of v.
func (l *Layout) Decode(i int, v Value) (any, error) {
	if v.Null {
		return nil, nil
	}
	c := &l.cols[i]
	err := c.checkSize(int64(len(v.Data)))
	var out any
	if err == nil {
		out, err = c.conv.get(c, v.Data)
	}
	if err != nil {
		return nil, fmt.Errorf("bcp: column %q: %w: %w", c.Name, ErrFormat, err)
	}
	return out, nil
}

// Encode is the reverse of [Layout.Decode] and takes the same types; for text a
// string too. It refuses a value that the column cannot hold exactly, but does
// not pad char, nchar and binary. The scale of a time is not checked, since the
// data always has seven digits.
func (l *Layout) Encode(i int, v any) (Value, error) {
	c := &l.cols[i]
	if v == nil {
		if !c.Nullable {
			return Value{}, fmt.Errorf("bcp: column %q: %w: NULL in a NOT NULL column", c.Name, ErrValue)
		}
		return Value{Null: true}, nil
	}
	b, err := c.conv.put(c, v)
	if err == nil {
		err = c.check(b)
	}
	if err != nil {
		return Value{}, fmt.Errorf("bcp: column %q: %w: %w", c.Name, ErrValue, err)
	}
	return Value{Data: b}, nil
}

// as is v as a T, or an error that names the type.
func as[T any](c *column, v any) (T, error) {
	x, ok := v.(T)
	if !ok {
		return x, fmt.Errorf("a %T for a column of type %s", v, c.Type)
	}
	return x, nil
}

func integer(size int, least, most int64) *conversion {
	return &conversion{size: size,
		get: func(_ *column, b []byte) (any, error) {
			var p [8]byte
			copy(p[:], b)
			n := int64(binary.LittleEndian.Uint64(p[:]))
			if least < 0 { // sign-extend
				shift := 64 - 8*size
				n = n << shift >> shift
			}
			return n, nil
		},
		put: func(c *column, v any) ([]byte, error) {
			n, err := as[int64](c, v)
			if err == nil && (n < least || n > most) {
				err = errors.New(strconv.FormatInt(n, 10) + " is out of range")
			}
			if err != nil {
				return nil, err
			}
			return binary.LittleEndian.AppendUint64(nil, uint64(n))[:size], nil
		},
	}
}

func getBit(_ *column, b []byte) (any, error) {
	if b[0] > 1 {
		return nil, fmt.Errorf("a bit of %d", b[0])
	}
	return b[0] == 1, nil
}

func putBit(c *column, v any) ([]byte, error) {
	on, err := as[bool](c, v)
	if on {
		return []byte{1}, err
	}
	return []byte{0}, err
}

func getReal(_ *column, b []byte) (any, error) {
	return math.Float32frombits(binary.LittleEndian.Uint32(b)), nil
}

func putReal(c *column, v any) ([]byte, error) {
	f, err := as[float32](c, v)
	return binary.LittleEndian.AppendUint32(nil, math.Float32bits(f)), err
}

func getFloat(_ *column, b []byte) (any, error) {
	return math.Float64frombits(binary.LittleEndian.Uint64(b)), nil
}

func putFloat(c *column, v any) ([]byte, error) {
	f, err := as[float64](c, v)
	return binary.LittleEndian.AppendUint64(nil, math.Float64bits(f)), err
}

// getMoney reads the high half first.
func getMoney(_ *column, b []byte) (any, error) {
	return Money(uint64(binary.LittleEndian.Uint32(b))<<32 | uint64(binary.LittleEndian.Uint32(b[4:]))), nil
}

func putMoney(c *column, v any) ([]byte, error) {
	m, err := as[Money](c, v)
	return binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, uint32(uint64(m)>>32)), uint32(m)), err
}

func getSmallMoney(_ *column, b []byte) (any, error) {
	return Money(int32(binary.LittleEndian.Uint32(b))), nil
}

func putSmallMoney(c *column, v any) ([]byte, error) {
	m, err := as[Money](c, v)
	if err == nil && m != Money(int32(m)) {
		err = fmt.Errorf("%v is out of range", m)
	}
	return binary.LittleEndian.AppendUint32(nil, uint32(m)), err
}

// getDecimalColumn: a column repeats its precision and scale in every value.
func getDecimalColumn(c *column, b []byte) (any, error) {
	d, err := getDecimal(b[2:], int(b[0]), int(b[1]))
	if err == nil && c.Precision > 0 && (d.Precision != c.Precision || d.Scale != c.Scale) {
		err = fmt.Errorf("a decimal(%d,%d) in a column of (%d,%d)", d.Precision, d.Scale, c.Precision, c.Scale)
	}
	return d, err
}

func putDecimalColumn(c *column, v any) ([]byte, error) {
	d, err := as[Decimal](c, v)
	if err != nil {
		return nil, err
	}
	if d.Precision < 1 || d.Precision > maxPrecision || d.Scale < 0 || d.Scale > d.Precision {
		return nil, fmt.Errorf("a decimal(%d,%d)", d.Precision, d.Scale)
	}
	return append([]byte{byte(d.Precision), byte(d.Scale)}, d.put()...), nil
}

func getGUID(_ *column, b []byte) (any, error) { return GUID(b), nil }

func putGUID(c *column, v any) ([]byte, error) {
	g, err := as[GUID](c, v)
	return g[:], err
}

func getText(_ *column, b []byte) (any, error) { return Text(b), nil }

func putText(c *column, v any) ([]byte, error) {
	if s, ok := v.(string); ok {
		return NewText(s)
	}
	return as[Text](c, v)
}

func getBytes(_ *column, b []byte) (any, error) { return b, nil }

func putBytes(c *column, v any) ([]byte, error) { return as[[]byte](c, v) }
