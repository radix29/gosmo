package gosmo

import (
	"database/sql/driver"
	"strings"
	"testing"
)

// moduleStateRows serves one procedure's definition, its signatures and its
// startup flag.
func moduleStateRows(startup bool, signatures ...[]driver.Value) []cannedRow {
	return []cannedRow{
		{match: "FROM   sys.procedures p\nLEFT",
			cols: []string{"definition", "ansi_nulls", "quoted_identifier", "clr", "object_id"},
			rows: [][]driver.Value{{"CREATE PROCEDURE dbo.p AS SELECT 1", true, true, false, int64(42)}}},
		{match: "sys.crypt_properties", arg: int64(42),
			cols: []string{"major_id", "schema", "name", "type_desc", "crypt_type_desc", "thumbprint", "signer"},
			rows: signatures},
		{match: "is_auto_executed", arg: int64(42), cols: []string{"is_auto_executed"},
			rows: [][]driver.Value{{startup}}},
	}
}

// TestScriptModuleStatesWhatItsDefinitionLoses: dropping a module loses its
// signatures and startup flag, and ALTER the signatures alone.
func TestScriptModuleStatesWhatItsDefinitionLoses(t *testing.T) {
	const (
		startup = "EXEC sys.sp_procoption @ProcName = N'[dbo].[p]', @OptionName = 'startup', @OptionValue = 'on';\nGO\n"
		note    = "-- WARNING: [dbo].[p] is signed, and this script leaves it unsigned. Signing it\n" +
			"-- again needs the private key of each signer:\n" +
			"--   ADD SIGNATURE TO [dbo].[p] BY CERTIFICATE [c 1];\n" +
			"--   ADD COUNTER SIGNATURE TO [dbo].[p] BY ASYMMETRIC KEY [a]]1];\n" +
			"--   SIGNATURE BY CERTIFICATE, by a signer this login cannot see (thumbprint 0x0AFF)\n" +
			"GO\n"
	)
	signatures := [][]driver.Value{
		{int64(42), "dbo", "p", "SQL_STORED_PROCEDURE", "SIGNATURE BY CERTIFICATE", []byte{1}, "c 1"},
		{int64(42), "dbo", "p", "SQL_STORED_PROCEDURE", "COUNTER SIGNATURE BY ASYMMETRIC KEY", []byte{2}, "a]1"},
		{int64(42), "dbo", "p", "SQL_STORED_PROCEDURE", "SIGNATURE BY CERTIFICATE", []byte{0x0A, 0xFF}, ""},
	}
	for _, tc := range []struct {
		name, db   string
		verb       ScriptVerb
		startup    bool
		signatures [][]driver.Value
		want       string // what follows the definition
	}{
		{"create", "master", ScriptCreate, true, signatures, startup + note},
		{"drop and create", "master", ScriptDropAndCreate, true, signatures, startup + note},
		{"alter keeps the startup flag", "master", ScriptAlter, true, signatures, note},
		{"neither", "master", ScriptDropAndCreate, false, nil, ""},
		{"outside master", "testdb", ScriptDropAndCreate, true, signatures, note},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := captureDatabase(t)
			d.Name = tc.db
			captured.reset(moduleStateRows(tc.startup, tc.signatures...)...)
			got, err := NewScripter(d, ScriptOptions{Verb: tc.verb}).ScriptStoredProcedure(t.Context(), "dbo", "p")
			if err != nil {
				t.Fatal(err)
			}
			if _, after, _ := strings.Cut(got, "AS SELECT 1\nGO\n"); after != tc.want {
				t.Errorf("after the definition:\n%s\nwant:\n%s", after, tc.want)
			}
		})
	}

	d := captureDatabase(t)
	d.Name = "master"
	captured.reset(moduleStateRows(true, signatures...)...)
	got, err := NewScripter(d, ScriptOptions{Verb: ScriptDrop}).ScriptStoredProcedure(t.Context(), "dbo", "p")
	if err != nil || got != "DROP PROCEDURE IF EXISTS [dbo].[p];\nGO\n" {
		t.Errorf("DROP = %q, %v", got, err)
	}
}
