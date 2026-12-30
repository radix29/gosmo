//go:build livedb

package gosmo

import (
	"errors"
	"io"
)

// The reads TestSweepCoversEveryRead found the sweep missing (2026-12-26):
// each takes an argument the reflective half has no value for, or is on a type
// it is not pointed at.

// sweepDatabaseReads drives them on the scratch database's own objects, so a
// not-found is a failure unless the read says otherwise.
func sweepDatabaseReads(sw *sweep, d *Database) {
	ctx := sw.ctx
	const parent, child = "sweep_parent", "sweep_child"

	// By name: the object sweepSchema created.
	sw.call("Database.TableByName", func() error { return errOnly(d.TableByName(ctx, "dbo", parent)) })
	sw.call("Database.ViewByName", func() error { return errOnly(d.ViewByName(ctx, "dbo", "sweep_view")) })
	sw.call("Database.StoredProcedureByName", func() error { return errOnly(d.StoredProcedureByName(ctx, "dbo", "usp_sweep")) })
	sw.call("Database.SequenceByName", func() error { return errOnly(d.SequenceByName(ctx, "dbo", "sweep_seq")) })
	sw.call("Database.SynonymByName", func() error { return errOnly(d.SynonymByName(ctx, "dbo", "sweep_syn")) })
	sw.call("Database.UserDefinedTableTypeByName", func() error { return errOnly(d.UserDefinedTableTypeByName(ctx, "dbo", "sweep_tabletype")) })
	sw.call("Database.SecurityPolicyByName", func() error { return errOnly(d.SecurityPolicyByName(ctx, "app", "sweep_policy")) })
	sw.call("Database.SchemaByName", func() error { return errOnly(d.SchemaByName(ctx, "app")) })
	sw.call("Database.RoleByName", func() error { return errOnly(d.RoleByName(ctx, "sweep_role")) })
	sw.call("Database.UserByName", func() error { return errOnly(d.UserByName(ctx, "sweep_user")) })
	sw.call("Database.DatabaseTriggerByName", func() error { return errOnly(d.DatabaseTriggerByName(ctx, "trg_sweep_ddl")) })
	sw.call("Database.PartitionFunctionByName", func() error { return errOnly(d.PartitionFunctionByName(ctx, "sweep_pf")) })
	sw.call("Database.PartitionSchemeByName", func() error { return errOnly(d.PartitionSchemeByName(ctx, "sweep_ps")) })
	sw.call("Database.ColumnMasterKeyByName", func() error { return errOnly(d.ColumnMasterKeyByName(ctx, "sweep_cmk")) })
	sw.call("Database.ColumnEncryptionKeyByName", func() error { return errOnly(d.ColumnEncryptionKeyByName(ctx, "sweep_cek")) })

	// Not in the scratch database: a server audit and a master key would have
	// to be made for them.
	sw.absent("Database.DatabaseAuditSpecificationByName", func() error { return errOnly(d.DatabaseAuditSpecificationByName(ctx, sweepAbsent)) })
	sw.absent("Database.DatabaseScopedCredentialByName", func() error { return errOnly(d.DatabaseScopedCredentialByName(ctx, sweepAbsent)) })

	// By schema, object or principal.
	sw.call("Database.TablesBySchema", func() error { return errOnly(d.TablesBySchema(ctx, "dbo")) })
	sw.call("Database.ViewsInSchema", func() error { return errOnly(d.ViewsInSchema(ctx, "dbo")) })
	sw.call("Database.ObjectColumns", func() error { return errOnly(d.ObjectColumns(ctx, "dbo", parent)) })
	sw.call("Database.ObjectTriggers", func() error { return errOnly(d.ObjectTriggers(ctx, "dbo", child)) })
	sw.call("Database.IndexSummaries", func() error { return errOnly(d.IndexSummaries(ctx, "dbo", child)) })
	sw.call("Database.KeySummaries", func() error { return errOnly(d.KeySummaries(ctx, "dbo", child)) })
	sw.call("Database.ReturnType", func() error { return errOnly(d.ReturnType(ctx, "dbo", "sweep_fn")) })
	sw.call("Database.Dependencies", func() error { return errOnly(d.Dependencies(ctx, "dbo", "sweep_view")) })
	sw.call("Database.Dependents", func() error { return errOnly(d.Dependents(ctx, "dbo", parent)) })
	sw.call("Database.SignaturesOn", func() error { return errOnly(d.SignaturesOn(ctx, "dbo", "usp_sweep")) })
	sw.call("Database.ExtendedProperties", func() error {
		return errOnly(d.ExtendedProperties(ctx, ExtendedPropertyLevel{Level0Type: "SCHEMA", Level0Name: "dbo", Level1Type: "TABLE", Level1Name: parent}))
	})
	sw.call("Database.FindSecurables", func() error { return errOnly(d.FindSecurables(ctx, SecurableSearch{Name: "sweep"})) })
	sw.call("Database.RoleMembers", func() error { return errOnly(d.RoleMembers(ctx, "sweep_role")) })
	sw.call("Database.HasPermission", func() error { return errOnly(d.HasPermission(ctx, "CREATE TABLE")) })
	sw.call("Database.Permissions", func() error { return errOnly(d.Permissions(ctx, "dbo", parent)) })
	sw.call("Database.SchemaPermissions", func() error { return errOnly(d.SchemaPermissions(ctx, "app")) })
	sw.call("Database.PermissionsForPrincipal", func() error { return errOnly(d.PermissionsForPrincipal(ctx, "sweep_user")) })
	sw.call("Database.ColumnPermissions", func() error { return errOnly(d.ColumnPermissions(ctx, "dbo", parent)) })
	sw.call("Database.ColumnPermissionsForPrincipal", func() error { return errOnly(d.ColumnPermissionsForPrincipal(ctx, "sweep_user")) })
	sw.call("Database.EffectivePermissions", func() error { return errOnly(d.EffectivePermissions(ctx, "sweep_user")) })
	sw.call("Database.EffectiveSchemaPermissions", func() error { return errOnly(d.EffectiveSchemaPermissions(ctx, "app", "sweep_user")) })
	sw.call("Database.EffectiveObjectPermissions", func() error { return errOnly(d.EffectiveObjectPermissions(ctx, "dbo", parent, "sweep_user")) })
	sw.call("Database.ResourceStats", func() error { return errOnly(d.ResourceStats(ctx, 1)) }) // refused off Azure

	sw.reflectSweep("Schema", "app", d.SchemaRef("app"))
	for label, definition := range map[string]func() (string, error){
		"View":                func() (string, error) { return d.ViewRef("dbo", "sweep_view").Definition(ctx) },
		"StoredProcedure":     func() (string, error) { return d.StoredProcedureRef("dbo", "usp_sweep").Definition(ctx) },
		"UserDefinedFunction": func() (string, error) { return d.UserDefinedFunctionRef("dbo", "sweep_fn").Definition(ctx) },
		"Trigger":             func() (string, error) { return d.TriggerRef("dbo", "trg_sweep_child").Definition(ctx) },
		"Rule":                func() (string, error) { return d.RuleRef("dbo", "sweep_rule").Definition(ctx) },
		"Default":             func() (string, error) { return d.DefaultRef("dbo", "sweep_default").Definition(ctx) },
	} {
		sw.call(label+".Definition", func() error {
			def, err := definition()
			if err == nil && def == "" {
				err = errors.New("no definition for a module that has one")
			}
			return err
		})
	}

	// sweep_child has a foreign key and an index with a name of its own.
	if t, err := d.TableByName(ctx, "dbo", child); err == nil {
		sw.call("Table.ForeignKeyByName", func() error { return errOnly(t.ForeignKeyByName(ctx, "FK_sweep_child_parent")) })
		sw.call("Table.IndexByName", func() error { return errOnly(t.IndexByName(ctx, "IX_sweep_child_parent")) })
		sw.call("Table.FragmentationStats", func() error { return errOnly(t.FragmentationStats(ctx, FragmentationLimited)) })
		sw.call("Table.RebuildAllIndexesScript", func() error { return errOnly(t.RebuildAllIndexesScript(ctx, IndexRebuildOptions{})) })
		sw.call("Table.CheckWhereSyntax", func() error { return t.CheckWhereSyntax(ctx, "id > 0") })
		sw.call("Table.CountWhere", func() error { return errOnly(t.CountWhere(ctx, "id > 0")) })
	}
	if t, err := d.TableByName(ctx, "dbo", parent); err == nil {
		sw.call("Table.StatisticByName", func() error { return errOnly(t.StatisticByName(ctx, "ST_sweep_parent_name")) })
	}
	if v, err := d.ViewByName(ctx, "dbo", "sweep_view"); err == nil {
		sw.reflectSweep("View", "dbo.sweep_view", v)
		sw.absent("View.IndexByName", func() error { return errOnly(v.IndexByName(ctx, sweepAbsent)) })
		sw.absent("View.StatisticByName", func() error { return errOnly(v.StatisticByName(ctx, sweepAbsent)) })
		sw.call("View.FragmentationStats", func() error { return errOnly(v.FragmentationStats(ctx, FragmentationLimited)) })
		sw.call("View.RebuildAllIndexesScript", func() error { return errOnly(v.RebuildAllIndexesScript(ctx, IndexRebuildOptions{})) })
	}

	sw.call("Certificate.SignedModules", func() error { return errOnly(d.CertificateRef("sweep_cert").SignedModules(ctx)) })
	sw.call("AsymmetricKey.SignedModules", func() error { return errOnly(d.AsymmetricKeyRef("sweep_asymkey").SignedModules(ctx)) })
	// Microsoft.SqlServer.Types, which every database has.
	sw.call("Assembly.FileContent", func() error {
		asms, err := d.Assemblies(ctx)
		if err != nil || len(asms) == 0 {
			return err
		}
		files, err := asms[0].Files(ctx)
		if err != nil || len(files) == 0 {
			return err
		}
		return errOnly(asms[0].FileContent(ctx, files[0].FileID))
	})

	// The full-text finders, on the objects sweepFullTextSchema made or, with
	// no component, on none.
	ft := d.FullText()
	sw.absent("FullText.CatalogByName", func() error { return errOnly(ft.CatalogByName(ctx, "sweep_ftc")) })
	sw.absent("FullText.StoplistByName", func() error { return errOnly(ft.StoplistByName(ctx, "sweep_sl")) })
	sw.absent("FullText.SearchPropertyListByName", func() error { return errOnly(ft.SearchPropertyListByName(ctx, "sweep_spl")) })

	sc := NewScripter(d, DefaultScriptOptions())
	sw.call("Scripter.ScriptDatabaseObjects", func() error {
		return errOnly(sc.ScriptDatabaseObjects(ctx, ObjectScriptOptions{IncludePermissions: true}))
	})
	sw.call("Scripter.ScriptDatabaseObjectList", func() error { return errOnly(sc.ScriptDatabaseObjectList(ctx, ObjectScriptOptions{})) })
	sw.call("Scripter.ListDatabaseObjects", func() error { return errOnly(sc.ListDatabaseObjects(ctx, ObjectScriptOptions{})) })
	sw.call("Scripter.WriteTableData", func() error { return errOnly(sc.WriteTableData(ctx, io.Discard, DataScriptOptions{})) })
	sw.call("Scripter.WriteDatabaseObjectsWithData", func() error {
		_, _, err := sc.WriteDatabaseObjectsWithData(ctx, io.Discard, ObjectScriptOptions{}, DataScriptOptions{})
		return err
	})
	sw.call("Scripter.ScriptDatabaseTrigger", func() error { return errOnly(sc.ScriptDatabaseTrigger(ctx, "trg_sweep_ddl")) })
	sw.call("Scripter.ScriptStatistic", func() error { return errOnly(sc.ScriptStatistic(ctx, "dbo", parent, "ST_sweep_parent_name")) })
	sw.absent("Scripter.ScriptDatabaseAuditSpecification", func() error { return errOnly(sc.ScriptDatabaseAuditSpecification(ctx, sweepAbsent)) })
	sw.absent("Scripter.ScriptDatabaseScopedCredential", func() error { return errOnly(sc.ScriptDatabaseScopedCredential(ctx, sweepAbsent)) })
	sw.absent("Scripter.ScriptEventSession", func() error { return errOnly(sc.ScriptEventSession(ctx, sweepAbsent)) }) // refused off Azure
	sw.absent("Scripter.ScriptFullTextCatalog", func() error { return errOnly(sc.ScriptFullTextCatalog(ctx, "sweep_ftc")) })
	sw.absent("Scripter.ScriptFullTextStoplist", func() error { return errOnly(sc.ScriptFullTextStoplist(ctx, "sweep_sl")) })
	sw.absent("Scripter.ScriptSearchPropertyList", func() error { return errOnly(sc.ScriptSearchPropertyList(ctx, "sweep_spl")) })
	sw.absent("Scripter.ScriptFullTextIndex", func() error { return errOnly(sc.ScriptFullTextIndex(ctx, "dbo", parent)) })
}

// sweepServerReads drives them on what the instance has. It creates nothing
// there, so an object only some instances have is looked up by a name none
// has: the query runs, which is what is being swept.
func sweepServerReads(sw *sweep, srv *Server, d *Database) {
	ctx := sw.ctx
	sw.call("Server.DatabaseByName", func() error { return errOnly(srv.DatabaseByName(ctx, d.Name)) })
	sw.call("Server.DatabaseFiles", func() error { return errOnly(srv.DatabaseFiles(ctx, d.Name)) })
	sw.call("Server.ConfigurationByName", func() error { return errOnly(srv.ConfigurationByName(ctx, "max degree of parallelism")) })
	sw.call("Server.ServerRoleByName", func() error { return errOnly(srv.ServerRoleByName(ctx, "sysadmin")) })
	sw.call("Server.ServerRoleMembers", func() error { return errOnly(srv.ServerRoleMembers(ctx, "sysadmin")) })
	login, err := srv.CurrentLogin(ctx)
	if err != nil {
		sw.t.Errorf("CurrentLogin: %v", err)
	}
	sw.call("Server.LoginByName", func() error { return errOnly(srv.LoginByName(ctx, login)) })
	sw.call("Server.EffectiveServerPermissions", func() error { return errOnly(srv.EffectiveServerPermissions(ctx, login)) })
	sw.call("Login.UserMappingsIn", func() error { return errOnly(srv.LoginRef(login).UserMappingsIn(ctx, []*Database{d})) })

	sw.absent("Server.AvailabilityGroupByName", func() error { return errOnly(srv.AvailabilityGroupByName(ctx, sweepAbsent)) })
	sw.absent("Server.BackupDeviceByName", func() error { return errOnly(srv.BackupDeviceByName(ctx, sweepAbsent)) })
	sw.absent("Server.CredentialByName", func() error { return errOnly(srv.CredentialByName(ctx, sweepAbsent)) })
	sw.absent("Server.DatabaseSnapshotByName", func() error { return errOnly(srv.DatabaseSnapshotByName(ctx, sweepAbsent)) })
	sw.absent("Server.EndpointByName", func() error { return errOnly(srv.EndpointByName(ctx, sweepAbsent)) })
	sw.absent("Server.ServerAuditByName", func() error { return errOnly(srv.ServerAuditByName(ctx, sweepAbsent)) })
	sw.absent("Server.ServerAuditSpecificationByName", func() error { return errOnly(srv.ServerAuditSpecificationByName(ctx, sweepAbsent)) })
	sw.absent("Server.ServerTriggerByName", func() error { return errOnly(srv.ServerTriggerByName(ctx, sweepAbsent)) })
	sw.absent("ServerAudit.Status", func() error { return errOnly(srv.ServerAuditRef(sweepAbsent).Status(ctx)) })
	sw.absent("Endpoint.MirroringDetail", func() error {
		return errOnly((&Endpoint{server: srv, Name: sweepAbsent, Type: "DATABASE_MIRRORING"}).MirroringDetail(ctx))
	})
	sw.absent("Endpoint.ServiceBrokerDetail", func() error {
		return errOnly((&Endpoint{server: srv, Name: sweepAbsent, Type: "SERVICE_BROKER"}).ServiceBrokerDetail(ctx))
	})

	// Agent.
	sw.call("Server.AgentProxies", func() error { return errOnly(srv.AgentProxies(ctx, "CmdExec")) })
	sw.call("Server.Categories", func() error { return errOnly(srv.Categories(ctx, CategoryClassJob)) })
	sw.call("Server.CategoryByName", func() error { return errOnly(srv.CategoryByName(ctx, CategoryClassJob, "[Uncategorized (Local)]")) })
	sw.call("Server.JobHistory", func() error { return errOnly(srv.JobHistory(ctx, 5)) })
	sw.absent("Server.AlertByName", func() error { return errOnly(srv.AlertByName(ctx, sweepAbsent)) })
	sw.absent("Server.JobByName", func() error { return errOnly(srv.JobByName(ctx, sweepAbsent)) })
	sw.absent("Server.OperatorByName", func() error { return errOnly(srv.OperatorByName(ctx, sweepAbsent)) })
	sw.absent("Server.ScheduleByName", func() error { return errOnly(srv.ScheduleByName(ctx, sweepAbsent)) })
	sw.absent("Server.ScheduleByID", func() error { return errOnly(srv.ScheduleByID(ctx, -1)) })
	sw.absent("Server.ScheduleByUID", func() error { return errOnly(srv.ScheduleByUID(ctx, "00000000-0000-0000-0000-000000000000")) })
	sw.absent("Alert.Notifications", func() error { return errOnly((&Alert{server: srv, ID: -1}).Notifications(ctx)) })
	sw.absent("Operator.NotifyingAlerts", func() error { return errOnly((&Operator{server: srv, ID: -1}).NotifyingAlerts(ctx)) })
	sw.absent("Operator.NotifyingJobs", func() error { return errOnly((&Operator{server: srv, ID: -1}).NotifyingJobs(ctx)) })
	sw.absent("Job.History", func() error {
		return errOnly((&Job{server: srv, JobID: "00000000-0000-0000-0000-000000000000"}).History(ctx, 5))
	})
	sw.absent("Schedule.Jobs", func() error { return errOnly((&Schedule{server: srv, ID: -1}).Jobs(ctx)) })

	// Activity, logs and history.
	sw.call("Server.ActiveSessions", func() error { return errOnly(srv.ActiveSessions(ctx, UserSessionsOnly)) })
	sw.call("Server.BlockedRequests", func() error { return errOnly(srv.BlockedRequests(ctx, 0)) })
	sw.call("Server.WaitingTasks", func() error { return errOnly(srv.WaitingTasks(ctx, 0)) })
	sw.absent("Server.SessionLoginTime", func() error { return errOnly(srv.SessionLoginTime(ctx, 1)) })
	sw.call("Server.ReadErrorLog", func() error { return errOnly(srv.ReadErrorLog(ctx, 0)) })
	sw.call("Server.BackupHistory", func() error { return errOnly(srv.BackupHistory(ctx, d.Name)) })
	sw.call("Server.ServerResourceStats", func() error { return errOnly(srv.ServerResourceStats(ctx, 1)) }) // refused off Azure

	// Extended Events: the catalog, and system_health, which every box
	// product runs.
	xe := srv.XEvents()
	sw.call("XEvents.Objects", func() error { return errOnly(xe.Objects(ctx, XEObjectTarget)) })
	sw.call("XEvents.ObjectColumns", func() error { return errOnly(xe.ObjectColumns(ctx, "package0", "event_file")) })
	sw.call("XEvents.MapValues", func() error { return errOnly(xe.MapValues(ctx, "sqlserver", "lock_mode")) })
	sw.call("XEvents.SessionByName", func() error { return errOnly(xe.SessionByName(ctx, "system_health")) })
	sw.call("XEvents.Files", func() error { return errOnly(xe.Files(ctx, "system_health*.xel")) })
	sw.call("XEvents.ReadFile", func() error {
		_, _, err := xe.ReadFile(ctx, "system_health*.xel", EventFileCursor{}, 1)
		return err
	})
	sw.call("EventSession.Status", func() error { return errOnly(xe.SessionRef("system_health").Status(ctx)) })
	sw.call("EventSession.ReadRingBuffer", func() error { return errOnly(xe.SessionRef("system_health").ReadRingBuffer(ctx)) })

	sw.absent("Policies.ExportPolicy", func() error { return errOnly(srv.Policies().ExportPolicy(ctx, sweepAbsent)) })
	policy := parsePolicyTestFile(sw.t, policyTestFile(sw.t, "schedule"))
	sw.call("Policies.PlanImport", func() error { return errOnly(srv.Policies().PlanImport(ctx, policy)) })

	sc := NewServerScripter(srv, DefaultScriptOptions())
	sw.call("ServerScripter.ScriptLogin", func() error { return errOnly(sc.ScriptLogin(ctx, login)) })
	sw.call("ServerScripter.ScriptEventSession", func() error { return errOnly(sc.ScriptEventSession(ctx, "system_health")) })
	sw.call("ServerScripter.ScriptDatabaseMail", func() error { return errOnly(sc.ScriptDatabaseMail(ctx)) })
	sw.call("ServerScripter.ScriptResourceGovernor", func() error { return errOnly(sc.ScriptResourceGovernor(ctx)) })
	byName := map[string]func() (string, error){
		"ScriptBackupDevice":             func() (string, error) { return sc.ScriptBackupDevice(ctx, sweepAbsent) },
		"ScriptCredential":               func() (string, error) { return sc.ScriptCredential(ctx, sweepAbsent) },
		"ScriptEndpoint":                 func() (string, error) { return sc.ScriptEndpoint(ctx, sweepAbsent) },
		"ScriptExternalResourcePool":     func() (string, error) { return sc.ScriptExternalResourcePool(ctx, sweepAbsent) },
		"ScriptMailAccount":              func() (string, error) { return sc.ScriptMailAccount(ctx, sweepAbsent) },
		"ScriptMailProfile":              func() (string, error) { return sc.ScriptMailProfile(ctx, sweepAbsent) },
		"ScriptPolicy":                   func() (string, error) { return sc.ScriptPolicy(ctx, sweepAbsent) },
		"ScriptPolicyCondition":          func() (string, error) { return sc.ScriptPolicyCondition(ctx, sweepAbsent) },
		"ScriptResourcePool":             func() (string, error) { return sc.ScriptResourcePool(ctx, sweepAbsent) },
		"ScriptServerAudit":              func() (string, error) { return sc.ScriptServerAudit(ctx, sweepAbsent) },
		"ScriptServerAuditSpecification": func() (string, error) { return sc.ScriptServerAuditSpecification(ctx, sweepAbsent) },
		"ScriptServerRole":               func() (string, error) { return sc.ScriptServerRole(ctx, sweepAbsent) },
		"ScriptServerTrigger":            func() (string, error) { return sc.ScriptServerTrigger(ctx, sweepAbsent) },
		"ScriptWorkloadGroup":            func() (string, error) { return sc.ScriptWorkloadGroup(ctx, sweepAbsent) },
	}
	for label, fn := range byName {
		sw.absent("ServerScripter."+label, func() error { return errOnly(fn()) })
	}
}

// sweepAbsent names nothing on any instance.
const sweepAbsent = "gosmo_sweep_absent"

// absent is call for a read of something this instance need not have:
// not-found is the read having run.
func (sw *sweep) absent(label string, fn func() error) {
	sw.call(label, func() error {
		if err := fn(); !errors.Is(err, ErrNotFound) {
			return err
		}
		return nil
	})
}
