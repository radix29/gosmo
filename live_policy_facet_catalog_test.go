//go:build livedb

// The embedded policy facet catalogue against what a server stores: its facet
// list, and the conditions and object sets SQL Server installed. Read-only.
//
//	go test -tags livedb . -run TestLivePolicyFacetCatalog -v \
//	  -livedb 'sqlserver://sa:PASS@host?TrustServerCertificate=true'
package gosmo

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestLivePolicyFacetCatalog(t *testing.T) {
	db, ctx, done := liveDB(t)
	t.Cleanup(done)
	srv, err := NewServer(ctx, db)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	pm := srv.Policies()

	facets, err := pm.Facets(ctx)
	if err != nil {
		t.Fatalf("Facets: %v", err)
	}
	for _, f := range facets {
		if info, ok := PolicyFacetInfoByName(f.Name); !ok {
			t.Errorf("%s is not in the catalogue", f.Name)
		} else if info.Modes != f.Modes {
			t.Errorf("%s modes = %d, server has %d", f.Name, info.Modes, f.Modes)
		}
	}
	if n := len(PolicyFacetCatalog()); n != len(facets) {
		t.Errorf("catalogue has %d facets, server %d", n, len(facets))
	}

	// Every property a system condition tests, with the type class stored.
	attribute := regexp.MustCompile(`<Attribute>\s*<TypeClass>(\w+)</TypeClass>\s*<Name>(\w+)</Name>`)
	conditions, err := pm.Conditions(ctx)
	if err != nil {
		t.Fatalf("Conditions: %v", err)
	}
	checked := 0
	for _, c := range conditions {
		if !c.IsSystem {
			continue
		}
		info, ok := PolicyFacetInfoByName(c.Facet)
		if !ok {
			t.Errorf("condition %q: facet %s is not in the catalogue", c.Name, c.Facet)
			continue
		}
		for _, m := range attribute.FindAllStringSubmatch(c.Expression, -1) {
			checked++
			if p, ok := info.Property(m[2]); !ok || p.Type.Class != m[1] {
				t.Errorf("condition %q: %s.%s is %s on the server, catalogue has %+v", c.Name, c.Facet, m[2], m[1], p)
			}
		}
		// The offline cases hold these conditions as one server stored them.
		if e, err := c.ParseExpression(); err != nil || hasUnknownPolicyExpr(e) {
			t.Errorf("condition %q parsed as %v, %v", c.Name, e, err)
		} else if written, err := FormatPolicyExpr(e); err != nil ||
			strings.Join(strings.Fields(written), "") != strings.Join(strings.Fields(c.Expression), "") {
			t.Errorf("condition %q written back as %s, %v; stored as %s", c.Name, written, err, c.Expression)
		}
	}
	if checked == 0 {
		t.Error("no system condition's property was compared")
	}

	sets, err := pm.ObjectSets(ctx)
	if err != nil {
		t.Fatalf("ObjectSets: %v", err)
	}
	compared := 0
	for _, o := range sets {
		info, ok := PolicyFacetInfoByName(o.Facet)
		if !o.IsSystem || !ok {
			continue
		}
		for _, ts := range o.TargetSets {
			compared++
			i := slices.IndexFunc(info.Targets, func(x PolicyFacetTarget) bool { return x.TypeSkeleton == ts.TypeSkeleton })
			if i < 0 || info.Targets[i].Type != ts.Type || len(info.Targets[i].Levels) != len(ts.Levels) {
				t.Errorf("object set %q: target %s (%s, %d levels) does not match the catalogue", o.Name, ts.TypeSkeleton, ts.Type, len(ts.Levels))
				continue
			}
			for j, l := range ts.Levels {
				if want := info.Targets[i].Levels[j]; l.TypeSkeleton != want.TypeSkeleton || l.Name != want.Name {
					t.Errorf("object set %q level %d = %s %s, catalogue has %+v", o.Name, j, l.TypeSkeleton, l.Name, want)
				}
			}
		}
	}
	if compared == 0 {
		t.Error("no system object set was compared")
	}
	t.Logf("%d facets, %d condition properties, %d target sets", len(facets), checked, compared)
}
