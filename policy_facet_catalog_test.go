package gosmo

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// The expected values below were read off SSMS and its generated scripts
// (testdata/policy/ssms), not off the catalogue.

func facetInfo(t *testing.T, name string) *PolicyFacetInfo {
	t.Helper()
	f, ok := PolicyFacetInfoByName(name)
	if !ok {
		t.Fatalf("facet %s is not in the catalogue", name)
	}
	return f
}

// TestPolicyFacetCatalogMatchesSSMSFacetList compares the catalogue with the
// list in facet_modes.txt: name|display name|modes, one line per library facet.
func TestPolicyFacetCatalogMatchesSSMSFacetList(t *testing.T) {
	data, err := os.ReadFile("testdata/policy/ssms/facet_modes.txt")
	if err != nil {
		t.Fatal(err)
	}
	bits := map[string]PolicyEvaluationMode{
		"None": PolicyOnDemand, "Enforce": PolicyOnChangePrevent,
		"CheckOnChanges": PolicyOnChangeLogOnly, "CheckOnSchedule": PolicyOnSchedule,
	}
	recorded := map[string]bool{}
	for line := range strings.Lines(string(data)) {
		parts := strings.Split(strings.TrimSpace(line), "|")
		if len(parts) != 3 {
			t.Fatalf("bad line %q", line)
		}
		var modes PolicyEvaluationMode
		for m := range strings.SplitSeq(parts[2], ", ") {
			bit, ok := bits[m]
			if !ok {
				t.Fatalf("unknown mode %q", m)
			}
			modes |= bit
		}
		if parts[0] == "IDataFilePerformanceFacet" || parts[0] == "ILogFilePerformanceFacet" {
			modes = PolicyOnSchedule // the server's, which is less than SSMS offers
		}
		f := facetInfo(t, parts[0])
		if f.DisplayName != parts[1] || f.Modes != modes {
			t.Errorf("%s = %q modes %d, want %q modes %d", f.Name, f.DisplayName, f.Modes, parts[1], modes)
		}
		if f.Description == "" || len(f.Properties) == 0 || len(f.Targets) == 0 {
			t.Errorf("%s lacks a description, properties or targets", f.Name)
		}
		recorded[f.Name] = true
	}

	var nameOnly []string
	for _, f := range PolicyFacetCatalog() {
		if recorded[f.Name] {
			continue
		}
		nameOnly = append(nameOnly, f.Name)
		if len(f.Properties) != 0 || len(f.Targets) != 0 {
			t.Errorf("%s has details but is not in SSMS's list", f.Name)
		}
	}
	slices.Sort(nameOnly)
	if want := []string{"IServerProtocolSettingsFacet", "ISurfaceAreaConfigurationForAnalysisServer",
		"ISurfaceAreaConfigurationForReportingServices", "Processor"}; !slices.Equal(nameOnly, want) {
		t.Errorf("facets known by name only = %v, want %v", nameOnly, want)
	}
}

func TestPolicyFacetCatalogIsSortedAndComplete(t *testing.T) {
	facets := PolicyFacetCatalog()
	if !slices.IsSortedFunc(facets, func(a, b *PolicyFacetInfo) int {
		return strings.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName))
	}) {
		t.Error("facets are not in display name order")
	}
	classes := []string{"Numeric", "String", "Bool", "DateTime", "Guid", "Array"}
	for _, f := range facets {
		seen := map[string]bool{}
		for _, p := range f.Properties {
			if seen[p.Name] {
				t.Errorf("%s.%s appears twice", f.Name, p.Name)
			}
			seen[p.Name] = true
			if p.DisplayName == "" || p.Description == "" || p.DisplayName != strings.TrimSpace(p.DisplayName) {
				t.Errorf("%s.%s: display name %q, description %q", f.Name, p.Name, p.DisplayName, p.Description)
			}
			if !slices.Contains(classes, p.Type.Class) || len(p.Type.Operators) == 0 {
				t.Errorf("%s.%s: type %s has class %q, operators %v", f.Name, p.Name, p.Type.Name, p.Type.Class, p.Type.Operators)
			}
			if enum := !strings.HasPrefix(p.Type.Name, "System."); enum != p.Type.IsEnum() {
				t.Errorf("%s.%s: type %s IsEnum = %v", f.Name, p.Name, p.Type.Name, p.Type.IsEnum())
			}
		}
		for _, target := range f.Targets {
			// The levels spell out the skeleton below its root.
			steps := strings.Split(target.TypeSkeleton, "/")
			if len(target.Levels) != len(steps)-1 {
				t.Errorf("%s target %s has %d levels", f.Name, target.TypeSkeleton, len(target.Levels))
				continue
			}
			for i, l := range target.Levels {
				if l.Name != steps[i+1] || l.TypeSkeleton != strings.Join(steps[:i+2], "/") || l.Object == "" {
					t.Errorf("%s target %s level %d = %+v", f.Name, target.TypeSkeleton, i, l)
				}
			}
		}
	}
}

func TestPolicyFacetCatalogDetails(t *testing.T) {
	options := facetInfo(t, "IDatabaseOptions")
	autoClose, ok := options.Property("AutoClose")
	if !ok || autoClose.DisplayName != "Auto Close" || autoClose.Type.Name != "System.Boolean" ||
		autoClose.Type.Class != "Bool" || !slices.Equal(autoClose.Type.Operators, []string{"=", "!="}) {
		t.Errorf("AutoClose = %+v", autoClose)
	}
	if _, ok := options.Property("autoclose"); ok {
		t.Error("Property ignores case; an expression's names are exact")
	}
	recovery, ok := options.Property("RecoveryModel")
	if !ok || !slices.Equal(recovery.Type.EnumValues, []PolicyEnumValue{{"Full", 1}, {"BulkLogged", 2}, {"Simple", 3}}) || recovery.Type.IsFlags {
		t.Errorf("RecoveryModel = %+v", recovery)
	}
	name, ok := options.Property("Name")
	if !ok || !slices.Contains(name.Type.Operators, "NOT LIKE") || name.Type.IsEnum() {
		t.Errorf("Name = %+v", name)
	}
	if status, ok := facetInfo(t, "Database").Property("Status"); !ok || !status.Type.IsFlags {
		t.Errorf("Database.Status = %+v, want a flags enum", status)
	}

	if options.Supports(PolicyOnChangePrevent) || !options.Supports(PolicyOnChangeLogOnly) || !options.Supports(PolicyOnDemand) {
		t.Errorf("Database Options modes = %d", options.Modes)
	}
	if !options.AppliesTo("Database") || options.AppliesTo("Table") {
		t.Error("Database Options must apply to Database only")
	}
	// The skeleton says File, the class is DataFile.
	if f := facetInfo(t, "DataFile"); !f.AppliesTo("DataFile") || f.Targets[0].Type != "FILE" {
		t.Errorf("DataFile targets = %+v", f.Targets)
	}
	if f := facetInfo(t, "Server"); len(f.Targets) != 1 || f.Targets[0].TypeSkeleton != "Server" || f.Targets[0].Levels != nil {
		t.Errorf("Server targets = %+v", f.Targets)
	}
	if n := len(facetInfo(t, "IMultipartNameFacet").Targets); n != 8 {
		t.Errorf("Multipart Name has %d targets, want 8", n)
	}

	var root []string
	for _, f := range PolicyFacetCatalog() {
		if f.CanRestrictServer {
			root = append(root, f.Name)
		}
	}
	slices.Sort(root)
	if want := []string{"IServerInformation", "IServerSettings", "Server"}; !slices.Equal(root, want) {
		t.Errorf("server restriction facets = %v, want %v", root, want)
	}
}

// A caller may sort or cut its slice without changing the next caller's.
func TestPolicyFacetCatalogReturnsItsOwnSlice(t *testing.T) {
	first := PolicyFacetCatalog()
	want := first[0]
	first[0] = nil
	if PolicyFacetCatalog()[0] != want {
		t.Error("PolicyFacetCatalog returned a shared slice")
	}
	if _, ok := PolicyFacetInfoByName("NoSuchFacet"); ok {
		t.Error("found a facet that does not exist")
	}
}

// The answers are Microsoft's library's (Condition.IsEnumerable and
// PolicyStore.EnumTargetSetConditions, 17.0, 2026-12-22).
func TestPolicyTargetLevelAccepts(t *testing.T) {
	db := facetInfo(t, "IDatabaseOptions").Targets[0].Levels[0]
	name := &PolicyAttribute{Name: "Name", TypeClass: "String"}
	x := &PolicyConstant{Type: "System.String", Value: "x"}
	cmp := func(op string, right PolicyExpr) PolicyExpr { return &PolicyOperator{Op: op, Left: name, Right: right} }
	fn := func(name string, args ...PolicyExpr) PolicyExpr { return &PolicyFunction{Name: name, Args: args} }
	for _, tc := range []struct {
		name             string
		e                PolicyExpr
		accepts, onEvent bool
	}{
		{"=", cmp("=", x), true, true},
		{"LIKE", cmp("LIKE", x), true, true},
		{"NOT LIKE in parentheses", &PolicyGroup{Expr: cmp("NOT LIKE", x)}, true, true},
		{"True", cmp("=", fn("True")), true, false},
		{"Enum", cmp("=", fn("Enum", x, x)), true, false},
		{"AND", &PolicyOperator{Op: "AND", Left: cmp("=", x), Right: cmp("!=", x)}, true, false},
		{"IN", cmp("IN", fn("Array", x)), false, false},
		{"DateTime", cmp("=", fn("DateTime", x)), false, false},
		{"a function below AND", &PolicyOperator{Op: "AND", Left: cmp("=", x), Right: cmp("=", fn("Upper", x))}, false, false},
		{"unknown", &PolicyUnknownExpr{Name: "Odd", XML: "<Odd/>"}, false, false},
	} {
		if got := db.Accepts("Database", tc.e); got != tc.accepts {
			t.Errorf("%s: Accepts = %v", tc.name, got)
		}
		if got := db.AcceptsOnChange(tc.e); got != tc.onEvent {
			t.Errorf("%s: AcceptsOnChange = %v", tc.name, got)
		}
	}
	if db.Accepts("IDatabaseOptions", cmp("=", x)) || db.Accepts("Database", nil) {
		t.Error("a logical facet, or no expression, restricts a level")
	}
	table := facetInfo(t, "Table").Targets[0].Levels[1]
	if !table.Accepts("Table", cmp("=", x)) || table.AcceptsOnChange(cmp("=", x)) {
		t.Error("a table level takes a Table condition, but not on change")
	}
}
