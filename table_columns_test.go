package gosmo

import (
	"strings"
	"testing"
)

// The column listings find the primary-key columns through the PK's own index
// (sys.key_constraints.unique_index_id). Filtering sys.indexes on
// is_primary_key made SQL Server visit every index of the table once per
// column: 2.3 s for 1000 columns and 498 indexes.
func TestColumnSelectFindsPrimaryKeyThroughKeyConstraint(t *testing.T) {
	for _, major := range []ServerVersion{SQLServer2016, SQLServer2017, SQLServer2019, SQLServer2022, SQLServer2025} {
		q := strings.Join(strings.Fields(dbAtMajor(int(major)).columnSelect()), " ")
		if !strings.Contains(q, "ic2.index_id = k.unique_index_id WHERE k.type = 'PK'") {
			t.Errorf("major %d: PK columns are not read through sys.key_constraints.unique_index_id:\n%s", major, q)
		}
		if strings.Contains(q, "is_primary_key") {
			t.Errorf("major %d: column listing filters sys.indexes on is_primary_key again", major)
		}
	}
}
