package gosmo

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/radix29/gosmo/tsql"
)

// hostileNames each try to leave the comment a script puts them in: a line
// break ends a -- comment, "*/" ends a /* */ one early, and "/*" opens a
// nested one that swallows the rest of the script. EVIL marks the text that
// would then run as T-SQL.
var hostileNames = []string{
	"a*/EVIL/*b",
	"a*/*/EVIL",
	"a/*b",
	"a/*/EVIL",
	"a\nEVIL",
	"a\r\nEVIL --x",
	"a\rEVIL --x", // SQL Server ends a -- comment at a bare CR too
}

// TestScriptCommentsContainHostileNames scripts objects with hostile names
// through every site that writes a name or a stored value into a comment, and
// checks the script still lexes as its author meant: no EVIL outside a
// comment, literal or quoted identifier, and nothing left open at the end —
// SURVIVE, appended after the script, must still be code.
func TestScriptCommentsContainHostileNames(t *testing.T) {
	headers := DefaultScriptOptions()
	headers.IncludeHeaders = true
	col := []*Column{{Name: "id", DataType: DataTypeInt}}
	sites := map[string]func(n string) string{
		"table header": func(n string) string {
			return buildTableScript(n, n, n, tableScriptParts{cols: col}, headers)
		},
		"FileTable header": func(n string) string {
			return buildFileTableScript(n, n, n, tableScriptParts{
				table: tableScriptOptions{IsFileTable: true, FileTableDirectory: "d"}}, headers)
		},
		"external table header": func(n string) string {
			return buildExternalTableScript(n, n, n, tableScriptParts{cols: col, table: tableScriptOptions{
				IsExternal: true, External: externalTableOptions{DataSource: "ds", FileFormat: "ff", Location: "x"}}}, nil, headers)
		},
		"database header": func(n string) string {
			sc := scripterOverDatabase(n)
			sc.opts.IncludeHeaders = true
			sc.db.server.info = &ServerInfo{ProductVersion: n}
			s, err := sc.scriptDatabaseFrom(sc.db, nil)
			if err != nil {
				t.Fatal(err)
			}
			return s
		},
		"hidden role members": func(n string) string {
			return buildDatabaseSecurityScript("d", &databaseSecurity{
				roles: []*DatabaseRole{{Name: n, ID: 5, Owner: "dbo"}}, hiddenMembers: map[int]int{5: 1}})
		},
		"database scoped configuration": func(n string) string {
			sc := scripterOverDatabase("d")
			s, err := sc.scriptDatabaseFrom(sc.db, &databaseLayout{major: 17,
				scoped: []*DatabaseScopedConfig{{Name: n, Value: "x y"}}})
			if err != nil {
				t.Fatal(err)
			}
			return s
		},
		"encrypted bound object": func(n string) string {
			return buildBoundObjectScript("RULE", n, n, "", DefaultScriptOptions())
		},
		"unscriptable index": func(n string) string {
			return scriptIndex(&Index{Name: n, Type: IndexTypeXML, KeyColumns: []IndexColumn{{Name: "doc"}}},
				qualifiedName(n, n), DataSpace{}, DefaultScriptOptions())
		},
		"index of an unknown type": func(n string) string {
			return scriptIndex(&Index{Name: n, Type: IndexType(n)}, qualifiedName(n, n), DataSpace{}, DefaultScriptOptions())
		},
		"hypothetical index": func(n string) string {
			return scriptIndex(&Index{Name: n, Type: IndexTypeNonClustered, IsHypothetical: true,
				KeyColumns: []IndexColumn{{Name: "c"}}}, qualifiedName(n, n), DataSpace{}, DefaultScriptOptions())
		},
		"built-in resource pool": func(n string) string {
			var sb strings.Builder
			systemRGScript(&sb, "ALTER RESOURCE POOL", "resource pool", n, &rgOptions{}, "")
			return sb.String()
		},
		"multi-server collector": func(n string) string {
			c := &ScriptCollector{entries: []ScriptEntry{{Server: n, SQL: "S1"}, {Server: "other", SQL: "S2"}}}
			return c.String()
		},
		"UPDATE with no updatable columns": func(n string) string {
			return buildUpdateScript(n, n, nil)
		},
		"external data source type": func(n string) string {
			return buildExternalDataSourceScript(&ExternalDataSource{Name: "ds", Type: n, Location: "x"}, DefaultScriptOptions())
		},
		"external file format row terminator": func(n string) string {
			return buildExternalFileFormatScript(&ExternalFileFormat{Name: "ff", FormatType: "DELIMITEDTEXT", RowTerminator: n},
				DefaultScriptOptions())
		},
		"external library scope": func(n string) string {
			return buildExternalLibraryScript(&ExternalLibrary{Name: "l", Scope: n}, DefaultScriptOptions())
		},
		"float16 parameter note": func(n string) string {
			return float16Note([]string{tsql.CommentSafe(n)}) // as float16Parameters scans it
		},
		"module signature note": func(n string) string {
			return strings.ReplaceAll(signatureNote(n, n, []*ModuleSignature{{Kind: SignerCertificate, Signer: n}, {CryptTypeDesc: n}}), "\nGO\n", "\n")
		},
		"extended property with no literal form": func(n string) string {
			return extendedPropertyStatement(scriptedExtProp{name: n, baseType: n, value: sql.NullString{String: "v", Valid: true},
				level: ExtendedPropertyLevel{Level0Name: n, Level1Type: "TABLE", Level1Name: n, Level2Type: "COLUMN", Level2Name: n}}, false)
		},
		"orphaned user note": func(n string) string {
			return buildUserScript(&User{Name: n, AuthType: "INSTANCE"}, DefaultScriptOptions())
		},
		"database security header": func(n string) string {
			return buildDatabaseSecurityScript(n, &databaseSecurity{})
		},
		"database security permission on an object left out": func(n string) string {
			_, tail := buildDatabaseSecurityParts("d", &databaseSecurity{grants: []securityGrant{
				{grantee: n, state: "G", permission: "SELECT", class: 1, schema: n, name: n}}},
				&grantScope{missing: map[string]bool{objectKey('o', n, n): true}})
			return tail
		},
		"database objects note on what needs an object left out": func(n string) string {
			out, _, err := scriptQueue(t.Context(), []pendingObject{
				{obj: ScriptedObject{Kind: ScriptedForeignKey, Schema: n, Name: n, Table: n}, needs: []string{objectKey('o', n, n)}},
			}, map[string]bool{objectKey('o', n, n): true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return out[0].SQL
		},
		"database objects warning a caller built": func(n string) string {
			return (&DatabaseObjectScript{Warnings: []string{"dependency cycle broken: " + n + " -> [dbo].[b]"}}).String()
		},
		"database objects dependency cycle warning": func(n string) string {
			nodes := []orderNode{{key: objectKey('o', n, "a"), schema: n, name: "a"}, {key: objectKey('o', n, "b"), schema: n, name: "b"}}
			_, warn, err := orderObjects(nodes, []orderEdge{{from: nodes[0].key, to: nodes[1].key}, {from: nodes[1].key, to: nodes[0].key}})
			if err != nil {
				t.Fatal(err)
			}
			return (&DatabaseObjectScript{Warnings: warn}).String()
		},
		"table statistic with a hidden filter": func(n string) string {
			return buildTableScript(n, n, n, tableScriptParts{cols: col, stats: []scriptedStatistic{
				{st: &Statistic{Name: n, HasFilter: true}, cols: []string{"id"}}}}, DefaultScriptOptions())
		},
		"database objects warning on a hidden statistic filter": func(n string) string {
			tbl := &Table{Schema: n, Name: n, ObjectID: 1}
			warn := hiddenStatisticWarnings(&tablePrefetch{stats: map[int][]scriptedStatistic{
				1: {{st: &Statistic{Name: n, HasFilter: true}, cols: []string{"id"}}}}}, []*Table{tbl})
			return (&DatabaseObjectScript{Warnings: warn}).String()
		},
		"database objects warning on a reference left out": func(n string) string {
			_, warn, err := scriptQueue(t.Context(), []pendingObject{
				{obj: ScriptedObject{Kind: ScriptedProcedure, Schema: n, Name: n}, late: []string{objectKey('o', n, n)},
					gen: func() (string, error) { return "SELECT 1\n", nil }},
			}, map[string]bool{objectKey('o', n, n): true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			return (&DatabaseObjectScript{Warnings: warn}).String()
		},
		"table with unsplittable ANSI_PADDING": func(n string) string {
			return buildTableScript("s", "t", "d", tableScriptParts{
				cols: []*Column{
					{Name: n, DataType: DataTypeVarChar, MaxLength: 10, IsNullable: true, paddable: true, IsANSIPaddingOff: true},
					{Name: "p", DataType: DataTypeVarChar, MaxLength: 10, IsNullable: true, paddable: true},
				},
				table: tableScriptOptions{IsMemoryOptimized: true}}, DefaultScriptOptions())
		},
		"database security unscriptable permission": func(n string) string {
			return buildDatabaseSecurityScript("d", &databaseSecurity{grants: []securityGrant{
				{grantee: n, state: "G", permission: n, class: 99, classDesc: n}}})
		},
	}
	for site, script := range sites {
		for _, n := range hostileNames {
			s := script(n)
			if strings.Contains(n, "EVIL") && !strings.Contains(strings.ToUpper(s), "EVIL") {
				t.Fatalf("%s: the name never reached the script:\n%s", site, s)
			}
			full := s + "\nSURVIVE"
			if c := codeOnly(full); strings.Contains(strings.ToUpper(c), "EVIL") || !strings.Contains(c, "SURVIVE") {
				t.Errorf("%s, name %q: the comment does not contain it; code outside comments and quotes:\n%s\nscript:\n%s",
					site, n, c, s)
			}
		}
	}
}
