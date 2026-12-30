package gosmo

// agent_proxy.go reads SQL Server Agent proxies: the accounts a job step other
// than T-SQL can run under in place of the Agent service account.

import (
	"context"
	"fmt"
)

// AgentProxy is one row of msdb.dbo.sysproxies.
type AgentProxy struct {
	server      *Server
	ID          int
	Name        string
	IsEnabled   bool
	Description string
}

// Server returns the server the proxy belongs to.
func (p *AgentProxy) Server() *Server { return p.server }

// AgentProxies returns the proxies active for subsystem ("CmdExec",
// "PowerShell", "SSIS", ...), disabled ones included, ordered by name: what
// JobStepDefinition.ProxyName accepts for a step of that type. A TSQL step
// takes none.
//
// A sysadmin gets every one of them; anyone else, through sp_help_proxy (see
// agentRead), the ones granted to them. msdb checks a step's proxy against the
// job's owner, not the caller, so a name listed here can still be refused on
// someone else's job.
func (s *Server) AgentProxies(ctx context.Context, subsystem string) ([]*AgentProxy, error) {
	if subsystem == "" {
		return nil, invalidf("gosmo: list agent proxies: subsystem is required")
	}
	// sp_help_proxy takes @subsystem_name only together with @name. Its result
	// set is stepProcSelect's.
	q := agentRead(`
SELECT p.proxy_id, p.name, p.enabled, ISNULL(p.description, '')
FROM   msdb.dbo.sysproxies p
JOIN   msdb.dbo.sysproxysubsystem ps ON ps.proxy_id = p.proxy_id
JOIN   msdb.dbo.syssubsystems ss ON ss.subsystem_id = ps.subsystem_id
WHERE  ss.subsystem = @p1
ORDER  BY p.name`, `
DECLARE @login nvarchar(256) = SUSER_SNAME();
DECLARE @proxies TABLE (proxy_id int, name sysname, credential_identity nvarchar(max),
  enabled int, description nvarchar(max), user_sid varbinary(85),
  credential_id int, credential_identity_exists int);
INSERT INTO @proxies EXECUTE msdb.dbo.sp_help_proxy @subsystem_name = @p1, @name = @login;
SELECT p.proxy_id, p.name, p.enabled, ISNULL(p.description, '')
FROM   @proxies p
ORDER  BY p.name`)

	return readAll(ctx, s, scanAgentProxy, q, []any{subsystem}, fmt.Sprintf("list agent proxies for %s", subsystem))
}

// scanAgentProxy scans one AgentProxies row.
func scanAgentProxy(s *Server, scan func(...any) error) (*AgentProxy, error) {
	p := &AgentProxy{server: s}
	if err := scan(&p.ID, &p.Name, &p.IsEnabled, &p.Description); err != nil {
		return nil, err
	}
	return p, nil
}
