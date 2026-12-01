package gosmo

import (
	"database/sql/driver"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestServerRolesIncludeDatesInTheListing(t *testing.T) {
	s := captureServer(t, 17)
	created := time.Date(2026, 10, 20, 9, 15, 0, 0, time.UTC)
	modified := created.Add(48 * time.Hour)
	captured.reset(cannedRow{
		match: "FROM sys.server_principals r",
		cols:  []string{"name", "principal_id", "is_fixed_role", "owner", "members", "create_date", "modify_date"},
		rows: [][]driver.Value{
			{"readers", int64(20), false, "sa", `[{"v":"alice"},{"v":"bob"}]`, created, modified},
			{"sysadmin", int64(3), true, "sa", nil, created, modified},
		},
	})
	roles, err := s.ServerRoles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(roles) != 2 || roles[0].Name != "readers" || roles[0].Owner != "sa" ||
		!slices.Equal(roles[0].Members, []string{"alice", "bob"}) ||
		!roles[0].CreateDate.Equal(created) || !roles[0].ModifyDate.Equal(modified) ||
		roles[0].Server() != s || !roles[1].IsFixedRole {
		t.Fatalf("server roles lost catalog metadata: %+v", roles)
	}
	q, _ := captured.findArgs("FROM sys.server_principals r")
	if !strings.Contains(q, "r.create_date") || !strings.Contains(q, "r.modify_date") {
		t.Fatalf("listing omitted role dates: %s", q)
	}
}
