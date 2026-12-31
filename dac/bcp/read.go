package bcp

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
)

// Value is a value as the file holds it, without its length.
type Value struct {
	Null bool
	Data []byte
	// File is the GUID of the BlobData file that holds, or is to hold, the value;
	// empty when the value is in the row, as nearly all are. [Reader] puts the
	// contents in Data too; [Layout.AppendRow] writes only the GUID.
	File string
}

// Reader reads the rows of one file.
type Reader struct {
	// MaxValue bounds the bytes of one value, which is read into memory whole. 0
	// is the most its type can have, up to 4 GiB. Memory is taken as data arrives,
	// not as a length claims.
	MaxValue int64

	// OpenFile opens the BlobData file of a GUID. A row can also hold a real value
	// that looks like the mark of such a file. Microsoft's Import takes the mark as
	// the value when there is no file, and so does Reader when OpenFile returns nil
	// without an error. Without an OpenFile, such a value is an error.
	OpenFile func(id string) (io.ReadCloser, error)

	layout *Layout
	r      *bufio.Reader
	row    int64
	values []Value
	bufs   [][]byte
	err    error
}

// NewReader returns a Reader for a file of rows.
func NewReader(r io.Reader, l *Layout) *Reader {
	return &Reader{layout: l, r: bufio.NewReaderSize(r, 64<<10), values: make([]Value, len(l.cols)), bufs: make([][]byte, len(l.cols))}
}

// Read returns the next row, a value for each column, and io.EOF after the last
// one. The row is valid until the next Read.
func (r *Reader) Read() ([]Value, error) {
	if r.err != nil {
		return nil, r.err
	}
	if _, err := r.r.Peek(1); err == io.EOF {
		r.err = io.EOF
		return nil, r.err
	}
	r.row++
	for i := range r.layout.cols {
		c := &r.layout.cols[i]
		v, err := r.value(c, i)
		if err == nil && !v.Null {
			if err = c.check(v.Data); err != nil {
				err = fmt.Errorf("%w: %w", ErrFormat, err)
			}
		}
		if err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			if err == io.ErrUnexpectedEOF {
				err = fmt.Errorf("%w: the data ends within a row: %w", ErrFormat, err)
			}
			r.err = fmt.Errorf("bcp: row %d, column %q: %w", r.row, c.Name, err)
			return nil, r.err
		}
		r.values[i] = v
	}
	return r.values, nil
}

// keep is the largest buffer that is kept from row to row.
const keep = 1 << 20

func (r *Reader) value(c *column, i int) (Value, error) {
	buf := r.bufs[i][:0]
	if cap(buf) > keep {
		buf, r.bufs[i] = nil, nil
	}
	n := uint64(c.size)
	if c.frame != fixed {
		var p [8]byte
		if _, err := io.ReadFull(r.r, p[:c.frame]); err != nil {
			return Value{}, err
		}
		n = binary.LittleEndian.Uint64(p[:])
		if n == c.null {
			if !c.Nullable {
				return Value{}, fmt.Errorf("%w: NULL in a NOT NULL column", ErrFormat)
			}
			return Value{Null: true}, nil
		}
	}
	var err error
	if c.frame == prefix8 && n == inChunks {
		buf, err = r.chunks(c, buf)
	} else {
		if n > math.MaxInt64 {
			return Value{}, fmt.Errorf("%w: a value of %d bytes", ErrFormat, n)
		}
		if err := r.allow(c, int64(n)); err != nil {
			return Value{}, err
		}
		if err := c.checkSize(int64(n)); err != nil {
			return Value{}, fmt.Errorf("%w: %w", ErrFormat, err)
		}
		buf, err = appendN(buf, r.r, int64(n))
	}
	if err != nil {
		return Value{}, err
	}
	r.bufs[i] = buf
	if id, ok := fileID(c, buf); ok {
		return r.file(c, id, buf)
	}
	return Value{Data: buf}, nil
}

// allow refuses a value that is too large to hold.
func (r *Reader) allow(c *column, n int64) error {
	switch {
	case n > c.most:
		return fmt.Errorf("%w: a value of %d bytes in a column of type %s", ErrFormat, n, c.Type)
	case r.MaxValue > 0 && n > r.MaxValue:
		return fmt.Errorf("%w: %d bytes, the limit is %d", ErrTooLarge, n, r.MaxValue)
	case n > math.MaxInt:
		return fmt.Errorf("%w: %d bytes", ErrTooLarge, n)
	}
	return nil
}

func (r *Reader) chunks(c *column, buf []byte) ([]byte, error) {
	for {
		var p [4]byte
		if _, err := io.ReadFull(r.r, p[:]); err != nil {
			return nil, err
		}
		n := int64(binary.LittleEndian.Uint32(p[:]))
		if n == 0 {
			return buf, nil
		}
		if err := r.allow(c, int64(len(buf))+n); err != nil {
			return nil, err
		}
		var err error
		if buf, err = appendN(buf, r.r, n); err != nil {
			return nil, err
		}
	}
}

// appendN reads n bytes. It at most doubles buf at a time, so that a wrong
// length costs no more memory than the data there is.
func appendN(buf []byte, r io.Reader, n int64) ([]byte, error) {
	for n > 0 {
		step := int(min(n, max(int64(len(buf)), keep)))
		buf = slices.Grow(buf, step)
		at := len(buf)
		buf = buf[:at+step]
		if _, err := io.ReadFull(r, buf[at:]); err != nil {
			return nil, err
		}
		n -= int64(step)
	}
	if buf == nil {
		buf = []byte{}
	}
	return buf, nil
}

// fileMark is in a varbinary(max) cell, with a GUID after it, when the value is
// a file of its own.
const fileMark = "!BIN_FILE!:"

func fileID(c *column, b []byte) (string, bool) {
	if !c.canBeFile() {
		return "", false
	}
	id, ok := bytes.CutPrefix(b, []byte(fileMark))
	if !ok {
		return "", false
	}
	if _, err := ParseGUID(string(id)); err != nil {
		return "", false
	}
	return string(id), true
}

func (r *Reader) file(c *column, id string, mark []byte) (Value, error) {
	if r.OpenFile == nil {
		return Value{}, fmt.Errorf("the value is in the file of %s, and there is no OpenFile", id)
	}
	f, err := r.OpenFile(id)
	if err != nil {
		return Value{}, fmt.Errorf("open the file of %s: %w", id, err)
	}
	if f == nil {
		return Value{Data: mark}, nil
	}
	defer f.Close()
	most := c.most
	if r.MaxValue > 0 {
		most = min(most, r.MaxValue)
	}
	var b bytes.Buffer
	n, err := io.Copy(&b, io.LimitReader(f, most+1))
	if err == nil && n > most {
		err = fmt.Errorf("%w: over %d bytes", ErrTooLarge, most)
	}
	if err != nil {
		// A file that ends early is not the end of the rows.
		if errors.Is(err, io.ErrUnexpectedEOF) {
			err = fmt.Errorf("%w: %w", ErrFormat, err)
		}
		return Value{}, fmt.Errorf("read the file of %s: %w", id, err)
	}
	return Value{Data: b.Bytes(), File: id}, nil
}
