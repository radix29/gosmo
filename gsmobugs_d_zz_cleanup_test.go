//go:build livedb && (gsmobugs || gsmobugs_d)

package gosmo

import (
	"testing"
	"time"
)

// TestGSMOd_ZZNoLeftovers runs last among group d's tests (file order): it
// drops any gsmo_gd* object an aborted earlier run of this group left behind
// and then verifies none remains.
func TestGSMOd_ZZNoLeftovers(t *testing.T) {
	db, ctx, done := gsmoLiveDB(t, 5*time.Minute)
	defer done()
	gsmoExec(t, ctx, db, `
DECLARE @s nvarchar(max) = N'';
SELECT @s += N'DROP TABLE ' + QUOTENAME(SCHEMA_NAME(schema_id)) + N'.' + QUOTENAME(name) + N';'
FROM sys.tables WHERE SCHEMA_NAME(schema_id) LIKE N'gsmo[_]gd%';
SELECT @s += N'DROP SCHEMA ' + QUOTENAME(name) + N';' FROM sys.schemas WHERE name LIKE N'gsmo[_]gd%';
SELECT @s += N'DROP USER ' + QUOTENAME(name) + N';' FROM sys.database_principals
WHERE name LIKE N'gsmo[_]gd%' AND name LIKE N'%r[_]%';
SELECT @s += N'DROP USER ' + QUOTENAME(name) + N';' FROM sys.database_principals
WHERE name LIKE N'gsmo[_]gd%' AND name NOT LIKE N'%r[_]%';
EXEC (@s);
SET @s = N'';
SELECT @s += N'ALTER DATABASE ' + QUOTENAME(name) + N' SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE ' + QUOTENAME(name) + N';'
FROM sys.databases WHERE name LIKE N'gsmo[_]gd%';
SELECT @s += N'DROP LOGIN ' + QUOTENAME(name) + N';' FROM sys.server_principals WHERE name LIKE N'gsmo[_]gd%';
EXEC (@s);`)
	gsmodCheckNoLeftovers(t, ctx, db)
}
