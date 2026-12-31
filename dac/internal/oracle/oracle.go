// Package oracle judges gosmo's DACPAC and BACPAC code with Microsoft's
// sqlpackage. It is used by tests only, and shares no code with what it
// judges: a mistake in our reader must not hide itself.
//
// Three comparisons, each finding what the others miss:
//
//   - [Tool.SchemaDiff], the strict oracle: what sqlpackage would change to
//     make a database, or another package, equal to a package, with every
//     option set to notice.
//   - [ModelDiff]: two model.xml compared element by element. It finds what no
//     deployment option looks at (scriptBlindSpots in the tests lists those).
//   - [RowsDiff]: the rows of two bacpacs, as sorted rows.
package oracle

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Tool runs Microsoft's sqlpackage.
type Tool struct {
	Path string // the executable
}

// FindTool looks sqlpackage up on the PATH.
func FindTool() (*Tool, error) {
	p, err := exec.LookPath("sqlpackage")
	if err != nil {
		return nil, fmt.Errorf("oracle: find sqlpackage: %w", err)
	}
	return &Tool{Path: p}, nil
}

// Server is a SQL Server that sqlpackage signs in to with a password.
type Server struct {
	Host           string // a name or an address
	Port           string
	User, Password string
}

// address is s as sqlpackage takes it. A name is resolved to its IPv4 address:
// sqlpackage tries the IPv6 ones first, and waits 15 s for those that do not
// answer.
func (s Server) address(ctx context.Context) string {
	host := s.Host
	if ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", s.Host); err == nil && len(ips) > 0 {
		host = ips[0].String()
	}
	return "tcp:" + host + "," + s.Port
}

func (s Server) source(ctx context.Context, database string) []string {
	return []string{"/SourceServerName:" + s.address(ctx), "/SourceDatabaseName:" + database,
		"/SourceUser:" + s.User, "/SourcePassword:" + s.Password, "/SourceTrustServerCertificate:True"}
}

func (s Server) target(ctx context.Context, database string) []string {
	return []string{"/TargetServerName:" + s.address(ctx), "/TargetDatabaseName:" + database,
		"/TargetUser:" + s.User, "/TargetPassword:" + s.Password, "/TargetTrustServerCertificate:True"}
}

// RefusedError is sqlpackage ending with a failure, and what it said.
type RefusedError struct {
	Action string
	Output string
	Err    error
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("oracle: sqlpackage %s: %v\n%s", e.Action, e.Err, e.Output)
}

func (e *RefusedError) Unwrap() error { return e.Err }

// runLimit ends a sqlpackage that hangs, as its Import does for some tables.
// A good run takes a minute or two, more on a server short of memory.
const runLimit = 10 * time.Minute

func (t *Tool) run(ctx context.Context, action string, args ...string) error {
	ctx, cancel := context.WithTimeoutCause(ctx, runLimit, fmt.Errorf("sqlpackage did not end in %v", runLimit))
	defer cancel()
	out, err := exec.CommandContext(ctx, t.Path, append([]string{"/Action:" + action}, args...)...).CombinedOutput()
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*exec.ExitError](err); !ok || ctx.Err() != nil {
		return fmt.Errorf("oracle: run sqlpackage %s: %w", action, errors.Join(err, context.Cause(ctx)))
	}
	return &RefusedError{Action: action, Output: string(out), Err: err}
}

// Extract writes database to file as a dacpac, leaving nothing out.
func (t *Tool) Extract(ctx context.Context, s Server, database, file string) error {
	return t.run(ctx, "Extract", append(s.source(ctx, database), "/TargetFile:"+file, "/OverwriteFiles:True",
		"/p:IgnorePermissions=False", "/p:IgnoreExtendedProperties=False", "/p:IgnoreUserLoginMappings=False")...)
}

// Export writes database to file as a bacpac.
func (t *Tool) Export(ctx context.Context, s Server, database, file string) error {
	return t.run(ctx, "Export", append(s.source(ctx, database), "/TargetFile:"+file, "/OverwriteFiles:True")...)
}

// Import creates database from a bacpac.
func (t *Tool) Import(ctx context.Context, s Server, file, database string) error {
	return t.run(ctx, "Import", append(s.target(ctx, database), "/SourceFile:"+file)...)
}

// Publish deploys a dacpac to database, permissions and role members included.
func (t *Tool) Publish(ctx context.Context, s Server, file, database string, properties ...string) error {
	args := append(s.target(ctx, database), "/SourceFile:"+file)
	for _, p := range properties {
		args = append(args, "/p:"+p)
	}
	return t.run(ctx, "Publish", args...)
}

// strict makes Script notice everything it can. By default it plans nothing
// for a package that has lost a table, a procedure and every permission.
var strict = []string{
	"DropConstraintsNotInSource=True", "DropDmlTriggersNotInSource=True", "DropExtendedPropertiesNotInSource=True",
	"DropIndexesNotInSource=True", "DropObjectsNotInSource=True", "DropPermissionsNotInSource=True",
	"DropRoleMembersNotInSource=True", "DropStatisticsNotInSource=True",

	"IgnoreAnsiNulls=False", "IgnoreAuthorizer=False", "IgnoreColumnCollation=False", "IgnoreColumnOrder=False",
	"IgnoreComments=False", "IgnoreCryptographicProviderFilePath=False", "IgnoreDdlTriggerOrder=False",
	"IgnoreDdlTriggerState=False", "IgnoreDefaultSchema=False", "IgnoreDmlTriggerOrder=False",
	"IgnoreDmlTriggerState=False", "IgnoreExtendedProperties=False", "IgnoreFileAndLogFilePath=False",
	"IgnoreFilegroupPlacement=False", "IgnoreFileSize=False", "IgnoreFillFactor=False",
	"IgnoreFullTextCatalogFilePath=False", "IgnoreIdentitySeed=False", "IgnoreIncrement=False",
	"IgnoreIndexOptions=False", "IgnoreIndexPadding=False", "IgnoreKeywordCasing=False",
	"IgnoreLockHintsOnIndexes=False", "IgnoreLoginSids=False", "IgnoreNotForReplication=False",
	"IgnoreObjectPlacementOnPartitionScheme=False", "IgnorePartitionSchemes=False", "IgnorePermissions=False",
	"IgnoreQuotedIdentifiers=False", "IgnoreRoleMembership=False", "IgnoreRouteLifetime=False",
	"IgnoreSemicolonBetweenStatements=False", "IgnoreSensitivityClassifications=False", "IgnoreTableOptions=False",
	"IgnoreTablePartitionOptions=False", "IgnoreUserSettingsObjects=False", "IgnoreWhitespace=False",
	"IgnoreWithNocheckOnCheckConstraints=False", "IgnoreWithNocheckOnForeignKeys=False",

	"ScriptDatabaseOptions=True", "ScriptDatabaseCollation=True", "ScriptDatabaseCompatibility=True",

	// The package's own scripts run every time; they are not a difference.
	"IgnorePreDeployScript=True", "IgnorePostDeployScript=True",

	// Plan the change rather than refuse to.
	"AllowIncompatiblePlatform=True", "BlockOnPossibleDataLoss=False", "AllowUnsafeRowLevelSecurityDataMovement=True",
	"DoNotAlterReplicatedObjects=False", "DoNotAlterChangeDataCaptureObjects=False",
}

// SchemaDiff is what sqlpackage would do to database to make it equal to the
// package file; empty when there is no difference. A package it will not read
// is a [RefusedError].
func (t *Tool) SchemaDiff(ctx context.Context, s Server, file, database string) ([]string, error) {
	return t.script(ctx, file, s.target(ctx, database))
}

// PackageDiff is SchemaDiff with a second package in place of the database. It
// needs no server.
func (t *Tool) PackageDiff(ctx context.Context, file, target string) ([]string, error) {
	return t.script(ctx, file, []string{"/TargetFile:" + target, "/TargetDatabaseName:target"})
}

func (t *Tool) script(ctx context.Context, file string, target []string) ([]string, error) {
	dir, err := os.MkdirTemp("", "oracle")
	if err != nil {
		return nil, fmt.Errorf("oracle: %w", err)
	}
	defer os.RemoveAll(dir)
	script, report := filepath.Join(dir, "script.sql"), filepath.Join(dir, "report.xml")
	args := append([]string{"/SourceFile:" + file, "/DeployScriptPath:" + script, "/DeployReportPath:" + report}, target...)
	for _, p := range strict {
		args = append(args, "/p:"+p)
	}
	if err := t.run(ctx, "Script", args...); err != nil {
		return nil, err
	}
	sql, err := os.ReadFile(script)
	if err != nil {
		return nil, fmt.Errorf("oracle: %w", err)
	}
	rep, err := os.ReadFile(report)
	if err != nil {
		return nil, fmt.Errorf("oracle: %w", err)
	}
	ops, err := reportOperations(rep)
	if err != nil {
		return nil, err
	}
	stmts, err := scriptStatements(string(sql))
	if err != nil {
		return nil, err
	}
	// The report has no word for a changed database option; the script has.
	return append(ops, stmts...), nil
}

// reportOperations lists the operations and alerts of a DeployReport.
func reportOperations(report []byte) ([]string, error) {
	var r struct {
		Alerts []struct {
			Name   string `xml:"Name,attr"`
			Issues []struct {
				Value string `xml:"Value,attr"`
			} `xml:"Issue"`
		} `xml:"Alerts>Alert"`
		Operations []struct {
			Name  string `xml:"Name,attr"`
			Items []struct {
				Value string `xml:"Value,attr"`
				Type  string `xml:"Type,attr"`
			} `xml:"Item"`
		} `xml:"Operations>Operation"`
	}
	if err := xml.Unmarshal(bytes.TrimPrefix(report, []byte("\ufeff")), &r); err != nil {
		return nil, fmt.Errorf("oracle: read deployment report: %w", err)
	}
	var out []string
	for _, a := range r.Alerts {
		for _, i := range a.Issues {
			out = append(out, "alert "+a.Name+": "+i.Value)
		}
	}
	for _, o := range r.Operations {
		for _, i := range o.Items {
			out = append(out, o.Name+" "+i.Type+" "+i.Value)
		}
	}
	return out, nil
}

// scriptStatements lists the batches of a deployment script that do something:
// all but the fixed head, the messages and the settings.
func scriptStatements(script string) ([]string, error) {
	script = strings.ReplaceAll(script, "\r\n", "\n")
	const use = "\nUSE [$(DatabaseName)];\n"
	head, body, ok := strings.Cut(script, use)
	if !ok {
		return nil, errors.New("oracle: the deployment script has no USE statement")
	}
	var out []string
	// What changes the database itself comes before USE.
	_, before, ok := strings.Cut(head, "SET NOEXEC ON;\n    END\n")
	if !ok {
		return nil, errors.New("oracle: the deployment script has no SQLCMD check")
	}
	for _, b := range strings.Split(before+"\nGO\n"+body, "\nGO") {
		b = strings.TrimSpace(b)
		switch {
		case b == "", b == "USE [master];",
			// Written for every package with a selective XML index, needed or not.
			strings.HasPrefix(b, "EXECUTE sys.sp_db_selective_xml_index ") && !strings.Contains(b, "\n"), strings.HasPrefix(b, "PRINT N'") && !strings.Contains(b, "\n"),
			strings.HasPrefix(b, "SET ANSI_NULLS") && !strings.Contains(b, "\n"),
			strings.HasPrefix(b, "SET QUOTED_IDENTIFIER") && !strings.Contains(b, "\n"):
		default:
			out = append(out, b)
		}
	}
	return out, nil
}
