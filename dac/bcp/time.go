package bcp

import (
	"encoding/binary"
	"fmt"
	"time"
)

const (
	day       = 24 * time.Hour
	tick      = 100 * time.Nanosecond // of time, datetime2 and datetimeoffset
	lastDay   = 3652058               // 9999-12-31, counted from 0001-01-01
	day1900   = 693595
	day1753   = 639905
	maxOffset = 14 * 60 // minutes
)

func dateOf(days int64) time.Time { return time.Date(1, 1, 1+int(days), 0, 0, 0, 0, time.UTC) }

// split takes the date and the time of day off a clock, whatever its zone.
func split(t time.Time) (days int64, clock time.Duration, err error) {
	y, m, d := t.Date()
	if y < 1 || y > 9999 {
		return 0, 0, fmt.Errorf("the year %d", y)
	}
	days = time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix()/86400 - dateOf(0).Unix()/86400
	clock = time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute +
		time.Duration(t.Second())*time.Second + time.Duration(t.Nanosecond())
	return days, clock, nil
}

func moment(size int, get func([]byte) (time.Time, error), put func(time.Time) ([]byte, error)) *conversion {
	c := &conversion{size: size,
		get: func(_ *column, b []byte) (any, error) { return get(b) },
		put: func(c *column, v any) ([]byte, error) {
			t, err := as[time.Time](c, v)
			if err != nil {
				return nil, err
			}
			return put(t)
		},
	}
	c.check = checked(c.get)
	return c
}

func days3(b []byte) int64 { return int64(b[0]) | int64(b[1])<<8 | int64(b[2])<<16 }

func appendDays(b []byte, n int64) []byte { return append(b, byte(n), byte(n>>8), byte(n>>16)) }

func getDate(b []byte) (time.Time, error) {
	n := days3(b)
	if n > lastDay {
		return time.Time{}, fmt.Errorf("a date %d days after 0001-01-01", n)
	}
	return dateOf(n), nil
}

func putDate(t time.Time) ([]byte, error) {
	days, clock, err := split(t)
	if err == nil && clock != 0 {
		err = fmt.Errorf("%v has a time of day", t)
	}
	return appendDays(nil, days), err
}

func getClock(b []byte) (time.Duration, error) {
	d := time.Duration(days3(b)|int64(b[3])<<24|int64(b[4])<<32) * tick
	if d >= day {
		return 0, fmt.Errorf("a time of %v", d)
	}
	return d, nil
}

func putClock(d time.Duration) ([]byte, error) {
	if d < 0 || d >= day || d%tick != 0 {
		return nil, fmt.Errorf("a time of %v", d)
	}
	n := int64(d / tick)
	return append(appendDays(nil, n), byte(n>>24), byte(n>>32)), nil
}

func getTime(_ *column, b []byte) (any, error) { return getClock(b) }

func putTime(c *column, v any) ([]byte, error) {
	d, err := as[time.Duration](c, v)
	if err != nil {
		return nil, err
	}
	return putClock(d)
}

func getDateTime2(b []byte) (time.Time, error) {
	clock, err := getClock(b)
	if err != nil {
		return time.Time{}, err
	}
	t, err := getDate(b[5:])
	return t.Add(clock), err
}

func putDateTime2(t time.Time) ([]byte, error) {
	days, clock, err := split(t)
	if err != nil {
		return nil, err
	}
	b, err := putClock(clock)
	return appendDays(b, days), err
}

// getDateTimeOffset reads a UTC time and the minutes to its local one.
func getDateTimeOffset(b []byte) (time.Time, error) {
	t, err := getDateTime2(b)
	if err != nil {
		return t, err
	}
	off := int(int16(binary.LittleEndian.Uint16(b[8:])))
	if off < -maxOffset || off > maxOffset {
		return t, fmt.Errorf("an offset of %d minutes", off)
	}
	t = t.In(time.FixedZone("", off*60))
	if y := t.Year(); y < 1 || y > 9999 {
		return t, fmt.Errorf("the year %d", y)
	}
	return t, nil
}

func putDateTimeOffset(t time.Time) ([]byte, error) {
	_, off := t.Zone()
	if off%60 != 0 || off < -maxOffset*60 || off > maxOffset*60 {
		return nil, fmt.Errorf("an offset of %d s", off)
	}
	b, err := putDateTime2(t.UTC())
	return binary.LittleEndian.AppendUint16(b, uint16(off/60)), err
}

// A datetime counts 1/300 s. thirds and milli convert to and from the
// milliseconds that the server shows.
func thirds(d time.Duration) int64 {
	return (int64(d/time.Millisecond)*3 + 5) / 10
}

func milli(n int64) time.Duration { return time.Duration((n*10+1)/3) * time.Millisecond }

func getDateTime(b []byte) (time.Time, error) {
	days := int64(int32(binary.LittleEndian.Uint32(b))) + day1900
	n := int64(binary.LittleEndian.Uint32(b[4:]))
	if days < day1753 || days > lastDay || n >= 300*86400 {
		return time.Time{}, fmt.Errorf("a datetime of % x", b)
	}
	return dateOf(days).Add(milli(n)), nil
}

func putDateTime(t time.Time) ([]byte, error) {
	days, clock, err := split(t)
	if err != nil {
		return nil, err
	}
	n := thirds(clock)
	if days < day1753 || milli(n) != clock {
		return nil, fmt.Errorf("%v is not a datetime", t)
	}
	return binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, uint32(days-day1900)), uint32(n)), nil
}

func getSmallDateTime(b []byte) (time.Time, error) {
	days, minutes := binary.LittleEndian.Uint16(b), binary.LittleEndian.Uint16(b[2:])
	if minutes >= 24*60 {
		return time.Time{}, fmt.Errorf("a smalldatetime of % x", b)
	}
	return dateOf(day1900 + int64(days)).Add(time.Duration(minutes) * time.Minute), nil
}

func putSmallDateTime(t time.Time) ([]byte, error) {
	days, clock, err := split(t)
	if err != nil {
		return nil, err
	}
	if days < day1900 || days > day1900+0xFFFF || clock%time.Minute != 0 {
		return nil, fmt.Errorf("%v is not a smalldatetime", t)
	}
	return binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(nil, uint16(days-day1900)), uint16(clock/time.Minute)), nil
}
