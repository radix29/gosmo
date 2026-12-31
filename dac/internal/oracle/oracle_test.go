package oracle

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// packages are the checked-in packages of one kind.
func packages(t *testing.T, ext string) []string {
	t.Helper()
	files, err := filepath.Glob("../../testdata/packages/*/*" + ext)
	if err != nil || len(files) == 0 {
		t.Fatalf("no %s in testdata/packages: %v", ext, err)
	}
	return files
}

// minMutations is a little under what the corpus held on 2026-12-31.
const minMutations = 290

func label(file string) string {
	return filepath.Base(filepath.Dir(file)) + "/" + filepath.Base(file)
}

// TestModelDiffNoticesEveryMutation takes each element and property type in
// turn out of every package. ModelDiff must notice all of them: what it leaves
// out on purpose must not hide a loss.
func TestModelDiffNoticesEveryMutation(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	seen := map[string]bool{}
	t.Run("packages", func(t *testing.T) {
		for _, file := range slices.Concat(packages(t, ".dacpac"), packages(t, ".bacpac")) {
			t.Run(label(file), func(t *testing.T) {
				t.Parallel()
				model, err := ReadPart(file, "model.xml")
				if err != nil {
					t.Fatal(err)
				}
				if diff, err := ModelDiff(model, model); err != nil || len(diff) > 0 {
					t.Fatalf("against itself: %v, %v", diff, err)
				}
				whole, err := canonicalModel(model)
				if err != nil {
					t.Fatal(err)
				}
				muts, err := Mutations(model)
				if err != nil {
					t.Fatal(err)
				}
				for _, group := range muts {
					m := group[0]
					mu.Lock()
					seen[m.String()] = true
					mu.Unlock()
					less, err := canonicalModel(m.Apply(model))
					if err != nil {
						t.Errorf("without %s: %v", m, err)
					} else if slices.Equal(whole, less) {
						t.Errorf("without %s (%s): no difference found", m, m.Element)
					}
				}
			})
		}
	})
	// The corpus itself must not shrink unnoticed.
	t.Logf("%d element and property types", len(seen))
	if len(seen) < minMutations {
		t.Errorf("the corpus holds %d element and property types, want at least %d", len(seen), minMutations)
	}
}

// TestModelDiffIgnoresMadeUpNames: a constraint without a name gets one from
// the server, and numbers tie annotations to elements; neither is the model's.
func TestModelDiffIgnoresMadeUpNames(t *testing.T) {
	model := func(name, number, column string) []byte {
		return []byte(`<DataSchemaModel CollationLcid="1033"><Model>
<Element Type="SqlDefaultConstraint"><Annotation Type="SqlInlineConstraintAnnotation" Name="[dbo].[` + name + `]" Disambiguator="` + number + `"/></Element>
<Element Type="SqlTable" Name="[dbo].[t]"><Relationship Name="Columns"><Entry><Element Type="SqlSimpleColumn" Name="` + column + `"><AttachedAnnotation Disambiguator="` + number + `"/></Element></Entry></Relationship></Element>
</Model></DataSchemaModel>`)
	}
	diff, err := ModelDiff(model("DF__t__1", "5", "a"), model("DF__t__2", "7", "a"))
	if err != nil || len(diff) > 0 {
		t.Errorf("system names and numbers: %v, %v; want no difference", diff, err)
	}
	diff, err = ModelDiff(model("x", "5", "a"), model("x", "5", "b"))
	if err != nil || len(diff) != 2 {
		t.Errorf("another column: %v, %v; want two lines", diff, err)
	}
	// The annotation no longer belongs to the constraint.
	loose := bytes.Replace(model("x", "5", "a"), []byte(`AttachedAnnotation Disambiguator="5"`), []byte(`AttachedAnnotation Disambiguator="6"`), 1)
	diff, err = ModelDiff(model("x", "5", "a"), loose)
	if err != nil || len(diff) != 2 {
		t.Errorf("a loose annotation: %v, %v; want two lines", diff, err)
	}
}

// TestModelDiffGraphIndex: the index of a graph table has a random name.
func TestModelDiffGraphIndex(t *testing.T) {
	model := func(name string) []byte {
		return []byte(`<DataSchemaModel><Model><Element Type="SqlIndex" Name="[dbo].[n].[` + name + `]"/></Model></DataSchemaModel>`)
	}
	const a, b = "GRAPH_UNIQUE_INDEX_05360D5C68E246B6933E370BD00CE0E1", "GRAPH_UNIQUE_INDEX_694BE5ECFEAD4649999DBF354D2FFAC1"
	if diff, err := ModelDiff(model(a), model(b)); err != nil || len(diff) > 0 {
		t.Errorf("two graph indexes: %v, %v; want no difference", diff, err)
	}
	if diff, err := ModelDiff(model("ix_a"), model("ix_b")); err != nil || len(diff) != 2 {
		t.Errorf("two other indexes: %v, %v; want two lines", diff, err)
	}
}

// TestModelDiffPassword: the value is random, but whether there is one counts.
func TestModelDiffPassword(t *testing.T) {
	model := func(property string) []byte {
		return []byte(`<DataSchemaModel><Model><Element Type="SqlLogin" Name="[l]">` + property + `</Element></Model></DataSchemaModel>`)
	}
	a, b := model(`<Property Name="Password" Value="x"/>`), model(`<Property Name="Password" Value="y"/>`)
	if diff, err := ModelDiff(a, b); err != nil || len(diff) > 0 {
		t.Errorf("two passwords: %v, %v; want no difference", diff, err)
	}
	if diff, err := ModelDiff(a, model("")); err != nil || len(diff) != 2 {
		t.Errorf("a password and none: %v, %v; want two lines", diff, err)
	}
}

// TestRowsOfEveryPackage cuts every data file of the corpus into values. A
// wrong length anywhere leaves a file that does not end at a row's end.
func TestRowsOfEveryPackage(t *testing.T) {
	for _, file := range packages(t, ".bacpac") {
		rows, err := readRows(file, RowsOptions{})
		if err != nil {
			t.Errorf("%s: %v", label(file), err)
			continue
		}
		if len(rows) == 0 && filepath.Base(file) != "empty.bacpac" {
			t.Errorf("%s: no rows", label(file))
		}
		if _, err := readRows(file, RowsOptions{LooseVariants: true}); err != nil {
			t.Errorf("%s, loose variants: %v", label(file), err)
		}
	}
}

// TestRowsDiffNoticesEveryByte changes one byte at a time in the rows of the
// type corpus. Only rowversion values may change unnoticed.
func TestRowsDiffNoticesEveryByte(t *testing.T) {
	t.Parallel()
	corpus := "../../testdata/packages/17/types.bacpac"
	const part = "Data/dbo.Times/TableData-000-00000.BCP"
	data, err := ReadPart(corpus, part)
	if err != nil {
		t.Fatal(err)
	}
	model, err := ReadPart(corpus, "model.xml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a.bacpac"), filepath.Join(dir, "b.bacpac")
	write := func(file string, rows []byte) {
		t.Helper()
		f, err := os.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		w := zip.NewWriter(f)
		for name, b := range map[string][]byte{"model.xml": model, part: rows} {
			p, err := w.Create(name)
			if err == nil {
				_, err = p.Write(b)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	write(src, data)
	write(dst, data)
	if diff, err := RowsDiff(src, dst, RowsOptions{}); err != nil || len(diff) != 0 {
		t.Fatalf("equal rows: %v, %v", diff, err)
	}
	for i := range data {
		changed := bytes.Clone(data)
		changed[i] ^= 1
		write(dst, changed)
		// A changed length may leave the file unreadable, which is noticed too.
		if diff, err := RowsDiff(src, dst, RowsOptions{}); err == nil && len(diff) == 0 {
			t.Errorf("byte %d changed: no difference found", i)
		}
	}
	write(dst, nil)
	if diff, err := RowsDiff(src, dst, RowsOptions{}); err != nil || len(diff) != 3 {
		t.Errorf("a table without its 3 rows: %d differences, %v", len(diff), err)
	}
}

// TestLooseVariant: the pairs Microsoft's Import turns into each other are
// equal, other values are not.
func TestLooseVariant(t *testing.T) {
	const zeros = "00000000000000000000000000000000"
	text := func(kind, value string) string { return kind + "07" + "00000000001400" + value }
	for _, c := range []struct {
		what, a, b string
		same       bool
	}{
		{"decimal(5,2) and numeric(38,10)", "6a020502017d" + zeros[:30], "6c02260a0100dd0ee902" + zeros[:22], true},
		{"1.25 and -1.25", "6a020502017d" + zeros[:30], "6a020502007d" + zeros[:30], false},
		{"int and bigint -1", "3800ffffffff", "7f00ffffffffffffffff", true},
		{"int -1 and 1", "3800ffffffff", "380001000000", false},
		{"varchar and nvarchar", text("a7", "616263"), text("e7", "610062006300"), true},
		{"abc and abd", text("a7", "616263"), text("a7", "616264"), false},
		{"binary and varbinary", "ad02040001020000", "a502040001020000", true},
		{"time(3) and time(7)", "290103507cfd7669", "290107507cfd7669", true},
		{"a date and that datetime", "2800" + "5b950a", "3d00" + "00000000" + "00000000", true},
	} {
		var out [2]string
		for i, h := range []string{c.a, c.b} {
			b, err := hex.DecodeString(h)
			if err != nil {
				t.Fatal(err)
			}
			if out[i], err = looseVariant(b); err != nil {
				t.Errorf("%s: %v", c.what, err)
			}
		}
		if (out[0] == out[1]) != c.same {
			t.Errorf("%s: %q and %q, want equal: %v", c.what, out[0], out[1], c.same)
		}
	}
}

func TestScriptStatements(t *testing.T) {
	const head = "/*\nhead\n*/\n\nGO\nSET NUMERIC_ROUNDABORT OFF;\n\n\nGO\n:on error exit\nGO\nIF N'$(__IsSqlCmdEnabled)' NOT LIKE N'True'\n    BEGIN\n        SET NOEXEC ON;\n    END\n\n\nGO\n"
	const use = "USE [$(DatabaseName)];\n\n\nGO\n"
	none, err := scriptStatements(head + use + "PRINT N'Update complete.';\n\n\nGO\n")
	if err != nil || len(none) != 0 {
		t.Errorf("an empty script: %q, %v", none, err)
	}
	got, err := scriptStatements(head + "ALTER DATABASE a;\n\n\nGO\n" + use + "PRINT N'x';\n\n\nGO\nDROP TABLE t;\n\n\nGO\n")
	if want := []string{"ALTER DATABASE a;", "DROP TABLE t;"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
	if _, err := scriptStatements("DROP TABLE t;"); err == nil {
		t.Error("a script of another shape was accepted")
	}
}

func TestCorpusBatches(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.sql")
	if err := os.WriteFile(file, []byte("one\nGO\n-- @since 17\ntwo\nGO\n\nGO\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for major, want := range map[int]string{14: "one|three", 17: "one|two|three"} {
		got, err := CorpusBatches(file, major)
		for i := range got {
			got[i] = strings.TrimSpace(got[i])
		}
		if s := strings.Join(got, "|"); err != nil || s != want {
			t.Errorf("on %d: %q, %v; want %q", major, s, err, want)
		}
	}
}

// A line end or a control character that changes in a module is a difference.
func TestModelDiffNoticesCharacters(t *testing.T) {
	b, err := ReadPart("../../testdata/packages/17/options.dacpac", "model.xml")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"SELECT N'a\r\n", "SELECT N'a\n"}, {"c\rd", "c\nd"}, {"&#x1;&#x1F;", "&#x1;"}, {"&#x1;&#x1F;", "&#x2;&#x1F;"}} {
		if n := bytes.Count(b, []byte(c[0])); n != 1 {
			t.Fatalf("%q is there %d times", c[0], n)
		}
		diff, err := ModelDiff(b, bytes.Replace(b, []byte(c[0]), []byte(c[1]), 1))
		if err != nil || len(diff) != 2 {
			t.Errorf("%q to %q: %d differences, %v", c[0], c[1], len(diff), err)
		}
	}
}
