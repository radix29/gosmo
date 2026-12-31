package model

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// scanner splits model.xml into tags and text. encoding/xml cannot do it: it
// turns the line ends inside a module's CDATA from CR LF into LF, and refuses the
// control characters that Microsoft writes as &#x1;. It has no more of XML than
// a model needs, and refuses the rest.
type scanner struct {
	r       *bufio.Reader
	line    int
	open    []string // the tags around
	pending bool     // the last tag was <x />: its end comes next
	started bool     // the first tag has been
	inTag   bool     // the < of the next tag has been read
	buf     []byte
	strings map[string]string // tag and attribute names, types: few, and many times each
}

// maxDepth bounds the recursion of the reader. A table's column's type's
// reference is 10 deep.
const maxDepth = 100

type tokenKind int

const (
	tokenEOF tokenKind = iota
	tokenStart
	tokenEnd
	tokenText
)

type token struct {
	kind  tokenKind
	name  string // of a tag
	attrs []attr
	text  string
}

type attr struct{ name, value string }

func newScanner(r io.Reader) *scanner {
	return &scanner{r: bufio.NewReaderSize(r, 64<<10), line: 1, strings: map[string]string{}}
}

func (s *scanner) errorf(format string, args ...any) error {
	return fmt.Errorf("%w: line %d: %w", ErrFormat, s.line, fmt.Errorf(format, args...))
}

func (s *scanner) intern(b []byte) string {
	if v, ok := s.strings[string(b)]; ok {
		return v
	}
	v := string(b)
	if len(s.strings) < 10000 { // names out of a file that has too many are not worth it
		s.strings[v] = v
	}
	return v
}

// byte reads the next byte; the file must not end here.
func (s *scanner) byte() (byte, error) {
	b, err := s.r.ReadByte()
	if err != nil {
		return 0, s.readError(err)
	}
	if b == '\n' {
		s.line++
	}
	return b, nil
}

func (s *scanner) readError(err error) error {
	if errors.Is(err, io.EOF) {
		return s.errorf("it ends too early")
	}
	return err
}

func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\r' || b == '\n' }

// until appends to s.buf what comes before end, and skips end.
func (s *scanner) until(end string) error {
	start := len(s.buf)
	last := end[len(end)-1]
	for {
		b, err := s.r.ReadSlice(last)
		s.buf = append(s.buf, b...)
		s.line += bytes.Count(b, []byte{'\n'})
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return s.readError(err)
		}
		if err == nil && bytes.HasSuffix(s.buf[start:], []byte(end)) {
			s.buf = s.buf[:len(s.buf)-len(end)]
			return nil
		}
	}
}

// has skips what, if it comes next.
func (s *scanner) has(what string) (bool, error) {
	b, err := s.r.Peek(len(what))
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	if string(b) != what {
		return false, nil
	}
	_, err = s.r.Discard(len(what))
	return true, err
}

// next reads a tag, or the text up to one.
func (s *scanner) next() (token, error) {
	if s.pending {
		s.pending = false
		return s.end(), nil
	}
	if s.inTag {
		s.inTag = false
		return s.tag()
	}
	if s.line == 1 && !s.started {
		if _, err := s.has("\ufeff"); err != nil {
			return token{}, err
		}
	}
	s.buf = s.buf[:0]
	for {
		b, err := s.r.ReadByte()
		if errors.Is(err, io.EOF) && len(s.open) == 0 {
			return s.outside(token{kind: tokenEOF})
		}
		if err != nil {
			return token{}, s.readError(err)
		}
		switch b {
		case '\n':
			s.line++
			s.buf = append(s.buf, b)
		case '&':
			if err := s.entity(); err != nil {
				return token{}, err
			}
		case '<':
			// Comments and CDATA are part of the text around them.
			more, err := s.markup()
			if err != nil {
				return token{}, err
			}
			if more {
				continue
			}
			if len(s.open) == 0 {
				if _, err := s.outside(token{}); err != nil {
					return token{}, err
				}
			} else if len(s.buf) > 0 {
				s.inTag = true
				text, err := s.string()
				return token{kind: tokenText, text: text}, err
			}
			return s.tag()
		default:
			s.buf = append(s.buf, b)
		}
	}
}

// outside returns t if there was no text outside the root.
func (s *scanner) outside(t token) (token, error) {
	if len(bytes.TrimLeft(s.buf, " \t\r\n")) > 0 {
		return token{}, s.errorf("text outside the document")
	}
	return t, nil
}

// markup reads what follows a "<" if that is no tag, and reports whether it was
// so.
func (s *scanner) markup() (bool, error) {
	b, err := s.r.Peek(1)
	if err != nil {
		return false, s.readError(err)
	}
	if b[0] != '!' && b[0] != '?' {
		return false, nil
	}
	n := len(s.buf)
	for _, m := range []struct{ start, end string }{{"![CDATA[", "]]>"}, {"!--", "-->"}, {"?", "?>"}} {
		ok, err := s.has(m.start)
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		if m.end == "]]>" && len(s.open) == 0 {
			return false, s.errorf("text outside the document")
		}
		if err := s.until(m.end); err != nil {
			return false, err
		}
		switch m.end {
		case "-->":
			s.buf = s.buf[:n]
		case "?>":
			if v := string(s.buf[n:]); strings.HasPrefix(v, "xml ") && !utf8Declared(v) {
				return false, s.errorf("its encoding is not UTF-8")
			}
			s.buf = s.buf[:n]
		}
		return true, nil
	}
	return false, s.errorf("a document type or other declaration")
}

func utf8Declared(declaration string) bool {
	_, v, found := strings.Cut(declaration, "encoding")
	v = strings.Trim(v, " \t\r\n=")
	return !found || len(v) >= 7 && strings.EqualFold(v[1:6], "utf-8")
}

// entity reads what follows a "&" into s.buf. Control characters are allowed,
// which XML 1.0 forbids and Microsoft writes.
func (s *scanner) entity() error {
	var name []byte
	for {
		b, err := s.byte()
		if err != nil {
			return err
		}
		if b == ';' {
			break
		}
		if name = append(name, b); len(name) > 10 {
			return s.errorf("unknown entity &%s…", name)
		}
	}
	switch n := string(name); n {
	case "lt":
		s.buf = append(s.buf, '<')
	case "gt":
		s.buf = append(s.buf, '>')
	case "amp":
		s.buf = append(s.buf, '&')
	case "quot":
		s.buf = append(s.buf, '"')
	case "apos":
		s.buf = append(s.buf, '\'')
	default:
		digits, isNumber := strings.CutPrefix(n, "#")
		base := 10
		if hex, ok := strings.CutPrefix(digits, "x"); ok {
			digits, base = hex, 16
		}
		v, err := strconv.ParseUint(digits, base, 31)
		if !isNumber || err != nil || !utf8.ValidRune(rune(v)) {
			return s.errorf("unknown entity &%s;", n)
		}
		s.buf = utf8.AppendRune(s.buf, rune(v))
	}
	return nil
}

func (s *scanner) string() (string, error) {
	if !utf8.Valid(s.buf) {
		return "", s.errorf("text that is not UTF-8")
	}
	return string(s.buf), nil
}

// word reads a name into s.buf and returns the byte after it.
func (s *scanner) word() (byte, error) {
	s.buf = s.buf[:0]
	for {
		b, err := s.byte()
		if err != nil {
			return 0, err
		}
		if isSpace(b) || strings.IndexByte(`/>="'<&`, b) >= 0 {
			if len(s.buf) == 0 || !utf8.Valid(s.buf) {
				return 0, s.errorf("a tag without a name")
			}
			return b, nil
		}
		s.buf = append(s.buf, b)
	}
}

func (s *scanner) skipSpace(b byte) (byte, error) {
	for isSpace(b) {
		var err error
		if b, err = s.byte(); err != nil {
			return 0, err
		}
	}
	return b, nil
}

// tag reads a tag whose "<" has been read.
func (s *scanner) tag() (token, error) {
	closing, err := s.has("/")
	if err != nil {
		return token{}, err
	}
	b, err := s.word()
	if err != nil {
		return token{}, err
	}
	name := s.intern(s.buf)
	if closing {
		if b, err = s.skipSpace(b); err != nil {
			return token{}, err
		}
		if b != '>' || len(s.open) == 0 || s.open[len(s.open)-1] != name {
			return token{}, s.errorf("unexpected </%s>", name)
		}
		return s.end(), nil
	}
	if len(s.open) == 0 && s.started {
		return token{}, s.errorf("a second document")
	}
	s.started = true
	t := token{kind: tokenStart, name: name}
	for {
		if b, err = s.skipSpace(b); err != nil {
			return token{}, err
		}
		if b == '>' || b == '/' {
			break
		}
		if err := s.r.UnreadByte(); err != nil {
			return token{}, err
		}
		var a attr
		if a, err = s.attr(); err != nil {
			return token{}, err
		}
		for _, o := range t.attrs {
			if o.name == a.name {
				return token{}, s.errorf("%s has two attributes %s", name, a.name)
			}
		}
		if t.attrs = append(t.attrs, a); len(t.attrs) > 20 {
			return token{}, s.errorf("%s has too many attributes", name)
		}
		if b, err = s.byte(); err != nil {
			return token{}, err
		}
		if !isSpace(b) && b != '>' && b != '/' {
			return token{}, s.errorf("the attributes of %s are not apart", name)
		}
	}
	if b == '/' {
		if b, err = s.byte(); err != nil {
			return token{}, err
		}
		if b != '>' {
			return token{}, s.errorf("a / inside the tag %s", name)
		}
		s.pending = true
	}
	if s.open = append(s.open, name); len(s.open) > maxDepth {
		return token{}, s.errorf("tags are nested more than %d deep", maxDepth)
	}
	return t, nil
}

func (s *scanner) attr() (attr, error) {
	b, err := s.word()
	if err != nil {
		return attr{}, err
	}
	a := attr{name: s.intern(s.buf)}
	if b, err = s.skipSpace(b); err != nil {
		return attr{}, err
	}
	if b != '=' {
		return attr{}, s.errorf("attribute %s has no value", a.name)
	}
	if b, err = s.skipSpace(' '); err != nil {
		return attr{}, err
	}
	if b != '"' && b != '\'' {
		return attr{}, s.errorf("the value of attribute %s has no quotes", a.name)
	}
	quote := b
	s.buf = s.buf[:0]
	for {
		if b, err = s.byte(); err != nil {
			return attr{}, err
		}
		switch b {
		case quote:
			if a.name == "Type" || a.name == "Name" && len(s.buf) > 0 && s.buf[0] != '[' {
				a.value = s.intern(s.buf)
			}
			if a.value == "" {
				a.value, err = s.string()
			} else if !utf8.Valid(s.buf) {
				_, err = s.string()
			}
			return a, err
		case '<':
			return attr{}, s.errorf("a < in the value of attribute %s", a.name)
		case '&':
			if err := s.entity(); err != nil {
				return attr{}, err
			}
		default:
			s.buf = append(s.buf, b)
		}
	}
}

func (s *scanner) end() token {
	name := s.open[len(s.open)-1]
	s.open = s.open[:len(s.open)-1]
	return token{kind: tokenEnd, name: name}
}
