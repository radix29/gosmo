package gosmo

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
	"testing/synctest"
)

func TestEffectiveServerPermissionsCompletionDiscardsFailedRead(t *testing.T) {
	completionErr := errors.New("driver completion failed")
	for _, tc := range []struct {
		name      string
		cancelled bool
		closeErr  error
		wantErr   error
	}{
		{name: "healthy"},
		{name: "cancelled", cancelled: true, wantErr: context.Canceled},
		{name: "driver error", closeErr: completionErr, wantErr: completionErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				connector := &mappingCompletionConnector{match: "fn_my_permissions", closeErr: tc.closeErr}
				if tc.cancelled {
					connector.cancel = cancel
				}
				pool := sql.OpenDB(connector)
				defer pool.Close()
				captured.reset(cannedRow{
					match: connector.match,
					cols:  []string{"entity", "subentity", "permission"},
					row:   []driver.Value{"server", "", "VIEW SERVER STATE"},
				})
				s := &Server{db: pool}
				perms, err := s.EffectiveServerPermissions(ctx, "app_reader")
				if !connector.scanned {
					t.Fatal("fixture did not scan the final effective permission field")
				}
				if tc.wantErr != nil {
					if !errors.Is(err, tc.wantErr) || perms != nil {
						t.Fatalf("failed effective read presented as success: perms=%v err=%v", perms, err)
					}
					if stats := pool.Stats(); stats.OpenConnections != 0 {
						t.Fatalf("failed impersonated read returned its connection to the pool: %+v", stats)
					}
				} else {
					if err != nil || len(perms) != 1 || perms[0].Entity != "server" ||
						perms[0].Permission != "VIEW SERVER STATE" {
						t.Fatalf("healthy effective permissions lost: perms=%v err=%v", perms, err)
					}
					if stats := pool.Stats(); stats.Idle != 1 {
						t.Fatalf("healthy impersonated read discarded its connection: %+v", stats)
					}
				}
			})
		})
	}
}
