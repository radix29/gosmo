package bcp

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	// FileSize is the length from which Microsoft's tool gives a varbinary(max)
	// value a file of its own: 512 pages of 8040 bytes.
	FileSize = 512 * 8040

	// Text of a (max) type is written in chunks when it is longer than plainText.
	plainText = 5 << 20
	chunkSize = 4 << 20
)

// canBeFile tells the only type whose large values are in files.
func (c *column) canBeFile() bool { return c.Type == "varbinary" && c.IsMax }

// WantsFile reports whether Microsoft's tool would put a value of column i in a
// BlobData file. To do so too, write Data there and set File before
// [Layout.AppendRow]. A row can hold a value of any size, so nothing breaks
// without.
func (l *Layout) WantsFile(i int, v Value) bool {
	return !v.Null && l.cols[i].canBeFile() && len(v.Data) >= FileSize
}

// AppendRow appends a row to dst in the form Microsoft's tool writes. It refuses
// a value that is not one of its column. After an error dst is as it was.
func (l *Layout) AppendRow(dst []byte, row []Value) ([]byte, error) {
	if len(row) != len(l.cols) {
		return dst, fmt.Errorf("bcp: a row of %d values for %d columns", len(row), len(l.cols))
	}
	out := dst
	for i := range l.cols {
		c := &l.cols[i]
		var err error
		if out, err = c.append(out, row[i]); err != nil {
			return dst, fmt.Errorf("bcp: column %q: %w: %w", c.Name, ErrValue, err)
		}
	}
	return out, nil
}

func (c *column) append(dst []byte, v Value) ([]byte, error) {
	if v.Null {
		if !c.Nullable {
			return nil, errors.New("NULL in a NOT NULL column")
		}
		return c.appendLength(dst, c.null), nil
	}
	b := v.Data
	if v.File != "" {
		if !c.canBeFile() {
			return nil, fmt.Errorf("a file for a value of type %s", c.Type)
		}
		if _, err := ParseGUID(v.File); err != nil {
			return nil, err
		}
		b = []byte(fileMark + v.File)
	}
	if err := c.check(b); err != nil {
		return nil, err
	}
	if c.frame == prefix8 && c.conv.text && len(b) > plainText {
		dst = c.appendLength(dst, inChunks)
		for len(b) > 0 {
			n := min(len(b), chunkSize)
			dst = binary.LittleEndian.AppendUint32(dst, uint32(n))
			dst = append(dst, b[:n]...)
			b = b[n:]
		}
		return binary.LittleEndian.AppendUint32(dst, 0), nil
	}
	return append(c.appendLength(dst, uint64(len(b))), b...), nil
}

func (c *column) appendLength(dst []byte, n uint64) []byte {
	var p [8]byte
	binary.LittleEndian.PutUint64(p[:], n)
	return append(dst, p[:c.frame]...)
}
