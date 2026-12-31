package dac

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/radix29/gosmo/dac/bcp"
	"github.com/radix29/gosmo/dac/dacpac"
	"github.com/radix29/gosmo/dac/model"
)

func inspect(t *testing.T, p *dacpac.Package) *Inspection {
	t.Helper()
	in, err := Inspect(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// TestInspectCorpus reads every package that Microsoft's tools made. They are
// sound, and have as many rows as Origin.xml says.
func TestInspectCorpus(t *testing.T) {
	files, err := filepath.Glob("testdata/packages/*/*.*pac")
	if err != nil || len(files) < 47 {
		t.Fatalf("%d packages, %v", len(files), err)
	}
	total := int64(0)
	for _, file := range files {
		p, err := dacpac.Open(file, dacpac.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		in := inspect(t, p)
		if len(in.Damage) > 0 || len(in.Problems) > 0 || in.Model == nil {
			t.Errorf("%s: damage %v, problems %v", file, in.Damage, in.Problems)
		}
		if len(in.Tables) != len(p.Tables) {
			t.Errorf("%s: rows of %d tables, want %d", file, len(in.Tables), len(p.Tables))
		}
		want := int64(0)
		if s := p.Origin.Statistics; s != nil && p.Origin.ContainsExportedData {
			want = s.TableRowCount
		}
		if in.Rows != want {
			t.Errorf("%s: %d rows, Origin.xml says %d", file, in.Rows, want)
		}
		total += in.Rows
		p.Close()
	}
	if total == 0 {
		t.Error("no rows at all")
	}
}

// change is what to alter in a copy of a package.
type change struct {
	model func([]byte) []byte
	rows  func(schema, table string, b []byte) (string, string, []byte)
	extra bool // a large value that no row has
}

func altered(t *testing.T, file string, c change) *dacpac.Package {
	t.Helper()
	p, err := dacpac.Open(file, dacpac.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	read := func(part *dacpac.Part) []byte {
		r, err := part.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var out bytes.Buffer
	w := dacpac.NewWriter(&out)
	must := func(err error) {
		if err != nil {
			t.Helper()
			t.Fatal(err)
		}
	}
	m, err := w.CreateModel()
	must(err)
	b := read(p.Part(dacpac.KindModel))
	if c.model != nil {
		b = c.model(b)
	}
	_, err = m.Write(b)
	must(err)
	pack := func(b []byte) *dacpac.CompressedPart {
		z, err := dacpac.Compress(b, flate.BestSpeed)
		must(err)
		return z
	}
	for _, td := range p.Tables {
		schema, table := td.Schema, td.Table
		for _, part := range td.Rows {
			b := read(part)
			if c.rows != nil {
				schema, table, b = c.rows(td.Schema, td.Table, b)
			}
			must(w.AddRows(schema, table, pack(b)))
		}
		for _, part := range td.Blobs {
			id := part.Name[strings.LastIndex(part.Name, "BlobData-")+9:]
			must(w.AddBlob(schema, table, strings.TrimSuffix(id, ".BIN"), pack(read(part))))
		}
		if c.extra && td == p.Tables[0] {
			must(w.AddBlob(schema, table, "00000000-0000-0000-0000-000000000001", pack([]byte("x"))))
		}
	}
	must(w.Close())
	q, err := dacpac.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()), dacpac.Limits{})
	must(err)
	return q
}

func TestInspectDamage(t *testing.T) {
	const file = "testdata/packages/17/types.bacpac"
	sound := inspect(t, altered(t, file, change{}))
	if len(sound.Damage) != 0 || sound.Rows != 52 {
		t.Fatalf("a copy: %d rows, %v", sound.Rows, sound.Damage)
	}
	for _, tc := range []struct {
		name string
		c    change
		is   error
		text string
		rows func(int64) bool
	}{
		{"cut row", change{rows: func(s, n string, b []byte) (string, string, []byte) {
			if n == "Numbers" {
				b = b[:len(b)-1]
			}
			return s, n, b
		}}, bcp.ErrFormat, "Data/dbo.Numbers/TableData-000-00000.BCP: bcp: row 3", func(n int64) bool { return n == 51 }},
		{"no such table", change{rows: func(s, n string, b []byte) (string, string, []byte) {
			if n == "Numbers" {
				n = "numbers"
			}
			return s, n, b
		}}, dacpac.ErrFormat, "the model has no table for the rows in folder dbo.numbers", func(n int64) bool { return n == 49 }},
		{"no model", change{model: func([]byte) []byte { return []byte("<x/>") }}, model.ErrFormat, "", func(n int64) bool { return n == 0 }},
		{"value without a row", change{extra: true}, dacpac.ErrFormat, "no row refers to Data/", func(n int64) bool { return n == 52 }},
	} {
		in := inspect(t, altered(t, file, tc.c))
		if len(in.Damage) != 1 || !errors.Is(in.Damage[0], tc.is) || !strings.Contains(in.Damage[0].Error(), tc.text) {
			t.Errorf("%s: %v", tc.name, in.Damage)
		}
		if !tc.rows(in.Rows) {
			t.Errorf("%s: %d rows", tc.name, in.Rows)
		}
	}

	// What is only unknown is not damage.
	in := inspect(t, altered(t, file, change{model: func(b []byte) []byte {
		return bytes.Replace(b, []byte("</Model>"), []byte(`<Element Type="SqlNovelty" Name="[n]" /></Model>`), 1)
	}}))
	if len(in.Damage) != 0 || !slices.ContainsFunc(in.Problems, func(p model.Problem) bool { return strings.Contains(p.Text, "unknown type") }) {
		t.Errorf("unknown type: damage %v, problems %v", in.Damage, in.Problems)
	}
}

// TestInspectChecksum: a model that is not the one of the checksum is still read.
func TestInspectChecksum(t *testing.T) {
	z, err := zip.OpenReader("testdata/packages/17/schema.bacpac")
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, f := range z.File {
		if f.Name != "model.xml" {
			if err := w.Copy(f); err != nil {
				t.Fatal(err)
			}
			continue
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		m, err := w.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := dacpac.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()), dacpac.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	in := inspect(t, p)
	if len(in.Damage) != 1 || !errors.Is(in.Damage[0], dacpac.ErrChecksum) || in.Model == nil || in.Rows != 20 {
		t.Errorf("%d rows, model %v, damage %v", in.Rows, in.Model != nil, in.Damage)
	}
}

// cancelAfter is a context that ends after some checks of it.
type cancelAfter struct {
	context.Context
	left int
}

func (c *cancelAfter) Err() error {
	if c.left--; c.left < 0 {
		return context.Canceled
	}
	return nil
}

func TestInspectCancelled(t *testing.T) {
	p, err := dacpac.Open("testdata/packages/17/types.bacpac", dacpac.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, left := range []int{0, 5, 30, 60} {
		in, err := Inspect(&cancelAfter{context.Background(), left}, p)
		if in != nil || !errors.Is(err, context.Canceled) {
			t.Errorf("after %d checks: %v, %v", left, in, err)
		}
	}
}
