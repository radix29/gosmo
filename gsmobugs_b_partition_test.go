//go:build livedb && (gsmobugs || gsmobugs_b)

// GSMO-28 and GSMO-44: partition schemes and functions in HealthClinic. Both
// are database-level objects, so each is uniquely named (gsmoName) and
// dropped by name in t.Cleanup.
package gosmo

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestGSMO28_CreatePartitionSchemeSingleFileGroupUsesAllTo: the request
// documents a single filegroup as ALL TO, but the statement always said
// TO (...), which SQL Server refuses for a function with more than one
// partition (Msg 7707).
func TestGSMO28_CreatePartitionSchemeSingleFileGroupUsesAllTo(t *testing.T) {
	db, ctx, d := gsmobHealthClinic(t, 2*time.Minute)
	pf := gsmoName("b_pf28")
	schemes := []string{pf + "_all", pf + "_script", pf + "_list"}
	gsmoExec(t, ctx, db, "CREATE PARTITION FUNCTION "+QuoteName(pf)+" (int) AS RANGE RIGHT FOR VALUES (100, 200)")
	t.Cleanup(func() {
		for _, s := range schemes {
			gsmobDropPartition(t, db, s, "")
		}
		gsmobDropPartition(t, db, "", pf)
	})

	// Oracle: each partition's destination filegroup, from the catalog. ALL TO
	// also records the filegroup as NEXT USED, destination fanout + 1, which
	// is no partition and is left out.
	destinations := func(scheme string) []string {
		return liveRowsAsStrings(t, d, ctx, `
SELECT CAST(dds.destination_id AS varchar(4)) + '=' + ds.name
FROM   sys.partition_schemes ps
JOIN   sys.partition_functions pf ON pf.function_id = ps.function_id
JOIN   sys.destination_data_spaces dds ON dds.partition_scheme_id = ps.data_space_id
JOIN   sys.data_spaces ds ON ds.data_space_id = dds.data_space_id
WHERE  ps.name = @p1 AND dds.destination_id <= pf.fanout ORDER BY dds.destination_id`, scheme)
	}
	want := []string{"=1=PRIMARY", "=2=PRIMARY", "=3=PRIMARY"}

	t.Run("one filegroup for three partitions", func(t *testing.T) {
		_, err := d.CreatePartitionScheme(ctx, CreatePartitionSchemeRequest{Name: schemes[0], Function: pf, FileGroups: []string{"PRIMARY"}})
		if err != nil {
			t.Fatalf("GSMO-28: CreatePartitionScheme(FileGroups: [PRIMARY]) over 3 partitions: got %v; want success (ALL TO)", err)
		}
		if got := destinations(schemes[0]); !slices.Equal(got, want) {
			t.Errorf("GSMO-28: destinations got %v, want %v", got, want)
		}
	})
	t.Run("WithScript emits ALL TO", func(t *testing.T) {
		sctx, coll := WithScript(ctx)
		if _, err := d.CreatePartitionScheme(sctx, CreatePartitionSchemeRequest{Name: schemes[1], Function: pf, FileGroups: []string{"PRIMARY"}}); err != nil {
			t.Fatalf("CreatePartitionScheme under WithScript: %v", err)
		}
		stmts := coll.Statements()
		got := strings.Join(stmts, "\n")
		if !strings.Contains(got, "ALL TO ([PRIMARY])") {
			t.Errorf("GSMO-28: scripted CREATE PARTITION SCHEME = %q; want ALL TO ([PRIMARY])", got)
		}
		if _, err := gsmobRunScript(ctx, db, coll.String()); err != nil {
			t.Errorf("GSMO-28: scripted statement does not run: %v\n%s", err, got)
		} else if got := destinations(schemes[1]); !slices.Equal(got, want) {
			t.Errorf("GSMO-28: scripted destinations got %v, want %v", got, want)
		}
	})
	t.Run("one filegroup per partition (control)", func(t *testing.T) {
		_, err := d.CreatePartitionScheme(ctx, CreatePartitionSchemeRequest{Name: schemes[2], Function: pf, FileGroups: []string{"PRIMARY", "PRIMARY", "PRIMARY"}})
		if err != nil {
			t.Fatalf("CreatePartitionScheme with a list: %v", err)
		}
		if got := destinations(schemes[2]); !slices.Equal(got, want) {
			t.Errorf("destinations got %v, want %v", got, want)
		}
	})
}

// gsmobFloatBoundaries is the oracle for a float/real partition function:
// each boundary as float, with its stored base type, read straight from
// sys.partition_range_values.
func gsmobFloatBoundaries(t *testing.T, ctx context.Context, d *Database, pf string) (vals []float64, types []string) {
	t.Helper()
	rows, err := d.query(ctx, `
SELECT CONVERT(float, prv.value), CONVERT(nvarchar(128), SQL_VARIANT_PROPERTY(prv.value, 'BaseType'))
FROM   sys.partition_functions f JOIN sys.partition_range_values prv ON prv.function_id = f.function_id
WHERE  f.name = @p1 ORDER BY prv.boundary_id`, pf)
	if err != nil {
		t.Fatalf("oracle %s: %v", pf, err)
	}
	defer rows.Close()
	for rows.Next() {
		var v float64
		var ty string
		if err := rows.Scan(&v, &ty); err != nil {
			t.Fatal(err)
		}
		vals, types = append(vals, v), append(types, ty)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return vals, types
}

// TestGSMO44_NegativeFloatBoundariesAndExtendedProperties: CONVERT(nvarchar(max),
// CONVERT(float, <negative>), 3) is Msg 8115 on SQL Server 2022, so one
// partition function with a negative float/real boundary failed
// PartitionFunctions for the whole database, PartitionFunctionByName and
// ScriptPartitionFunction; a negative float extended property failed
// ScriptTable. (The CLR parameter default path is not covered: no CLR here.)
func TestGSMO44_NegativeFloatBoundariesAndExtendedProperties(t *testing.T) {
	db, ctx, d := gsmobHealthClinic(t, 2*time.Minute)
	base := gsmoName("b_pf44")
	fns := []struct{ name, ddl string }{
		{base + "_f", "(float) AS RANGE RIGHT FOR VALUES (-2.5, 0)"},
		{base + "_r", "(real) AS RANGE LEFT FOR VALUES (-3.4e38, -1e-5, 1)"},
	}
	t.Cleanup(func() {
		for _, f := range fns {
			gsmobDropPartition(t, db, "", f.name)
			gsmobDropPartition(t, db, "", f.name+"_copy")
		}
	})
	for _, f := range fns {
		gsmoExec(t, ctx, db, "CREATE PARTITION FUNCTION "+QuoteName(f.name)+" "+f.ddl)
	}

	checkBoundaries := func(t *testing.T, api string, pf *PartitionFunction, name string) {
		t.Helper()
		want, _ := gsmobFloatBoundaries(t, ctx, d, name)
		var got []float64
		for _, b := range pf.Boundaries {
			v, err := strconv.ParseFloat(strings.TrimSpace(b), 64)
			if err != nil {
				t.Errorf("GSMO-44: %s %s boundary %q is not a float literal", api, name, b)
				return
			}
			got = append(got, v)
		}
		if !slices.Equal(got, want) {
			t.Errorf("GSMO-44: %s %s boundaries got %v (%q), want %v", api, name, got, pf.Boundaries, want)
		}
	}

	t.Run("PartitionFunctions", func(t *testing.T) {
		all, err := d.PartitionFunctions(ctx)
		if err != nil {
			t.Fatalf("GSMO-44: PartitionFunctions with a negative float/real boundary in the database: got %v; want success", err)
		}
		for _, f := range fns {
			i := slices.IndexFunc(all, func(p *PartitionFunction) bool { return p.Name == f.name })
			if i < 0 {
				t.Errorf("GSMO-44: PartitionFunctions has no %s", f.name)
				continue
			}
			checkBoundaries(t, "PartitionFunctions", all[i], f.name)
		}
	})
	for _, f := range fns {
		t.Run("PartitionFunctionByName "+f.name[len(base):], func(t *testing.T) {
			pf, err := d.PartitionFunctionByName(ctx, f.name)
			if err != nil {
				t.Fatalf("GSMO-44: PartitionFunctionByName(%s): got %v; want success", f.name, err)
			}
			checkBoundaries(t, "PartitionFunctionByName", pf, f.name)
		})
		t.Run("ScriptPartitionFunction "+f.name[len(base):], func(t *testing.T) {
			script, err := gsmobScripter(d, ScriptCreate).ScriptPartitionFunction(ctx, f.name)
			if err != nil {
				t.Fatalf("GSMO-44: ScriptPartitionFunction(%s): got %v; want success", f.name, err)
			}
			copyName := f.name + "_copy"
			if batch, err := gsmobRunScript(ctx, db, strings.ReplaceAll(script, f.name, copyName)); err != nil {
				t.Fatalf("GSMO-44: replay of %s: %v\n%s", f.name, err, batch)
			}
			wv, wt := gsmobFloatBoundaries(t, ctx, d, f.name)
			gv, gt := gsmobFloatBoundaries(t, ctx, d, copyName)
			if !slices.Equal(gv, wv) || !slices.Equal(gt, wt) {
				t.Errorf("GSMO-44: replayed %s boundaries got %v %v, want %v %v\n%s", f.name, gv, gt, wv, wt, script)
			}
		})
	}

	t.Run("ScriptTable with a negative float extended property", func(t *testing.T) {
		s := gsmobSchema(t, ctx, db, "ep")
		src, dst := "EpSrc44", "EpDst44"
		gsmoExec(t, ctx, db,
			"CREATE TABLE "+QuoteName(s)+"."+src+" (id int NOT NULL)",
			fmt.Sprintf(`DECLARE @v sql_variant = CAST(-2.5 AS float);
EXEC sys.sp_addextendedproperty @name = N'gsmo_neg', @value = @v,
     @level0type = N'SCHEMA', @level0name = N'%s', @level1type = N'TABLE', @level1name = N'%s'`, s, src))
		script, err := gsmobScripter(d, ScriptCreate).ScriptTable(ctx, s, src)
		if err != nil {
			t.Fatalf("GSMO-44: ScriptTable with extended property CAST(-2.5 AS float): got %v; want success", err)
		}
		if batch, err := gsmobRunScript(ctx, db, strings.ReplaceAll(script, src, dst)); err != nil {
			t.Fatalf("GSMO-44: replay of the table script: %v\n%s", err, batch)
		}
		const ep = `
SELECT CONVERT(varchar(40), CONVERT(float, ep.value), 2) + ' ' + CONVERT(varchar(30), SQL_VARIANT_PROPERTY(ep.value, 'BaseType'))
FROM   sys.extended_properties ep
WHERE  ep.class = 1 AND ep.major_id = OBJECT_ID(@p1) AND ep.minor_id = 0 AND ep.name = N'gsmo_neg'`
		want := liveRowsAsStrings(t, d, ctx, ep, s+"."+src)
		got := liveRowsAsStrings(t, d, ctx, ep, s+"."+dst)
		if len(want) != 1 || !slices.Equal(got, want) {
			t.Errorf("GSMO-44: replayed extended property got %v, want %v", got, want)
		}
	})
}
