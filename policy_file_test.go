package gosmo

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// testdata/policy/file holds files of Microsoft's library 17.0: multipart,
// schedule and server were exported from policies gosmo made; sample is one of
// the policies in Microsoft's sql-server-samples repository (MIT), laid out and
// with fields left out as nothing exports it today; sample_reexported is what
// the library exports after importing that.

func policyTestFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/policy/file/" + name + ".xml")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func parsePolicyTestFile(t *testing.T, data []byte) *PolicyFile {
	t.Helper()
	f, err := ParsePolicyFile(data)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestPolicyFileIsWrittenAsMicrosoftsLibraryWritesIt(t *testing.T) {
	ssms, err := os.ReadFile("testdata/policy/ssms/policy_export.xml")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ in, want []byte }{
		"SSMS":      {ssms, ssms},
		"multipart": {policyTestFile(t, "multipart"), policyTestFile(t, "multipart")},
		"schedule":  {policyTestFile(t, "schedule"), policyTestFile(t, "schedule")},
		"server":    {policyTestFile(t, "server"), policyTestFile(t, "server")},
		"sample":    {policyTestFile(t, "sample"), policyTestFile(t, "sample_reexported")},
	} {
		got, err := FormatPolicyFile(parsePolicyTestFile(t, tc.in))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !bytes.Equal(got, tc.want) {
			i := 0
			for i < len(got) && i < len(tc.want) && got[i] == tc.want[i] {
				i++
			}
			t.Errorf("%s: differs at %d:\ngot  %q\nwant %q", name, i, got[max(0, i-60):min(len(got), i+60)], tc.want[max(0, i-60):min(len(tc.want), i+60)])
		}
	}
}

func TestParsePolicyFile(t *testing.T) {
	f := parsePolicyTestFile(t, policyTestFile(t, "schedule"))
	want := CreatePolicyRequest{
		Name: "gossms_w15_sched", Condition: "gossms_w15_opt", Facet: "IDatabaseOptions",
		Targets: []PolicyTargetSpec{{TypeSkeleton: "Server/Database", IsEnabled: true,
			Levels: []PolicyTargetLevelSpec{{TypeSkeleton: "Server/Database", Condition: "gossms_w15_db"}}}},
		EvaluationMode: PolicyOnSchedule, IsEnabled: true, ScheduleUID: "e93e31a5-91e6-4d65-9a42-6de2a39f79a6",
		RootCondition: "gossms_w15_srv", Category: "gossms_w15_cat & <co>",
		Description: "d1\r\nd2 é <&>  ", HelpText: "help", HelpLink: "http://example.com/?a=1&b=2",
	}
	if !reflect.DeepEqual(f.Policy, want) {
		t.Errorf("policy = %+v\nwant     %+v", f.Policy, want)
	}
	schedule := &CreateScheduleRequest{Name: "gossms_w15_sched", Enabled: true, UID: want.ScheduleUID, FreqType: FreqWeekly,
		FreqInterval: WeekdayMonday, FreqSubdayType: SubdayOnce, FreqRecurrenceFactor: 3,
		ActiveStartDate: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), ActiveEndTime: 235959}
	if !reflect.DeepEqual(f.Schedule, schedule) {
		t.Errorf("schedule = %+v\nwant       %+v", f.Schedule, schedule)
	}
	var conditions []string
	for _, c := range f.Conditions {
		conditions = append(conditions, c.Name+" "+c.Facet+" "+c.Expression.Text())
	}
	if want := []string{"gossms_w15_opt IDatabaseOptions @AutoClose = False", "gossms_w15_srv Server @Collation != 'x'",
		"gossms_w15_db Database @Name = 'sales'"}; !slices.Equal(conditions, want) {
		t.Errorf("conditions = %q\nwant         %q", conditions, want)
	}

	// Names with every character a URI escapes, and a string's own escapes.
	f = parsePolicyTestFile(t, policyTestFile(t, "multipart"))
	c := f.Conditions[0]
	if want := "gossms_w15_a/b_c %20'\"<&>é [x]:@=1"; c.Name != want || c.Description != "line1\r\nline2\ttab <&> \"q\"  " ||
		c.Expression.(*PolicyOperator).Right.(*PolicyConstant).Value != "it's\ta\r\nb <x> & é" {
		t.Errorf("condition = %+v, want name %q", c, want)
	}
	if i := slices.IndexFunc(f.Policy.Targets, func(t PolicyTargetSpec) bool { return t.IsEnabled }); len(f.Policy.Targets) != 8 ||
		i < 0 || f.Policy.Targets[i].TypeSkeleton != "Server/Database/Table" || len(f.Policy.Targets[i].Levels) != 2 {
		t.Errorf("targets = %+v", f.Policy.Targets)
	}
	if f.Schedule != nil || f.Policy.ScheduleUID != "" {
		t.Errorf("a policy on demand has the schedule %q, %+v", f.Policy.ScheduleUID, f.Schedule)
	}
}

func TestParsePolicyFileEncodings(t *testing.T) {
	want := parsePolicyTestFile(t, policyTestFile(t, "multipart"))
	text := strings.TrimPrefix(string(policyTestFile(t, "multipart")), "\ufeff")
	wide := func(order binary.AppendByteOrder) []byte {
		var out []byte
		for _, u := range utf16.Encode([]rune("\ufeff" + strings.Replace(text, `"utf-8"`, `"utf-16"`, 1))) {
			out = order.AppendUint16(out, u)
		}
		return out
	}
	for name, data := range map[string][]byte{"no mark": []byte(text), "UTF-16LE": wide(binary.LittleEndian), "UTF-16BE": wide(binary.BigEndian)} {
		if got := parsePolicyTestFile(t, data); !reflect.DeepEqual(got, want) {
			t.Errorf("%s reads differently", name)
		}
	}
	if _, err := ParsePolicyFile([]byte(strings.Replace(text, `"utf-8"`, `"windows-1252"`, 1))); !errors.Is(err, ErrUnsupported) {
		t.Errorf("windows-1252: %v, want ErrUnsupported", err)
	}
}

// Every schedule keeps its codes and times, spelled as the library spells them.
func TestPolicyFileSchedules(t *testing.T) {
	for _, tc := range []struct {
		s    CreateScheduleRequest
		want []string
	}{
		{CreateScheduleRequest{FreqType: FreqOnce, ActiveStartTime: 13456, ActiveEndTime: 235959, ActiveStartDate: time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC)},
			[]string{`ActiveStartTimeOfDay type="long">56960000000<`, `ActiveEndTimeOfDay type="long">863990000000<`, `FrequencyTypes">OneTime<`,
				`ActiveStartDate type="dateTime">2030-01-02T00:00:00<`, `ActiveEndDate type="dateTime">9999-12-31T00:00:00<`,
				`FrequencySubDayTypes">Unknown<`, `type="FrequencyRelativeIntervals" />`}},
		{CreateScheduleRequest{FreqType: FreqMonthlyRelative, FreqInterval: 9, FreqRelativeInterval: 16, FreqRecurrenceFactor: 2,
			FreqSubdayType: SubdayMinutes, FreqSubdayInterval: 15, ActiveStartTime: 80000, ActiveEndTime: 170000, ActiveEndDate: time.Date(2031, 12, 31, 0, 0, 0, 0, time.UTC)},
			[]string{`FrequencyTypes">MonthlyRelative<`, `FrequencyRelativeIntervals">Last<`, `FrequencySubDayTypes">Minute<`,
				`ActiveEndDate type="dateTime">2031-12-31T00:00:00<`, `ActiveEndTimeOfDay type="long">612000000000<`}},
		{CreateScheduleRequest{FreqType: FreqMonthly, FreqInterval: 31, FreqSubdayType: SubdayOnce}, []string{`FrequencyTypes">Monthly<`, `FrequencySubDayTypes">Once<`}},
		{CreateScheduleRequest{FreqType: FreqDaily, FreqSubdayType: SubdayHours}, []string{`FrequencyTypes">Daily<`, `FrequencySubDayTypes">Hour<`}},
		{CreateScheduleRequest{FreqType: FreqWeekly, FreqSubdayType: SubdaySeconds}, []string{`FrequencyTypes">Weekly<`, `FrequencySubDayTypes">Second<`}},
		{CreateScheduleRequest{FreqType: FreqAutoStart}, []string{`FrequencyTypes">AutoStart<`}},
		{CreateScheduleRequest{FreqType: FreqOnIdle, FreqRelativeInterval: 4}, []string{`FrequencyTypes">OnIdle<`, `FrequencyRelativeIntervals">Third<`}},
	} {
		f := parsePolicyTestFile(t, policyTestFile(t, "schedule"))
		tc.s.Name, tc.s.UID, tc.s.Enabled = "s", f.Policy.ScheduleUID, true
		if tc.s.ActiveStartDate.IsZero() {
			tc.s.ActiveStartDate = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		f.Schedule = &tc.s
		data, err := FormatPolicyFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range tc.want {
			if !strings.Contains(string(data), w) {
				t.Errorf("%+v is written without %s", tc.s, w)
			}
		}
		if got := parsePolicyTestFile(t, data).Schedule; !reflect.DeepEqual(got, f.Schedule) {
			t.Errorf("schedule reads back as %+v\nwant %+v", got, f.Schedule)
		}
	}
}

// The library reads an element of blanks as an empty one and then fails.
func TestPolicyFileTextsSurvive(t *testing.T) {
	for _, s := range []string{"", " ", "\t", "\n", "\r\n", " x ", "a\x01b\rc\nd\u0085\u2028", "<?char x?>", "]]>&amp;", "\ufffd"} {
		f := parsePolicyTestFile(t, policyTestFile(t, "server"))
		f.Policy.Description, f.Policy.HelpText, f.Conditions[0].Description = s, s, s
		data, err := FormatPolicyFile(f)
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		got := parsePolicyTestFile(t, data)
		if got.Policy.Description != s || got.Policy.HelpText != s || got.Conditions[0].Description != s {
			t.Errorf("%q reads back as %q", s, got.Policy.Description)
		}
		if s != "" && strings.TrimSpace(s) == "" && !strings.Contains(string(data), `<DMF:HelpText type="string">&lt;?char `) {
			t.Errorf("%q is written as blanks", s)
		}
	}
	f := parsePolicyTestFile(t, policyTestFile(t, "server"))
	f.Policy.Description = "\ufffe"
	if _, err := FormatPolicyFile(f); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("U+FFFE: %v, want ErrInvalidRequest", err)
	}
}

func TestParsePolicyFileRefusals(t *testing.T) {
	schedule, server := string(policyTestFile(t, "schedule")), string(policyTestFile(t, "server"))
	replace := func(s string, pairs ...string) string {
		t.Helper()
		for i := 0; i < len(pairs); i += 2 {
			if !strings.Contains(s, pairs[i]) {
				t.Fatalf("the file has no %q", pairs[i])
			}
			s = strings.ReplaceAll(s, pairs[i], pairs[i+1])
		}
		return s
	}
	const facetOf = `</DMF:Name><DMF:Description type="string" /><DMF:Facet type="string">`
	const mode = `type="AutomatedPolicyEvaluationMode">`
	for _, tc := range []struct{ name, file, want string }{
		{"empty", "", "holds no policy"},
		{"not XML", "SELECT 1", "holds no policy"},
		{"cut short", server[:len(server)-40], "not an XML file"},
		{"another XML", "<ShowPlanXML/>", "holds no policy"},
		{"a later version", replace(server, `DomainVersion="3"`, `DomainVersion="4"`), "format version 4"},
		{"two policies", replace(server, "</instances>", server[strings.Index(server, "<instances")+len(`<instances xmlns:sfc="http://schemas.microsoft.com/sqlserver/sfc/serialization/2007/08">`):strings.Index(server, "</instances>")]+"</instances>"), "2 policies"},
		{"no name", replace(server, `<DMF:Name type="string">gossms_w15_srv</DMF:Name><DMF:Description type="string" /><DMF:Condition `, `<DMF:Condition `), "no name"},
		{"long name", replace(server, "gossms_w15_srv<", "gossms_w15_srv"+strings.Repeat("x", 115)+"<"), "longer than 128"},
		{"long category", replace(schedule, "gossms_w15_cat &amp;", strings.Repeat("x", 129)), "longer than 128"},
		{"no condition", replace(server, `<DMF:Name type="string">gossms_w15_srv</DMF:Name><DMF:Description type="string" /><DMF:Facet`, `<DMF:Name type="string">other</DMF:Name><DMF:Facet`), `does not hold the condition "gossms_w15_srv"`},
		{"no object set", replace(server, `<DMF:Name type="string">gossms_w15_srv_ObjectSet<`, `<DMF:Name type="string">x<`), "object set"},
		{"expression", replace(server, `type="string">&lt;Operator&gt;`, `type="string">&lt;Oper`), `condition "gossms_w15_srv": the expression is not XML`},
		{"unknown property", replace(server, "&gt;Collation&lt;", "&gt;Colation&lt;"), `facet Server has no property "Colation"`},
		{"unknown facet", replace(server, `<DMF:Facet type="string">Server<`, `<DMF:Facet type="string">Sever<`), `unknown facet "Sever"`},
		{"another facet's condition", replace(server, "gossms_w15_srv"+facetOf+"Server<", "gossms_w15_srv"+facetOf+"IServerInformation<"), "is on facet IServerInformation"},
		{"unknown target", replace(server, `<DMF:TargetTypeSkeleton type="string">Server<`, `<DMF:TargetTypeSkeleton type="string">Server/Nope<`), `no target "Server/Nope"`},
		{"unknown mode", replace(server, mode+"None<", mode+"Sometimes<"), `unknown evaluation mode "Sometimes"`},
		{"unsupported mode", replace(server, mode+"None<", mode+"Enforce<"), "does not support evaluation"},
		{"enabled on demand", replace(schedule, mode+"CheckOnSchedule<", mode+"None<"), "on demand cannot be enabled"},
		{"restricted on change", replace(schedule, mode+"CheckOnSchedule<", mode+"CheckOnChanges<"), "on change cannot have a server restriction"},
		{"restriction on a database facet", replace(schedule, "gossms_w15_srv"+facetOf+"Server<", "gossms_w15_srv"+facetOf+"Database<"), "cannot restrict the server"},
		{"level condition on another class", replace(schedule, "gossms_w15_db"+facetOf+"Database<", "gossms_w15_db"+facetOf+"Login<"), "cannot restrict the target level Server/Database"},
		{"no schedule", replace(schedule, "e93e31a5-91e6-4d65-9a42-6de2a39f79a6", policyNoSchedule), "has no schedule"},
		{"bad schedule uid", replace(schedule, "e93e31a5-91e6-4d65-9a42-6de2a39f79a6", "e93e31a5'"), "not a GUID"},
		{"bad date", replace(schedule, "2026-12-22T", "2026-22-12T"), "not a date"},
		{"bad time", replace(schedule, "863990000000", "864000000000"), "past the end of the day"},
		{"bad number", replace(schedule, `FrequencyInterval type="int">2<`, `FrequencyInterval type="int">-2<`), "not a count"},
		{"bad frequency", replace(schedule, ">Weekly<", ">Fortnightly<"), "not one of its values"},
		{"bad boolean", replace(server, `<DMF:Enabled type="boolean">false<`, `<DMF:Enabled type="boolean">no<`), "not true or false"},
	} {
		_, err := ParsePolicyFile([]byte(tc.file))
		if err == nil || !strings.Contains(err.Error(), tc.want) || !errors.Is(err, ErrInvalidRequest) && !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v, want a refusal with %q", tc.name, err, tc.want)
		} else if strings.Count(err.Error(), "gosmo: ") != 1 {
			t.Errorf("%s: prefix in %v", tc.name, err)
		}
	}
	// Disabled, a policy on schedule may lack one: the library reads it too.
	parsePolicyTestFile(t, []byte(replace(server, mode+"None<", mode+"CheckOnSchedule<")))
}
