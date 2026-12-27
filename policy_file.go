package gosmo

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// policy_file.go reads and writes the XML file SSMS's Export Policy writes and
// its Import Policy reads: one policy with its object set, its conditions, its
// category's name and its Agent schedule's description. It needs no connection
// but for Policies.ExportPolicy; policy_import.go puts a file on a server.
//
// The format is Microsoft's SFC serialization in an SML-IF envelope.
// FormatPolicyFile writes what Microsoft's library writes, byte for byte
// (testdata/policy/file), except that a text of blanks only starts with a
// character code: the library cannot read back its own form of one.

// PolicyFile is one exported policy.
type PolicyFile struct {
	// Policy is the policy with its targets. Its ScheduleUID identifies the
	// schedule on the server the file came from.
	Policy CreatePolicyRequest
	// ObjectSet is the object set's name in the file. ImportPolicy gives the
	// new object set a free name instead.
	ObjectSet string
	// Conditions are the conditions Policy names: the check condition, the
	// server restriction, then those of the target levels.
	Conditions []CreatePolicyConditionRequest
	// Schedule describes the schedule, nil when the policy has none or the file
	// only names it. Its Enabled is not in the file and reads as true.
	Schedule *CreateScheduleRequest
}

const (
	policyFileDMF     = "http://schemas.microsoft.com/sqlserver/DMF/2007/08"
	policyFileVersion = "3"
	policyFileStore   = "/PolicyStore"
)

// policyFileModes are the library's names for the evaluation modes.
var policyFileModes = map[PolicyEvaluationMode]string{
	PolicyOnDemand:        "None",
	PolicyOnChangePrevent: "Enforce",
	PolicyOnChangeLogOnly: "CheckOnChanges",
	PolicyOnSchedule:      "CheckOnSchedule",
}

// The library's names for sysschedules' codes. An empty name is written as an
// empty element.
var (
	policyFileFreqs = map[int]string{0: "Unknown", int(FreqOnce): "OneTime", int(FreqDaily): "Daily", int(FreqWeekly): "Weekly",
		int(FreqMonthly): "Monthly", int(FreqMonthlyRelative): "MonthlyRelative", int(FreqAutoStart): "AutoStart", int(FreqOnIdle): "OnIdle"}
	policyFileSubdays = map[int]string{0: "Unknown", int(SubdayOnce): "Once", int(SubdaySeconds): "Second",
		int(SubdayMinutes): "Minute", int(SubdayHours): "Hour"}
	policyFileRelatives = map[int]string{0: "", 1: "First", 2: "Second", 4: "Third", 8: "Fourth", 16: "Last"}
)

// ============================================================
// Reading
// ============================================================

// ParsePolicyFile reads and validates a policy file; see PolicyFile.Validate.
// Every error wraps ErrInvalidRequest or ErrUnsupported. It reads UTF-8, and
// UTF-16 with a byte-order mark.
func ParsePolicyFile(data []byte) (*PolicyFile, error) {
	f, err := parsePolicyFile(data)
	if err != nil {
		return nil, fmt.Errorf("gosmo: read policy file: %w", err)
	}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return f, nil
}

// policyFileNode is an element of a policy file.
type policyFileNode struct {
	name     xml.Name
	attrs    []xml.Attr
	text     strings.Builder
	children []*policyFileNode
}

func (n *policyFileNode) child(local string) *policyFileNode {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name.Local == local {
			return c
		}
	}
	return nil
}

// field is the text of a property, "" for an absent one: files older than SQL
// Server 2012 lack some.
func (n *policyFileNode) field(name string) string {
	c := n.child(name)
	if c == nil {
		return ""
	}
	return decodePolicyChars(c.text.String())
}

// uri is the reference a relation holds, as spelled.
func (n *policyFileNode) uri(relation string) string {
	if u := n.child(relation).child("Reference").child("Uri"); u != nil {
		return strings.TrimSpace(u.text.String())
	}
	return ""
}

func parsePolicyFileXML(data []byte) (*policyFileNode, error) {
	wide := false
	for bom, order := range map[string]binary.ByteOrder{"\xff\xfe": binary.LittleEndian, "\xfe\xff": binary.BigEndian} {
		if rest, ok := bytes.CutPrefix(data, []byte(bom)); ok {
			units := make([]uint16, len(rest)/2)
			for i := range units {
				units[i] = order.Uint16(rest[2*i:])
			}
			data, wide = []byte(string(utf16.Decode(units))), true
			break
		}
	}
	d := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	d.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) {
		if wide {
			return in, nil
		}
		return nil, unsupportedf("the file is encoded in %s", charset)
	}
	root := &policyFileNode{}
	open := []*policyFileNode{root}
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return root, nil
		}
		if err != nil {
			if errors.Is(err, ErrUnsupported) {
				return nil, err
			}
			return nil, invalidf("not an XML file: %w", err)
		}
		at := open[len(open)-1]
		switch tok := tok.(type) {
		case xml.StartElement:
			n := &policyFileNode{name: tok.Name, attrs: slices.Clone(tok.Attr)}
			at.children = append(at.children, n)
			open = append(open, n)
		case xml.EndElement:
			open = open[:len(open)-1]
		case xml.CharData:
			at.text.Write(tok)
		}
	}
}

// policyFileObject is one serialized object, and the URI others refer to it by.
type policyFileObject struct {
	*policyFileNode
	alias string
}

// policyFileObjects collects the file's objects by class, in file order.
func policyFileObjects(root *policyFileNode) (map[string][]policyFileObject, error) {
	objects := map[string][]policyFileObject{}
	for todo := []*policyFileNode{root}; len(todo) > 0; {
		n := todo[0]
		todo = append(slices.Clone(n.children), todo[1:]...)
		if n.name.Local != "document" {
			continue
		}
		data := n.child("data")
		if data == nil || len(data.children) == 0 || data.children[0].name.Space != policyFileDMF {
			continue
		}
		info := n.child("docinfo")
		if v := info.child("version"); v != nil {
			for _, a := range v.attrs {
				if a.Name.Local == "DomainVersion" && a.Value != policyFileVersion {
					return nil, unsupportedf("the file has format version %s, only %s is supported", a.Value, policyFileVersion)
				}
			}
		}
		o := policyFileObject{policyFileNode: data.children[0]}
		if a := info.child("aliases").child("alias"); a != nil {
			o.alias = strings.TrimSpace(a.text.String())
		}
		objects[o.name.Local] = append(objects[o.name.Local], o)
	}
	return objects, nil
}

func parsePolicyFile(data []byte) (*PolicyFile, error) {
	root, err := parsePolicyFileXML(data)
	if err != nil {
		return nil, err
	}
	objects, err := policyFileObjects(root)
	if err != nil {
		return nil, err
	}
	switch n := len(objects["Policy"]); {
	case n == 0:
		return nil, invalidf("not a policy file: it holds no policy")
	case n > 1:
		return nil, unsupportedf("the file holds %d policies, not one", n)
	}
	p := objects["Policy"][0]
	req := CreatePolicyRequest{
		Name:          p.field("Name"),
		Condition:     p.field("Condition"),
		RootCondition: p.field("RootCondition"),
		Category:      p.field("PolicyCategory"),
		Description:   p.field("Description"),
		HelpText:      p.field("HelpText"),
		HelpLink:      p.field("HelpLink"),
	}
	if req.IsEnabled, err = p.boolean("Enabled"); err != nil {
		return nil, err
	}
	mode, ok := codeNamed(policyFileModes, p.field("AutomatedPolicyEvaluationMode"))
	if !ok {
		return nil, invalidf("unknown evaluation mode %q", p.field("AutomatedPolicyEvaluationMode"))
	}
	req.EvaluationMode = mode
	if uid := p.field("ScheduleUid"); uid != "" && uid != policyNoSchedule {
		if !isGUID(uid) {
			return nil, invalidf("the schedule's uid %q is not a GUID", uid)
		}
		req.ScheduleUID = uid
	}
	f := &PolicyFile{ObjectSet: p.field("ObjectSet")}
	if req.ScheduleUID != "" {
		if f.Schedule, err = p.schedule(req.ScheduleUID); err != nil {
			return nil, err
		}
	}

	i := slices.IndexFunc(objects["ObjectSet"], func(o policyFileObject) bool { return o.field("Name") == f.ObjectSet })
	if i < 0 {
		return nil, invalidf("the file does not hold the policy's object set %q", f.ObjectSet)
	}
	set := objects["ObjectSet"][i]
	req.Facet = set.field("Facet")
	for _, ts := range objects["TargetSet"] {
		if ts.uri("Parent") != set.alias {
			continue
		}
		t := PolicyTargetSpec{TypeSkeleton: ts.field("TargetTypeSkeleton")}
		if t.IsEnabled, err = ts.boolean("Enabled"); err != nil {
			return nil, err
		}
		for _, l := range objects["TargetSetLevel"] {
			if c := l.field("Condition"); c != "" && l.uri("Parent") == ts.alias {
				t.Levels = append(t.Levels, PolicyTargetLevelSpec{TypeSkeleton: l.field("TargetTypeSkeleton"), Condition: c})
			}
		}
		req.Targets = append(req.Targets, t)
	}
	f.Policy = req

	for _, name := range f.conditionNames() {
		i := slices.IndexFunc(objects["Condition"], func(o policyFileObject) bool { return o.field("Name") == name })
		if i < 0 {
			return nil, invalidf("the file does not hold the condition %q", name)
		}
		c := objects["Condition"][i]
		e, err := parsePolicyExpr(c.field("Expression"))
		if err != nil {
			return nil, fmt.Errorf("condition %q: %w", name, err)
		}
		f.Conditions = append(f.Conditions, CreatePolicyConditionRequest{Name: name, Facet: c.field("Facet"),
			Expression: e, Description: c.field("Description")})
	}
	return f, nil
}

// conditionNames are the conditions the policy names, once each, in the order
// of PolicyFile.Conditions.
func (f *PolicyFile) conditionNames() []string {
	names := []string{f.Policy.Condition}
	add := func(name string) {
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	add(f.Policy.RootCondition)
	for _, t := range f.Policy.Targets {
		for _, l := range t.Levels {
			add(l.Condition)
		}
	}
	return names
}

func (f *PolicyFile) condition(name string) *CreatePolicyConditionRequest {
	for i := range f.Conditions {
		if f.Conditions[i].Name == name {
			return &f.Conditions[i]
		}
	}
	return nil
}

// codeNamed is the key m has name under.
func codeNamed[K comparable](m map[K]string, name string) (K, bool) {
	for k, v := range m {
		if v == name {
			return k, true
		}
	}
	var zero K
	return zero, false
}

func (n *policyFileNode) boolean(name string) (bool, error) {
	switch v := n.field(name); v {
	case "true":
		return true, nil
	case "false", "":
		return false, nil
	default:
		return false, invalidf("%s is %q, not true or false", name, v)
	}
}

// schedule reads the schedule's description off the policy, nil when the file
// has none.
func (n *policyFileNode) schedule(uid string) (*CreateScheduleRequest, error) {
	var bad error
	number := func(name string) int {
		v := n.field(name)
		if v == "" {
			return 0
		}
		i, err := strconv.ParseInt(v, 10, 64)
		if err != nil || i < 0 || int64(int(i)) != i {
			bad = invalidf("%s is %q, not a count", name, v)
		}
		return int(i)
	}
	code := func(name string, names map[int]string) int {
		v := n.field(name)
		c, ok := codeNamed(names, v)
		if !ok && v != "" {
			bad = invalidf("%s is %q, which is not one of its values", name, v)
		}
		return c
	}
	date := func(name string) time.Time {
		v := n.field(name)
		if v == "" {
			return time.Time{}
		}
		day, _, _ := strings.Cut(v, "T")
		t, err := time.Parse(time.DateOnly, day)
		if err != nil {
			bad = invalidf("%s is %q, not a date", name, v)
		}
		return t
	}
	// clock turns 100 ns ticks since midnight into HHMMSS.
	clock := func(name string) int {
		s := number(name) / 10_000_000
		if s >= 24*60*60 {
			bad = invalidf("%s is %q, past the end of the day", name, n.field(name))
		}
		return s/3600*10000 + s/60%60*100 + s%60
	}
	freq := code("FrequencyTypes", policyFileFreqs)
	req := &CreateScheduleRequest{
		Name:                 n.field("Schedule"),
		Enabled:              true,
		UID:                  uid,
		FreqType:             ScheduleFreqType(freq),
		FreqInterval:         number("FrequencyInterval"),
		FreqSubdayType:       ScheduleSubdayType(code("FrequencySubDayTypes", policyFileSubdays)),
		FreqSubdayInterval:   number("FrequencySubDayInterval"),
		FreqRelativeInterval: code("FrequencyRelativeIntervals", policyFileRelatives),
		FreqRecurrenceFactor: number("FrequencyRecurrenceFactor"),
		ActiveStartDate:      date("ActiveStartDate"),
		ActiveEndDate:        date("ActiveEndDate"),
		ActiveStartTime:      clock("ActiveStartTimeOfDay"),
		ActiveEndTime:        clock("ActiveEndTimeOfDay"),
	}
	if bad != nil {
		return nil, bad
	}
	if freq == 0 {
		return nil, nil
	}
	req.ActiveEndDate = scheduleEndDate(timeToYYYYMMDD(req.ActiveEndDate))
	return req, nil
}

// ============================================================
// Validating
// ============================================================

// Validate reports what would keep the policy from working, by the rules
// Microsoft's library applies on import and the server for the most part does
// not: every condition is there, tests properties its facet has and is on a
// facet that suits its use; the facet has the targets and supports the
// evaluation mode. The facets are those of PolicyFacetCatalog. An error wraps
// ErrInvalidRequest or ErrUnsupported.
//
// Like that library, it lets a target level have a condition that
// PolicyFacetTargetLevel.Accepts would not offer: Microsoft's own sample
// policies do.
func (f *PolicyFile) Validate() error {
	if err := f.validate(); err != nil {
		return fmt.Errorf("gosmo: policy file: %w", err)
	}
	return nil
}

func (f *PolicyFile) validate() error {
	p := f.Policy
	switch {
	case p.Name == "":
		return invalidf("the policy has no name")
	case p.Condition == "":
		return invalidf("the policy has no check condition")
	case p.Facet == "":
		return invalidf("the policy has no facet")
	}
	// The procedures cut a longer name short without a word.
	long := append([]string{p.Category}, f.conditionNames()...)
	if f.Schedule != nil {
		long = append(long, f.Schedule.Name)
	}
	for _, name := range append(long, p.Name) {
		if err := policyNameFits(name); err != nil {
			return err
		}
	}
	facet, ok := PolicyFacetInfoByName(p.Facet)
	if !ok {
		return unsupportedf("unknown facet %q", p.Facet)
	}
	names := f.conditionNames()
	if len(f.Conditions) != len(names) {
		return invalidf("the file holds %d conditions, the policy uses %d", len(f.Conditions), len(names))
	}
	for _, name := range names {
		c := f.condition(name)
		if c == nil {
			return invalidf("the file does not hold the condition %q", name)
		}
		if err := c.validate(); err != nil {
			return fmt.Errorf("condition %q: %w", name, err)
		}
	}
	if c := f.condition(p.Condition); c.Facet != p.Facet {
		return invalidf("the check condition %q is on facet %s, the policy's targets are on %s", c.Name, c.Facet, p.Facet)
	}
	if _, err := policyCreateStmts(p, ""); err != nil {
		return err
	}
	for _, t := range facet.Targets {
		i := slices.IndexFunc(p.Targets, func(s PolicyTargetSpec) bool { return s.TypeSkeleton == t.TypeSkeleton })
		if i < 0 {
			continue
		}
		for _, l := range p.Targets[i].Levels {
			if l.Condition == "" {
				continue
			}
			c := f.condition(l.Condition)
			j := slices.IndexFunc(t.Levels, func(x PolicyFacetTargetLevel) bool { return x.TypeSkeleton == l.TypeSkeleton })
			if info, ok := PolicyFacetInfoByName(c.Facet); j < 0 || !ok || !info.AppliesTo(t.Levels[j].Object) {
				return invalidf("condition %q on facet %s cannot restrict the target level %s", c.Name, c.Facet, l.TypeSkeleton)
			}
		}
	}
	if !facet.Supports(p.EvaluationMode) {
		return invalidf("facet %s does not support evaluation %q", p.Facet, p.EvaluationMode)
	}
	if p.EvaluationMode == PolicyOnDemand && p.IsEnabled {
		return invalidf("a policy evaluated on demand cannot be enabled")
	}
	if p.EvaluationMode == PolicyOnSchedule && p.ScheduleUID == "" && p.IsEnabled {
		return invalidf("the policy is enabled on schedule and has no schedule")
	}
	if p.ScheduleUID != "" && !isGUID(p.ScheduleUID) {
		return invalidf("the schedule's uid %q is not a GUID", p.ScheduleUID)
	}
	if p.RootCondition != "" {
		if policyOnChange(p.EvaluationMode) {
			return invalidf("a policy evaluated on change cannot have a server restriction")
		}
		root := f.condition(p.RootCondition)
		if info, ok := PolicyFacetInfoByName(root.Facet); !ok || !info.CanRestrictServer {
			return invalidf("condition %q on facet %s cannot restrict the server", root.Name, root.Facet)
		}
	}
	return nil
}

// validate checks a condition by itself.
func (c *CreatePolicyConditionRequest) validate() error {
	facet, ok := PolicyFacetInfoByName(c.Facet)
	if !ok {
		return unsupportedf("unknown facet %q", c.Facet)
	}
	if c.Expression == nil {
		return invalidf("no expression")
	}
	if _, err := formatPolicyExpr(c.Expression); err != nil {
		return err
	}
	var missing string
	InspectPolicyExpr(c.Expression, func(e PolicyExpr) bool {
		if a, ok := e.(*PolicyAttribute); ok && missing == "" {
			if _, ok := facet.Property(a.Name); !ok {
				missing = a.Name
			}
		}
		return missing == ""
	})
	if missing != "" {
		return invalidf("facet %s has no property %q", c.Facet, missing)
	}
	return nil
}

// ============================================================
// Writing
// ============================================================

// policyFileEscape spells a name in a URI.
var policyFileEscape = strings.NewReplacer("_", "__", "/", "_/", ".", "_.", "#", "_a", ":", "_b", "?", "_c", "@", "_d")

// policyFileURIText is what the library escapes in the text of a URI, quotes
// included.
var policyFileURIText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")

func policyFileURI(parts ...string) string {
	uri := policyFileStore
	for _, p := range parts {
		uri += "/" + policyFileEscape.Replace(p)
	}
	return uri
}

const (
	policyFileNSSFC = ` xmlns:sfc="http://schemas.microsoft.com/sqlserver/sfc/serialization/2007/08"`
	policyFileNSXS  = ` xmlns:xs="http://www.w3.org/2001/XMLSchema"`
	policyFileNSSML = ` xmlns:sml="http://schemas.serviceml.org/sml/2007/02"`
	policyFileNSDMF = ` xmlns:DMF="` + policyFileDMF + `"`

	policyFileHead = "\ufeff" + `<?xml version="1.0" encoding="utf-8"?>` +
		`<model xmlns="http://schemas.serviceml.org/smlif/2007/02">` +
		`<identity><name>urn:uuid:96fe1236-abf6-4a57-b54d-e9baab394fd1</name><baseURI>http://documentcollection/</baseURI></identity>` +
		`<xs:bufferSchema` + policyFileNSXS + `><definitions` + policyFileNSSFC + `>` +
		`<document><docinfo><aliases><alias>/system/schema/DMF</alias></aliases><sfc:version DomainVersion="` + policyFileVersion + `" /></docinfo><data>` +
		`<xs:schema targetNamespace="` + policyFileDMF + `"` + policyFileNSSFC + policyFileNSSML + policyFileNSXS + ` elementFormDefault="qualified">`
	policyFileType = `<xs:element name="%s"><xs:complexType><xs:sequence>` +
		`<xs:any namespace="` + policyFileDMF + `" processContents="skip" minOccurs="0" maxOccurs="unbounded" />` +
		`</xs:sequence></xs:complexType></xs:element>`
	policyFileTail = `</instances></DMF:bufferData></xs:schema></data></document></definitions></xs:bufferSchema></model>`
)

// policyFileWriter writes the objects, and notes the classes they are of, which
// the head declares.
type policyFileWriter struct {
	strings.Builder
	classes []string
	bad     error
}

// object writes one object: relations and fields fill it.
func (w *policyFileWriter) object(class, uri string, fill func()) {
	if !slices.Contains(w.classes, class) {
		w.classes = append(w.classes, class)
	}
	w.WriteString(`<document><docinfo><aliases><alias>`)
	w.WriteString(policyFileURIText.Replace(encodePolicyChars(uri)))
	w.WriteString(`</alias></aliases><sfc:version DomainVersion="`)
	w.WriteString(policyFileVersion)
	w.WriteString(`" /></docinfo><data><DMF:`)
	w.WriteString(class)
	w.WriteString(policyFileNSDMF)
	w.WriteString(policyFileNSSFC)
	w.WriteString(policyFileNSSML)
	w.WriteString(policyFileNSXS)
	w.WriteString(`>`)
	fill()
	w.WriteString(`</DMF:`)
	w.WriteString(class)
	w.WriteString(`></data></document>`)
}

func policyFileReference(uri string) string {
	return `<sfc:Reference sml:ref="true"><sml:Uri>` + policyFileURIText.Replace(encodePolicyChars(uri)) + `</sml:Uri></sfc:Reference>`
}

func (w *policyFileWriter) relation(name, uri string) {
	w.WriteString(`<DMF:`)
	w.WriteString(name)
	w.WriteString(`>`)
	w.WriteString(policyFileReference(uri))
	w.WriteString(`</DMF:`)
	w.WriteString(name)
	w.WriteString(`>`)
}

func (w *policyFileWriter) collection(name string, uris []string) {
	w.WriteString(`<DMF:`)
	w.WriteString(name)
	w.WriteString(`><sfc:Collection>`)
	for _, u := range uris {
		w.WriteString(policyFileReference(u))
	}
	w.WriteString(`</sfc:Collection></DMF:`)
	w.WriteString(name)
	w.WriteString(`>`)
}

func (w *policyFileWriter) field(name, typ, value string) {
	w.WriteString(`<DMF:`)
	w.WriteString(name)
	w.WriteString(` type="`)
	w.WriteString(typ)
	w.WriteString(`"`)
	if value == "" {
		w.WriteString(` />`)
		return
	}
	w.WriteString(`>`)
	w.WriteString(policyXMLText.Replace(value))
	w.WriteString(`</DMF:`)
	w.WriteString(name)
	w.WriteString(`>`)
}

func (w *policyFileWriter) str(name, value string) {
	if strings.ContainsAny(value, "\ufffe\uffff") {
		w.bad = cmp.Or(w.bad, invalidf("%s has a character XML cannot hold", name))
	}
	if value != "" {
		value = encodePolicyChars(value)
	}
	w.field(name, "string", value)
}

func (w *policyFileWriter) code(name string, code int, names map[int]string) {
	v, ok := names[code]
	if !ok {
		w.bad = cmp.Or(w.bad, unsupportedf("the schedule's %s has the unknown value %d", name, code))
	}
	w.field(name, name, v)
}

func (w *policyFileWriter) condition(c *CreatePolicyConditionRequest) {
	expr, err := formatPolicyExpr(c.Expression)
	if err != nil {
		w.bad = cmp.Or(w.bad, fmt.Errorf("condition %q: %w", c.Name, err))
		return
	}
	w.object("Condition", policyFileURI("Condition", c.Name), func() {
		w.relation("Parent", policyFileStore)
		w.str("Expression", expr)
		w.str("Name", c.Name)
		w.str("Description", c.Description)
		w.str("Facet", c.Facet)
	})
}

func (w *policyFileWriter) schedule(f *PolicyFile) {
	uid, s := policyNoSchedule, &CreateScheduleRequest{}
	if f.Policy.ScheduleUID != "" {
		uid = strings.ToLower(f.Policy.ScheduleUID)
	}
	start, end := "0001-01-01", "0001-01-01"
	if f.Schedule != nil {
		s = f.Schedule
		end = "9999-12-31"
		if !s.ActiveEndDate.IsZero() {
			end = s.ActiveEndDate.Format(time.DateOnly)
		}
		if !s.ActiveStartDate.IsZero() {
			start = s.ActiveStartDate.Format(time.DateOnly)
		}
	}
	number := func(name string, v int) { w.field(name, "int", strconv.Itoa(v)) }
	clock := func(name string, hhmmss int) {
		s := hhmmss/10000*3600 + hhmmss/100%100*60 + hhmmss%100
		w.field(name, "long", strconv.FormatInt(int64(s)*10_000_000, 10))
	}
	w.field("ScheduleUid", "guid", uid)
	w.str("HelpText", f.Policy.HelpText)
	w.str("HelpLink", f.Policy.HelpLink)
	w.field("ActiveEndDate", "dateTime", end+"T00:00:00")
	clock("ActiveEndTimeOfDay", s.ActiveEndTime)
	w.field("ActiveStartDate", "dateTime", start+"T00:00:00")
	clock("ActiveStartTimeOfDay", s.ActiveStartTime)
	number("FrequencyInterval", s.FreqInterval)
	number("FrequencyRecurrenceFactor", s.FreqRecurrenceFactor)
	w.code("FrequencyRelativeIntervals", s.FreqRelativeInterval, policyFileRelatives)
	number("FrequencySubDayInterval", s.FreqSubdayInterval)
	w.code("FrequencySubDayTypes", int(s.FreqSubdayType), policyFileSubdays)
	w.code("FrequencyTypes", int(s.FreqType), policyFileFreqs)
	w.str("Schedule", s.Name)
}

// FormatPolicyFile writes a policy file SSMS can import. It does not validate
// f: a policy that breaks a rule of Validate exports as it is.
func FormatPolicyFile(f *PolicyFile) ([]byte, error) {
	p := f.Policy
	fail := func(err error) ([]byte, error) {
		return nil, fmt.Errorf("gosmo: write policy file: %w", err)
	}
	mode, ok := policyFileModes[p.EvaluationMode]
	if !ok {
		return fail(unsupportedf("unknown evaluation mode %d", int(p.EvaluationMode)))
	}
	written := map[string]bool{"": true}
	w := &policyFileWriter{}
	condition := func(name string) {
		if written[name] {
			return
		}
		written[name] = true
		if c := f.condition(name); c != nil {
			w.condition(c)
		} else {
			w.bad = cmp.Or(w.bad, invalidf("the condition %q is missing", name))
		}
	}

	set := []string{"ObjectSet", f.ObjectSet}
	w.object("Policy", policyFileURI("Policy", p.Name), func() {
		w.relation("Parent", policyFileStore)
		w.relation("PolicyCondition", policyFileURI("Condition", p.Condition))
		w.relation("PolicyObjectSet", policyFileURI(set...))
		if p.RootCondition != "" {
			w.relation("PolicyRootCondition", policyFileURI("Condition", p.RootCondition))
		}
		if p.Category != "" {
			w.relation("PolicyPolicyCategory", policyFileURI("PolicyCategory", p.Category))
		}
		w.str("Name", p.Name)
		w.str("Description", p.Description)
		w.str("Condition", p.Condition)
		w.str("ObjectSet", f.ObjectSet)
		w.str("RootCondition", p.RootCondition)
		w.str("PolicyCategory", p.Category)
		w.field("Enabled", "boolean", strconv.FormatBool(p.IsEnabled))
		w.field("AutomatedPolicyEvaluationMode", "AutomatedPolicyEvaluationMode", mode)
		w.schedule(f)
	})
	w.object("ObjectSet", policyFileURI(set...), func() {
		var uris []string
		for _, t := range p.Targets {
			uris = append(uris, policyFileURI(append(set, "TargetSet", t.TypeSkeleton)...))
		}
		w.collection("TargetSets", uris)
		w.relation("Parent", policyFileStore)
		w.str("Name", f.ObjectSet)
		w.str("Facet", p.Facet)
	})
	condition(p.Condition)
	condition(p.RootCondition)
	if p.Category != "" {
		w.object("PolicyCategory", policyFileURI("PolicyCategory", p.Category), func() {
			w.relation("Parent", policyFileStore)
			w.str("Name", p.Category)
		})
	}
	for _, t := range p.Targets {
		levels, err := t.levels()
		if err != nil {
			return fail(err)
		}
		slices.Reverse(levels) // the library's order
		target := append(slices.Clip(set), "TargetSet", t.TypeSkeleton)
		levelURI := func(l policyLevel) string {
			return policyFileURI(append(slices.Clip(target), "TargetSetLevel", l.skeleton)...)
		}
		w.object("TargetSet", policyFileURI(target...), func() {
			if len(levels) > 0 {
				var uris []string
				for _, l := range levels {
					uris = append(uris, levelURI(l))
				}
				w.collection("Levels", uris)
			}
			w.relation("Parent", policyFileURI(set...))
			w.str("TargetTypeSkeleton", t.TypeSkeleton)
			w.field("Enabled", "boolean", strconv.FormatBool(t.IsEnabled))
		})
		for _, l := range levels {
			condition(l.condition)
			w.object("TargetSetLevel", levelURI(l), func() {
				w.relation("Parent", policyFileURI(target...))
				if l.condition != "" {
					w.relation("TargetSetLevelCondition", policyFileURI("Condition", l.condition))
				}
				w.str("TargetTypeSkeleton", l.skeleton)
				w.str("LevelName", l.name)
				w.str("Condition", l.condition)
			})
		}
	}
	if w.bad != nil {
		return fail(w.bad)
	}
	var out bytes.Buffer
	out.WriteString(policyFileHead)
	for _, c := range w.classes {
		fmt.Fprintf(&out, policyFileType, c)
	}
	out.WriteString(`<DMF:bufferData` + policyFileNSDMF + `><instances` + policyFileNSSFC + `>`)
	out.WriteString(w.String())
	out.WriteString(policyFileTail)
	return out.Bytes(), nil
}

// ExportPolicy reads a policy with everything its file holds: its object set,
// conditions and Agent schedule. FormatPolicyFile turns the result into the
// file. A policy with no object set has no form in it, and is refused with
// ErrUnsupported.
//
// The schedule needs a role in SQL Server Agent, which PolicyAdministratorRole
// includes and public, who can read the rest, lacks. When a policy evaluated on
// schedule has one that is deleted, or that the login cannot see, the error is
// the schedule's, not a file without it. With another mode a deleted one is left
// out, its uid staying in the file.
func (pm Policies) ExportPolicy(ctx context.Context, name string) (*PolicyFile, error) {
	p, err := pm.PolicyByName(ctx, name)
	if err != nil {
		return nil, err
	}
	if p.ObjectSetID == 0 {
		return nil, unsupportedf("gosmo: export policy %q: the policy has no object set", name)
	}
	set, err := pm.ObjectSetByName(ctx, p.ObjectSetName)
	if err != nil {
		return nil, err
	}
	f := &PolicyFile{Policy: p.createRequest(), ObjectSet: set.Name}
	f.Policy.Facet = set.Facet
	for _, ts := range set.TargetSets {
		t := PolicyTargetSpec{TypeSkeleton: ts.TypeSkeleton, IsEnabled: ts.IsEnabled}
		for _, l := range ts.Levels {
			if l.ConditionName != "" {
				t.Levels = append(t.Levels, PolicyTargetLevelSpec{TypeSkeleton: l.TypeSkeleton, Condition: l.ConditionName})
			}
		}
		f.Policy.Targets = append(f.Policy.Targets, t)
	}
	slices.SortFunc(f.Policy.Targets, func(a, b PolicyTargetSpec) int { return strings.Compare(a.TypeSkeleton, b.TypeSkeleton) })
	for _, name := range f.conditionNames() {
		c, err := pm.ConditionByName(ctx, name)
		if err != nil {
			return nil, err
		}
		e, err := parsePolicyExpr(c.Expression)
		if err != nil {
			return nil, fmt.Errorf("gosmo: export policy %q: condition %q: %w", p.Name, name, err)
		}
		f.Conditions = append(f.Conditions, CreatePolicyConditionRequest{Name: c.Name, Facet: c.Facet, Expression: e, Description: c.Description})
	}
	if p.ScheduleUID != "" {
		s, err := pm.server.ScheduleByUID(ctx, p.ScheduleUID)
		switch {
		case errors.Is(err, ErrNotFound) && p.EvaluationMode != PolicyOnSchedule:
		case err != nil:
			return nil, err
		default:
			f.Schedule = s.createRequest()
		}
	}
	return f, nil
}

// createRequest is the request that recreates the schedule, its owner aside.
func (sch *Schedule) createRequest() *CreateScheduleRequest {
	return &CreateScheduleRequest{
		Name: sch.Name, Enabled: sch.Enabled, UID: sch.UID,
		FreqType: sch.FreqType, FreqInterval: sch.FreqInterval,
		FreqSubdayType: sch.FreqSubdayType, FreqSubdayInterval: sch.FreqSubdayInterval,
		FreqRelativeInterval: sch.FreqRelativeInterval, FreqRecurrenceFactor: sch.FreqRecurrenceFactor,
		ActiveStartDate: sch.ActiveStartDate, ActiveEndDate: sch.ActiveEndDate,
		ActiveStartTime: sch.ActiveStartTime, ActiveEndTime: sch.ActiveEndTime,
	}
}
