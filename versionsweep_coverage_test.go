// What the live version sweep (live_versionsweep_test.go) must reach, kept out
// of the livedb build so that a read added without a sweep fails go test ./...
package gosmo

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// sweepMustCall names the reads the live sweep must have called when it ends
// (checkCoverage). Every read reflection cannot reach is here
// (TestSweepCoversEveryRead), and some it does reach: that half covers a
// listing only for as long as it stays an exported Xxx(ctx) (…, error) on a
// type reflectSweep is pointed at. A sweep that reports "0 failures" because
// it made the call and one that reports it because it never did read
// identically otherwise.
//
// Names are matched against the labels sw.call recorded, allowing for the
// two decorations the labels carry: the reflective half appends
// " [<instance>]" and the hand-driven half sometimes appends "(<arg>)".
var sweepMustCall = []string{
	// Types (Stage A/B): five listings, four by-name finders.
	"Database.SystemDataTypes",
	"Database.UserDefinedDataTypes",
	"Database.UserDefinedTableTypes",
	"Database.ClrTypes",
	"Database.XMLSchemaCollections",
	"Database.UserDefinedDataTypeByName",
	"Database.ClrTypeByName",
	"Database.XMLSchemaCollectionByName",
	"UserDefinedTableType.Columns",
	"XMLSchemaCollection.Definition",

	// The capability probe, which grew a class 5/6/10 block reading
	// sys.assemblies, sys.types and sys.xml_schema_collections — the same
	// version exposure as the listings above.
	"Database.Capabilities",

	// The one-read principal listing: its kinds are variadic, which the
	// reflective half reaches only through its IsVariadic branch.
	"Database.Principals",

	// Assemblies.
	"Database.Assemblies",
	"Database.AssemblyByName",
	"Assembly.Files/Modules",

	// Module finders (C4), driven by hand against the fixture's dbo.sweep_fn
	// and dbo.trg_sweep_child.
	"Database.UserDefinedFunctionByName",
	"Database.TriggerByName",

	// Application roles: the listing is reflective, the finder by hand.
	"Database.ApplicationRoles",
	"Database.ApplicationRoleByName",

	// Rules and defaults.
	"Database.Rules",
	"Database.RuleByName",
	"Database.Defaults",
	"Database.DefaultByName",

	// Plan guides.
	"Database.PlanGuides",
	"Database.PlanGuideByName",

	// Service Broker: seven listings, seven by-name finders, and the two
	// DMV-backed reads, which are the ones a caller without VIEW DATABASE
	// STATE loses — they are separate calls precisely so that losing them
	// does not cost the queue listing as well.
	"ServiceBroker.MessageTypes",
	"ServiceBroker.MessageTypeByName",
	"ServiceBroker.Contracts",
	"ServiceBroker.ContractByName",
	"ServiceBroker.Queues",
	"ServiceBroker.QueueByName",
	"ServiceBroker.Services",
	"ServiceBroker.ServiceByName",
	"ServiceBroker.Routes",
	"ServiceBroker.RouteByName",
	"ServiceBroker.RemoteServiceBindings",
	"ServiceBroker.RemoteServiceBindingByName",
	"ServiceBroker.Priorities",
	"ServiceBroker.PriorityByName",
	"ServiceBroker.QueueMessageCounts",
	"ServiceBroker.QueueMonitors",
	"BrokerQueue.MessageCount",

	// External resources.
	"Database.ExternalDataSources",
	"Database.ExternalDataSourceByName",
	"Database.ExternalFileFormats",
	"Database.ExternalFileFormatByName",
	"Database.ExternalLibraries",
	"Database.ExternalLibraryByName",

	// Tables sub-folders (Stage E).
	"Database.TableKindsPresent",
	"Database.Tables(user)",
	"Database.Tables(system)",
	"Database.Tables(filetable)",
	"Database.Tables(external)",
	"Database.Tables(graph)",

	// The listings that take a filter (R3): reached by the reflective half
	// only through sweepZeroQueries, so listed here in case that stops.
	// Tables is not: the five entries above match it by prefix anyway.
	"Database.Views",
	"Database.SystemViews",
	"Database.StoredProcedures",
	"Database.SystemStoredProcedures",
	"Database.SystemExecutableProcedures",
	"Database.UserDefinedFunctions",
	"Database.SystemFunctions",

	// Database snapshots (Stage E).
	"Server.DatabaseSnapshots",
	"Server.SnapshotsOf",
	"Server.SnapshotFileDefaults",

	// The eleven scripters the new families added. Each opens with a by-name
	// catalog read, so each carries the same version exposure as a listing.
	"Scripter.ScriptUserDefinedDataType",
	"Scripter.ScriptUserDefinedTableType",
	"Scripter.ScriptClrType",
	"Scripter.ScriptXMLSchemaCollection",
	"Scripter.ScriptRule",
	"Scripter.ScriptDefault",
	"Scripter.ScriptAssembly",
	"Scripter.ScriptPlanGuide",

	// The seven Service Broker scripters, each of which opens with the
	// family's by-name read.
	"Scripter.ScriptMessageType",
	"Scripter.ScriptContract",
	"Scripter.ScriptBrokerQueue",
	"Scripter.ScriptBrokerService",
	"Scripter.ScriptRoute",
	"Scripter.ScriptRemoteServiceBinding",
	"Scripter.ScriptBrokerPriority",
	"Scripter.ScriptExternalDataSource",
	"Scripter.ScriptExternalFileFormat",
	"Scripter.ScriptExternalLibrary",

	// Phase 3 item 15: certificates, asymmetric keys, symmetric keys.
	"Database.Certificates",
	"Database.CertificateByName",
	"Certificate.Encoded",
	"Scripter.ScriptCertificate",
	"Database.AsymmetricKeys",
	"Database.AsymmetricKeyByName",
	"Scripter.ScriptAsymmetricKey",
	"Database.SymmetricKeys",
	"Database.SymmetricKeyByName",
	"Scripter.ScriptSymmetricKey",

	// Phase 5 item 24: Resource Governor. The four server-level listings and
	// the three DMV reads are reflective; the finders and the per-pool
	// listing take arguments or another receiver.
	"Server.ResourceGovernor",
	"Server.ResourceGovernorStatus",
	"Server.ResourcePools",
	"Server.ResourcePoolStats",
	"Server.ResourcePoolByName",
	"Server.WorkloadGroups",
	"Server.WorkloadGroupStats",
	"Server.WorkloadGroupByName",
	"Server.ExternalResourcePools",
	"Server.ExternalResourcePoolByName",
	"ResourcePool.WorkloadGroups",
	"Server.ClassifierFunctionCandidates",

	// Phase 5 item 24: Database Mail. The six ctx-only reads are reflective;
	// the finders and the filtered item/event reads are driven by hand.
	"Mail.Accounts",
	"Mail.AccountByName",
	"Mail.Profiles",
	"Mail.ProfileByName",
	"Mail.PrincipalProfiles",
	"Mail.Configuration",
	"Mail.Status",
	"Mail.Queues",
	"Mail.Items",
	"Mail.ItemByID",
	"Mail.Events",
	// Policy-Based Management. Its ctx-only listings are reflective;
	// these take a name or a filter.
	"Policies.PolicyByName",
	"Policies.ConditionByName",
	"Policies.CategoryByName",
	"Policies.ObjectSetByName",
	"Policies.History",
	"Policies.HistoryDetails",
	"PolicyCondition.DependentPolicies",

	// Table-valued function result shapes in the bulk catalog snapshots,
	// asserted against the sweep's own inline function and a system DMF.
	"Database.Catalog",
	"Database.SystemCatalog",

	// Server activity and tempdb usage: the DMV reads an activity monitor
	// samples, moved here from gossms so this sweep runs them on every major.
	"Server.HasViewServerState",
	"Server.PerformanceCounters",
	"Server.WaitStats",
	"Server.FileIOStats",
	"Server.MemoryClerks",
	"Server.Schedulers",
	"Server.RequestActivity",
	"Server.HostCPU",
	"Server.TempDBSpace",
	"Server.TempDBFiles",

	// The maintenance reads (gossms phase 8.a).
	"Database.FragmentationStats",
	"Server.LastBackups",
	"Server.SearchJobHistory",

	// The restore target-collision read (gossms phase 8.j).
	"Server.InstanceFiles",

	// The plan cache and the filtered event_file read (gossms phase 7.a).
	"Server.TopQueries",
	"Server.TopQueries(database)",
	"Server.CachedPlan",
	"XEvents.ReadFileEvents",
	"Server.TempDBObjects",
	"Server.TempDBSessions",

	// Phase 5 item 25a: the Live Query Statistics reads. Both take a session,
	// so they are driven by hand against an idle one;
	// live_query_profile_test.go is where they meet a running statement.
	"Server.QueryProfiles",
	"Server.InFlightPlan",
	// The confirmation read before Kill Process; takes a session id.
	"Server.SessionByID",

	// Phase 5 item 26: replication. The ctx-only reads are reflective and
	// find nothing on an instance without replication — which is the case
	// they must survive. PublicationByName is driven by hand. Articles and
	// Subscriptions need a publication, so they are swept only where one
	// exists and are not listed here; live_replication_test.go runs them
	// against the fixture.
	"Server.ReplicationInfo",
	"Server.LocalPublications",
	"Server.LocalSubscriptions",
	"Database.Publications",
	"Database.LocalSubscriptions",
	"Database.PublicationByName",
	// Replication Monitor: MonitorPublishers is reflective and must read as
	// none on a non-distributor. The distribution-database reads need a
	// distributor, so they are swept only where there is one;
	// live_replication_monitor_test.go runs them against the fixture.
	"Server.MonitorPublishers",
	// Full-text (W14). The child reads need the component, so only the
	// listings and Server.FullTextInfo are swept on every instance;
	// live_fulltext_test.go runs the rest against its own objects.
	"Server.FullTextInfo",
	"FullText.Catalogs",
	"FullText.Stoplists",
	"FullText.SearchPropertyLists",
	"FullText.Indexes",
	"Table.FullTextIndex",

	// The command line's discovery reads (gossms review 2026-11-04 V1). Each
	// takes a pattern, a name or a collation, so all seven are driven by hand
	// in sweepDiscoveryReads.
	"Database.Search",
	"Database.SearchDefinitions",
	"Database.SearchColumns",
	"Database.SearchObjects",
	"Database.ObjectByName",
	"Database.ObjectsNamed",
	"Server.CollationCodePage",

	// Every other read the reflective half cannot call.
	"Alert.Notifications",
	"Assembly.FileContent",
	"AsymmetricKey.SignedModules",
	"Certificate.SignedModules",
	"Database.ColumnEncryptionKeyByName",
	"Database.ColumnMasterKeyByName",
	"Database.ColumnPermissions",
	"Database.ColumnPermissionsForPrincipal",
	"Database.DatabaseAuditSpecificationByName",
	"Database.DatabaseScopedCredentialByName",
	"Database.DatabaseTriggerByName",
	"Database.Dependencies",
	"Database.Dependents",
	"Database.EffectiveObjectPermissions",
	"Database.EffectivePermissions",
	"Database.EffectiveSchemaPermissions",
	"Database.ExtendedProperties",
	"Database.FindSecurables",
	"Database.HasPermission",
	"Database.IndexSummaries",
	"Database.KeySummaries",
	"Database.ObjectColumns",
	"Database.ObjectTriggers",
	"Database.Parameters",
	"Database.PartitionFunctionByName",
	"Database.PartitionSchemeByName",
	"Database.Permissions",
	"Database.PermissionsForPrincipal",
	"Database.ResourceStats",
	"Database.ReturnType",
	"Database.RoleByName",
	"Database.RoleMembers",
	"Database.SchemaByName",
	"Database.SchemaPermissions",
	"Database.SecurityPolicyByName",
	"Database.SequenceByName",
	"Database.SignaturesOn",
	"Database.StoredProcedureByName",
	"Database.SynonymByName",
	"Database.TableByName",
	"Database.TablesBySchema",
	"Database.UserByName",
	"Database.UserDefinedTableTypeByName",
	"Database.ViewByName",
	"Database.ViewsInSchema",
	"Default.Definition",
	"Endpoint.MirroringDetail",
	"Endpoint.ServiceBrokerDetail",
	"EventSession.ReadRingBuffer",
	"EventSession.Status",
	"FullText.CatalogByName",
	"FullText.SearchPropertyListByName",
	"FullText.StoplistByName",
	"Index.Fragmentation",
	"Job.History",
	"Login.UserMappingsIn",
	"Operator.NotifyingAlerts",
	"Operator.NotifyingJobs",
	"Policies.ExportPolicy",
	"Policies.PlanImport",
	"QueryStore.ForcedPlanQueries",
	"QueryStore.HighVariationQueries",
	"QueryStore.OverallConsumption",
	"QueryStore.Plans",
	"QueryStore.QueryText",
	"QueryStore.RegressedQueries",
	"QueryStore.TopResourceQueries",
	"QueryStore.TrackedQuery",
	"QueryStore.WaitCategories",
	"QueryStore.WaitingQueries",
	"Rule.Definition",
	"Schedule.Jobs",
	"Scripter.ListDatabaseObjects",
	"Scripter.ScriptApplicationRole",
	"Scripter.ScriptCheckConstraint",
	"Scripter.ScriptColumnEncryptionKey",
	"Scripter.ScriptColumnMasterKey",
	"Scripter.ScriptDatabase",
	"Scripter.ScriptDatabaseAuditSpecification",
	"Scripter.ScriptDatabaseObjectList",
	"Scripter.WriteDatabaseObjectsWithData",
	"Scripter.WriteTableData",
	"Scripter.ScriptDatabaseObjects",
	"Scripter.ScriptDatabaseRole",
	"Scripter.ScriptDatabaseScopedCredential",
	"Scripter.ScriptDatabaseSecurity",
	"Scripter.ScriptDatabaseTrigger",
	"Scripter.ScriptEventSession",
	"Scripter.ScriptExecute",
	"Scripter.ScriptForeignKey",
	"Scripter.ScriptFullTextCatalog",
	"Scripter.ScriptFullTextIndex",
	"Scripter.ScriptFullTextStoplist",
	"Scripter.ScriptFunction",
	"Scripter.ScriptFunctionCall",
	"Scripter.ScriptIndex",
	"Scripter.ScriptInsert",
	"Scripter.ScriptPartitionFunction",
	"Scripter.ScriptPartitionScheme",
	"Scripter.ScriptSchema",
	"Scripter.ScriptSearchPropertyList",
	"Scripter.ScriptSecurityPolicy",
	"Scripter.ScriptSelect",
	"Scripter.ScriptSequence",
	"Scripter.ScriptStatistic",
	"Scripter.ScriptStoredProcedure",
	"Scripter.ScriptSynonym",
	"Scripter.ScriptTable",
	"Scripter.ScriptTrigger",
	"Scripter.ScriptUpdate",
	"Scripter.ScriptUser",
	"Scripter.ScriptView",
	"Server.ActiveSessions",
	"Server.AlertByName",
	"Server.AvailabilityGroupByName",
	"Server.BackupDeviceByName",
	"Server.BackupHistory",
	"Server.BlockedRequests",
	"Server.AgentProxies",
	"Server.Categories",
	"Server.CategoryByName",
	"Server.ConfigurationByName",
	"Server.CredentialByName",
	"Server.DatabaseByName",
	"Server.DatabaseFiles",
	"Server.DatabaseSnapshotByName",
	"Server.EffectiveServerPermissions",
	"Server.EndpointByName",
	"Server.EnumErrorLogs",
	"Server.EnumFileSystem",
	"Server.FileSystemExists",
	"Server.JobByName",
	"Server.JobHistory",
	"Server.LoginByName",
	"Server.OperatorByName",
	"Server.ReadErrorLog",
	"Server.ReadLog",
	"Server.ScheduleByID",
	"Server.ScheduleByName",
	"Server.ScheduleByUID",
	"Server.ServerAuditByName",
	"Server.ServerAuditSpecificationByName",
	"Server.ServerResourceStats",
	"Server.ServerRoleByName",
	"Server.ServerRoleMembers",
	"Server.ServerTriggerByName",
	"Server.SessionLoginTime",
	"Server.WaitingTasks",
	"ServerAudit.Status",
	"ServerScripter.ScriptBackupDevice",
	"ServerScripter.ScriptCredential",
	"ServerScripter.ScriptDatabaseMail",
	"ServerScripter.ScriptEndpoint",
	"ServerScripter.ScriptEventSession",
	"ServerScripter.ScriptExternalResourcePool",
	"ServerScripter.ScriptLogin",
	"ServerScripter.ScriptMailAccount",
	"ServerScripter.ScriptMailProfile",
	"ServerScripter.ScriptPolicy",
	"ServerScripter.ScriptPolicyCondition",
	"ServerScripter.ScriptResourceGovernor",
	"ServerScripter.ScriptResourcePool",
	"ServerScripter.ScriptServerAudit",
	"ServerScripter.ScriptServerAuditSpecification",
	"ServerScripter.ScriptServerRole",
	"ServerScripter.ScriptServerTrigger",
	"ServerScripter.ScriptWorkloadGroup",
	"StoredProcedure.Definition",
	"Table.CheckWhereSyntax",
	"Table.CountWhere",
	"Table.ForeignKeyByName",
	"Table.FragmentationStats",
	"Table.IndexByName",
	"Table.RebuildAllIndexesScript",
	"Table.StatisticByName",
	"Trigger.Definition",
	"UserDefinedFunction.Definition",
	"View.FragmentationStats",
	"View.IndexByName",
	"View.RebuildAllIndexesScript",
	"View.StatisticByName",
	"XEvents.Files",
	"XEvents.MapValues",
	"XEvents.ObjectColumns",
	"XEvents.Objects",
	"XEvents.ReadFile",
	"XEvents.SessionByName",
}

// sweepElsewhere names the reads the sweep leaves to a live test of their own,
// because they need what it does not make or may not find → that test.
var sweepElsewhere = map[string]string{
	"AvailabilityGroup.Databases":               "TestLiveAvailabilityGroupOperations",
	"AvailabilityGroup.Listeners":               "TestLiveAvailabilityGroupOperations",
	"AvailabilityGroup.Replicas":                "TestLiveAvailabilityGroupWrite",
	"AvailabilityReplica.ReadOnlyRoutingList":   "TestLiveAvailabilityGroupWrite",
	"BackupDevice.Headers":                      "TestLiveBackupDeviceCreateReadDrop",
	"DistributionDatabase.Agents":               "TestLiveReplicationMonitor",
	"DistributionDatabase.CanMonitor":           "TestLiveReplicationMonitor",
	"DistributionDatabase.Errors":               "TestLiveReplicationMonitor",
	"DistributionDatabase.MonitorPublications":  "TestLiveReplicationMonitor",
	"DistributionDatabase.MonitorSubscriptions": "TestLiveReplicationMonitor",
	"FullTextCatalog.Indexes":                   "TestLiveFullText",
	"FullTextIndex.Populations":                 "TestLiveFullText",
	"FullTextStoplist.Stopwords":                "TestLiveFullText",
	"Policy.Evaluate":                           "TestLivePolicyEvaluate",
	"Publication.Articles":                      "TestLiveReplicationPublications",
	"Publication.Subscriptions":                 "TestLiveReplicationPublications",
	"ReplicationAgent.SessionActions":           "TestLiveReplicationMonitor",
	"ReplicationAgent.Sessions":                 "TestLiveReplicationMonitor",
	"IntegrationServices.Access":                "TestLiveSSISContent",
	"IntegrationServices.Catalog":               "TestLiveSSISContent",
	"IntegrationServices.Environments":          "TestLiveSSISContent",
	"IntegrationServices.ExecutionByID":         "TestLiveSSISContent",
	"IntegrationServices.Executions":            "TestLiveSSISContent",
	"IntegrationServices.FolderByName":          "TestLiveSSISContent",
	"IntegrationServices.Folders":               "TestLiveSSISContent",
	"IntegrationServices.OperationByID":         "TestLiveSSISContent",
	"IntegrationServices.Operations":            "TestLiveSSISContent",
	"IntegrationServices.Packages":              "TestLiveSSISContent",
	"IntegrationServices.Projects":              "TestLiveSSISContent",
	"IntegrationServices.Setup":                 "TestLiveSSISCreateAndDropCatalog",
	"IntegrationServices.Validations":           "TestLiveSSISContent",
	"SSISEnvironment.Permissions":               "TestLiveSSISContent",
	"SSISEnvironment.Rights":                    "TestLiveSSISContent",
	"SSISEnvironment.Variables":                 "TestLiveSSISContent",
	"SSISExecution.ExecutableStatistics":        "TestLiveSSISContent",
	"SSISExecution.Parameters":                  "TestLiveSSISContent",
	"SSISFolder.EnvironmentByName":              "TestLiveSSISContent",
	"SSISFolder.Environments":                   "TestLiveSSISContent",
	"SSISFolder.Permissions":                    "TestLiveSSISContent",
	"SSISFolder.ProjectByName":                  "TestLiveSSISContent",
	"SSISFolder.Projects":                       "TestLiveSSISContent",
	"SSISFolder.Rights":                         "TestLiveSSISContent",
	"SSISOperation.LatestMessages":              "TestLiveSSISContent",
	"SSISOperation.Messages":                    "TestLiveSSISContent",
	"SSISOperation.MessagesAfter":               "TestLiveSSISContent",
	"SSISProject.Export":                        "TestLiveSSISContent",
	"SSISProject.Packages":                      "TestLiveSSISContent",
	"SSISProject.Parameters":                    "TestLiveSSISContent",
	"SSISProject.Permissions":                   "TestLiveSSISContent",
	"SSISProject.References":                    "TestLiveSSISContent",
	"SSISProject.Rights":                        "TestLiveSSISContent",
	"SSISProject.Versions":                      "TestLiveSSISContent",
	"SearchPropertyList.Properties":             "TestLiveFullText",
	"Server.BackupFileList":                     "TestLiveBackupReads",
	"Server.BackupHeaders":                      "TestLiveBackupReads",
	"Server.DetachedDatabaseInfo":               "TestLiveDetachAttachRoundTrip",
	"Server.LinkedServerCatalog":                "TestLiveLinkedServerCatalog",
	"Server.LinkedServerDatabases":              "TestLiveLinkedServerCatalog",
}

// sweepNotReads names the functions that send something and are neither a write
// with a script nor a read the sweep could make, with why. notScripted has the
// rest of them.
var sweepNotReads = map[string]string{
	"ExecMessages":               "runs the caller's own batch; TestLiveWithMessages",
	"AcquireConn":                "hands the caller a connection",
	"Connect":                    "every live test starts with it or NewServer",
	"Database.ActualPlan":        "runs the caller's own SQL",
	"BulkInsertOn":               "a write",
	"BulkLoader.Load":            "a write",
	"Database.BulkInsert":        "a write",
	"Database.EstimatedPlan":     "compiles the caller's own SQL",
	"Database.InSession":         "hands the caller a connection",
	"Database.PrepareBulkInsert": "the first half of a write",
	"NewServer":                  "the sweep starts with it",
	"PinnedConn.Release":         "gives AcquireConn's connection back",
	"Sequence.NextValue":         "a write",
	"StartPlanCapture":           "a SET on the caller's connection",
}

// sweepReads is every exported read: whatever sends something to the server
// and is no write with a script.
func sweepReads(p *packageSource) []string {
	writes := scriptableWrites(p)
	all := p.exportedAPI(p.reaching(append([]string{sendsSQL}, readChokepoints...), nil))
	return slices.DeleteFunc(all, func(k string) bool {
		return slices.Contains(writes, k) && notScripted[k] == ""
	})
}

// unsweptReads is each read nothing sweeps: not reflectSweep, by its receiver
// and arguments, and not listed.
func unsweptReads(reads []string, listed func(string) bool) []string {
	var out []string
	for _, k := range reads {
		typeName, method, _ := strings.Cut(k, ".")
		if rt := sweptTypes[typeName]; rt != nil {
			if m, ok := rt.MethodByName(method); ok {
				if _, ok := sweepArgs(m.Type); ok && sweepSkip[k] == "" {
					continue
				}
			}
		}
		if !listed(k) {
			out = append(out, k)
		}
	}
	return out
}

// sweepListed reports whether a list here accounts for the read k. A
// sweepMustCall entry may carry a "(<arg>)", or name two reads: "A.B/C".
func sweepListed(k string) bool {
	typeName, method, _ := strings.Cut(k, ".")
	return sweepElsewhere[k] != "" || sweepNotReads[k] != "" ||
		slices.ContainsFunc(sweepMustCall, func(label string) bool {
			label, _, _ = strings.Cut(label, "(")
			t, methods, _ := strings.Cut(label, ".")
			return t == typeName && slices.Contains(strings.Split(methods, "/"), method)
		})
}

// TestSweepCoversEveryRead: every exported read is called by reflectSweep, is
// one the live sweep must have called by hand, or names the live test that
// calls it instead — so a read cannot be added and never meet an old instance.
func TestSweepCoversEveryRead(t *testing.T) {
	reads := sweepReads(parsePackageSource(t))
	if len(reads) < 450 {
		t.Errorf("only %d reads found; the source scan stopped seeing them", len(reads))
	}
	for _, k := range unsweptReads(reads, sweepListed) {
		t.Errorf("%s reads the server and the version sweep does not call it: call it in "+
			"live_versionsweep_reads_test.go and list it in sweepMustCall, or name the live test that does in sweepElsewhere", k)
	}

	// The lists name reads that exist, and tests that call them.
	for _, label := range sweepMustCall {
		label, _, _ = strings.Cut(label, "(")
		typeName, methods, _ := strings.Cut(label, ".")
		for m := range strings.SplitSeq(methods, "/") {
			if !slices.Contains(reads, typeName+"."+m) {
				t.Errorf("sweepMustCall names %s.%s, which is no read — stale entry", typeName, m)
			}
		}
	}
	for k := range sweepNotReads {
		if !slices.Contains(reads, k) {
			t.Errorf("sweepNotReads names %s, which sends nothing — stale entry", k)
		}
	}
	live := liveTestBodies(t)
	for _, k := range slices.Sorted(maps.Keys(sweepElsewhere)) {
		test := sweepElsewhere[k]
		_, method, _ := strings.Cut(k, ".")
		switch body, ok := live[test]; {
		case !slices.Contains(reads, k):
			t.Errorf("sweepElsewhere names %s, which is no read — stale entry", k)
		case !ok:
			t.Errorf("sweepElsewhere sends %s to %s, which does not exist", k, test)
		case !strings.Contains(body, "."+method+"("):
			t.Errorf("sweepElsewhere sends %s to %s, which does not call it", k, test)
		}
	}
}

// liveTestBodies is the source of each live test, by name.
func liveTestBodies(t *testing.T) map[string]string {
	t.Helper()
	names, err := filepath.Glob("live_*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	test := regexp.MustCompile(`(?ms)^func (TestLive\w+)\(.*?^}$`)
	for _, name := range names {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		// A Windows checkout's CRLF would hide "}\r" from ^}$.
		src = bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
		for _, m := range test.FindAllSubmatch(src, -1) {
			out[string(m[1])] = string(m[0])
		}
	}
	return out
}

// TestUnsweptReads is the check's self-test: a read is reported when its
// receiver is not swept, or its arguments are ones the sweep has no value for,
// and not when it is listed, or reflection reaches it.
func TestUnsweptReads(t *testing.T) {
	p := plantedSource(t, `package gosmo
type Server struct{ db *sql.DB }
func (s *Server) query(ctx int) error { return s.db.QueryContext(ctx) }
func (s *Server) exec(ctx int) error { return s.db.ExecContext(ctx) }
func (s *Server) Databases(ctx int) error { return s.query(ctx) }
func (s *Server) LoginByName(ctx int) error { return byName(s) }
func (s *Server) CycleErrorLog(ctx int) error { return s.exec(ctx) }
func (s *Server) Name() string { return "" }
func byName(s *Server) error { return s.query(0) }
type Newcomer struct{ s *Server }
func (n *Newcomer) Rows(ctx int) error { return n.s.Databases(ctx) }
func (n *Newcomer) hidden(ctx int) error { return n.s.query(ctx) }
`)
	reads := sweepReads(p)
	if want := []string{"Newcomer.Rows", "Server.Databases", "Server.LoginByName"}; !slices.Equal(reads, want) {
		t.Fatalf("reads = %q, want %q", reads, want)
	}
	nothing := func(string) bool { return false }
	if got, want := unsweptReads(reads, nothing), []string{"Newcomer.Rows", "Server.LoginByName"}; !slices.Equal(got, want) {
		t.Errorf("unswept = %q, want %q", got, want)
	}
	if got := unsweptReads(reads, func(k string) bool { return k == "Newcomer.Rows" }); !slices.Equal(got, []string{"Server.LoginByName"}) {
		t.Errorf("unswept with one listed = %q", got)
	}
}
