package gosmo

import (
	"bytes"
	"cmp"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// policy_facet_catalog.go is what the server does not store about a facet
// (see policy_management.go): its display name, properties and their types,
// and the objects it applies to. It is a copy of what Microsoft's policy
// library reports, so it needs no connection and no permission.
//
// policy_facet_catalog.json.gz is generated on Windows by
// scripts/policy-facet-catalog.ps1; never hand-edit it. The library is the one
// SQL Server 2025's setup installs (17.0). It knows properties and enum
// members an older server lacks, and SSMS's own library is newer still.

//go:embed policy_facet_catalog.json.gz
var policyFacetCatalogGzip []byte

// PolicyFacetInfo describes a facet: what a condition on it can test and what
// a policy on it can target.
type PolicyFacetInfo struct {
	// Name is the internal name (IDatabaseOptions), the one the server stores;
	// DisplayName is SSMS's (Database Options).
	Name        string
	DisplayName string
	Description string
	// Modes is a mask of the evaluation modes the facet supports besides on
	// demand, as PolicyFacet.Modes. Supports tests it. SSMS also offers log
	// only for Data File Performance and Log File Performance, but the server
	// watches no event for them, so such a policy would never run.
	Modes PolicyEvaluationMode
	// CanRestrictServer reports whether a condition on the facet can be a
	// policy's server restriction.
	CanRestrictServer bool
	// Targets are the target sets of an object set on the facet, by type
	// skeleton.
	Targets []PolicyFacetTarget
	// Properties are what a condition can test, by name. Four facets the
	// server lists are unknown to Microsoft's library, so SSMS does not show
	// them: they have a name and modes, and no Targets or Properties.
	Properties []PolicyFacetProperty
}

// PolicyFacetTarget is one kind of object a facet applies to. TypeSkeleton and
// Type are what PolicyTargetSet stores.
type PolicyFacetTarget struct {
	TypeSkeleton string
	Type         string
	// Object is the SMO class of the target: DataFile, where the skeleton
	// ends in File.
	Object string
	// Levels are the steps of TypeSkeleton below its root, outermost first.
	// Empty for a target that is the root itself (Server).
	Levels []PolicyFacetTargetLevel
}

// PolicyFacetTargetLevel is one level of a target. TypeSkeleton and Name are
// what PolicyTargetSetLevel stores.
type PolicyFacetTargetLevel struct {
	TypeSkeleton string
	Name         string
	// Object is the SMO class at this level.
	Object string
}

// Accepts reports whether a condition on facet testing e can restrict the
// level, by the rule of Microsoft's library: the facet is the level's own class
// (Database, not Database Options, though both apply to a database), and e
// becomes a filter on a query, which IN, NOT IN and every function other than
// True, False and Enum cannot. The server does not check it. It checks another
// rule for a policy evaluated on change: see AcceptsOnChange.
func (l PolicyFacetTargetLevel) Accepts(facet string, e PolicyExpr) bool {
	if facet != l.Object || e == nil {
		return false
	}
	ok := true
	InspectPolicyExpr(e, func(e PolicyExpr) bool {
		switch e := e.(type) {
		case *PolicyOperator:
			ok = ok && e.Op != "IN" && e.Op != "NOT IN"
		case *PolicyFunction:
			ok = ok && (e.Name == "True" || e.Name == "False" || e.Name == "Enum")
		case *PolicyUnknownExpr:
			ok = false
		}
		return ok
	})
	return ok
}

// AcceptsOnChange reports whether a condition testing e can restrict the level
// for a policy evaluated on change: only a database can be restricted, by a
// comparison of its name (PolicyNameCondition). The server refuses any other,
// and a second restricted level, with Msg 34016.
func (l PolicyFacetTargetLevel) AcceptsOnChange(e PolicyExpr) bool {
	kind, _ := PolicyNameCondition(e)
	return l.Name == "Database" && kind != 0
}

// PolicyFacetProperty is a property a condition can test.
type PolicyFacetProperty struct {
	Name string
	// DisplayName is not unique within a facet: tell properties apart by Name.
	DisplayName string
	// Description may have several lines.
	Description string
	Type        *PolicyPropertyType
}

// PolicyPropertyType is the .NET type of a facet property.
type PolicyPropertyType struct {
	// Name is the full type name, System.Boolean or
	// Microsoft.SqlServer.Management.Smo.RecoveryModel. A condition's
	// expression spells an enum's this way.
	Name string
	// Class is the type class a condition's expression gives the property:
	// Numeric, String, Bool, DateTime, Guid or Array. An enum is Numeric.
	Class string
	// Operators are the comparisons the type supports, as T-SQL spells them:
	// "=", "NOT IN". An enum has only "=" and "!=". SSMS 22 also offers >= and
	// the like for CompatibilityLevel, but the library here fails to evaluate
	// them.
	Operators []string
	// EnumValues are an enum's members in value order, nil for any other type.
	EnumValues []PolicyEnumValue
	// IsFlags reports an enum whose members combine as a bit mask.
	IsFlags bool
}

// IsEnum reports whether the type is an enum.
func (t *PolicyPropertyType) IsEnum() bool { return len(t.EnumValues) > 0 }

// PolicyEnumValue is a member of an enum. Two members can share a Value.
type PolicyEnumValue struct {
	Name  string
	Value int64
}

// Supports reports whether a policy on the facet may use mode. On demand is
// always allowed.
func (f *PolicyFacetInfo) Supports(mode PolicyEvaluationMode) bool {
	return f.Modes&mode == mode
}

// AppliesTo reports whether the facet has a target of the SMO class object
// ("Database").
func (f *PolicyFacetInfo) AppliesTo(object string) bool {
	return slices.ContainsFunc(f.Targets, func(t PolicyFacetTarget) bool { return t.Object == object })
}

// Property returns the property with the given name.
func (f *PolicyFacetInfo) Property(name string) (*PolicyFacetProperty, bool) {
	for i := range f.Properties {
		if f.Properties[i].Name == name {
			return &f.Properties[i], true
		}
	}
	return nil, false
}

// PolicyFacetCatalog returns every facet, by display name. It reads nothing
// from a server: Policies.Facets is the server's own list. The facets are
// shared between callers and must not be modified.
func PolicyFacetCatalog() []*PolicyFacetInfo {
	return slices.Clone(policyFacetCatalog().facets)
}

// PolicyFacetInfoByName returns the facet with the given internal name, the
// one PolicyCondition.Facet and PolicyObjectSet.Facet carry. It is shared and
// must not be modified. A server newer than the catalogue may have a facet
// that is not in it.
func PolicyFacetInfoByName(name string) (*PolicyFacetInfo, bool) {
	f, ok := policyFacetCatalog().byName[name]
	return f, ok
}

type policyFacetIndex struct {
	facets []*PolicyFacetInfo
	byName map[string]*PolicyFacetInfo
	types  map[string]*PolicyPropertyType
}

// policyFacetCatalog decodes the embedded catalogue on first use. Its content
// is fixed at build time, so a failure is a broken build, not an error to
// return.
var policyFacetCatalog = sync.OnceValue(func() policyFacetIndex {
	idx, err := decodePolicyFacetCatalog(policyFacetCatalogGzip)
	if err != nil {
		panic(fmt.Sprintf("gosmo: embedded policy facet catalog: %v", err))
	}
	return idx
})

func decodePolicyFacetCatalog(data []byte) (policyFacetIndex, error) {
	var file struct {
		Types map[string]struct {
			Class  string
			Ops    []string
			Flags  bool
			Values []PolicyEnumValue
		}
		Facets []struct {
			Name    string
			Display string
			Desc    string
			Modes   PolicyEvaluationMode
			Root    bool
			Targets []struct {
				Skeleton string
				Type     string
				Object   string
				Levels   []struct{ Skeleton, Name, Object string }
			}
			Props []struct{ Name, Display, Desc, Type string }
		}
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return policyFacetIndex{}, err
	}
	if err := json.NewDecoder(zr).Decode(&file); err != nil {
		return policyFacetIndex{}, err
	}

	types := make(map[string]*PolicyPropertyType, len(file.Types))
	for name, t := range file.Types {
		types[name] = &PolicyPropertyType{Name: name, Class: t.Class, Operators: t.Ops, EnumValues: t.Values, IsFlags: t.Flags}
	}
	idx := policyFacetIndex{byName: make(map[string]*PolicyFacetInfo, len(file.Facets)), types: types}
	for _, in := range file.Facets {
		f := &PolicyFacetInfo{Name: in.Name, DisplayName: in.Display, Description: in.Desc,
			Modes: in.Modes, CanRestrictServer: in.Root}
		for _, t := range in.Targets {
			target := PolicyFacetTarget{TypeSkeleton: t.Skeleton, Type: t.Type, Object: t.Object}
			for _, l := range t.Levels {
				target.Levels = append(target.Levels, PolicyFacetTargetLevel{TypeSkeleton: l.Skeleton, Name: l.Name, Object: l.Object})
			}
			f.Targets = append(f.Targets, target)
		}
		for _, p := range in.Props {
			t := types[p.Type]
			if t == nil {
				return policyFacetIndex{}, fmt.Errorf("%s.%s has undescribed type %q", in.Name, p.Name, p.Type)
			}
			f.Properties = append(f.Properties, PolicyFacetProperty{Name: p.Name, DisplayName: p.Display, Description: p.Desc, Type: t})
		}
		idx.facets = append(idx.facets, f)
		idx.byName[f.Name] = f
	}
	slices.SortFunc(idx.facets, func(a, b *PolicyFacetInfo) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName)), cmp.Compare(a.Name, b.Name))
	})
	return idx, nil
}
