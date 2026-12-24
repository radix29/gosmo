//go:build livedb

package gosmo

import (
	"slices"
	"testing"
)

// TestLiveReplicationArticleFilters publishes, in a database of its own, an
// article with a manual filter procedure and merge articles related by a join
// filter and by a logical record, plus a synonym in each publication, and reads them as sysadmin and as a
// db_datareader member, who may read the tables but not see the procedure.
// It needs the fixture for its distributor only.
//
//	go test -tags livedb . -run TestLiveReplicationArticleFilters -v -livedb '<dsn>'
func TestLiveReplicationArticleFilters(t *testing.T) {
	skipSlowInShort(t)
	db, ctx, done := liveDB(t)
	t.Cleanup(done) // registered first, so it runs after the drops below
	liveReplicationFixture(t, db, ctx)

	// Named as the fixture's databases, so teardown.sql removes a leftover.
	const name, login, pass = "gossms_p5_repl_filters", "gosmo_repl_filter_probe", "Pr0be!pass-9172"
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	in := "USE " + QuoteName(name) + "; "
	exec("CREATE DATABASE " + QuoteName(name))
	t.Cleanup(func() {
		for _, q := range []string{
			// A running Log Reader holds the log, and the drop then fails Msg 18752.
			`DECLARE @job sysname = (SELECT TOP (1) name FROM msdb.dbo.sysjobs WHERE name LIKE N'%-` + name + `-%');
			IF @job IS NOT NULL BEGIN TRY EXEC msdb.dbo.sp_stop_job @job_name = @job; END TRY BEGIN CATCH END CATCH;
			ALTER DATABASE ` + QuoteName(name) + ` SET SINGLE_USER WITH ROLLBACK IMMEDIATE;
			ALTER DATABASE ` + QuoteName(name) + ` SET MULTI_USER`,
			in + "EXEC sp_droppublication @publication = N'all'",
			in + "EXEC sp_dropmergepublication @publication = N'all'",
			"USE master; EXEC sp_replicationdboption N'" + name + "', N'publish', N'false'",
			"USE master; EXEC sp_replicationdboption N'" + name + "', N'merge publish', N'false'",
			"USE master; ALTER DATABASE " + QuoteName(name) + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE",
			"USE master; DROP DATABASE " + QuoteName(name),
		} {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Errorf("cleanup: %s: %v", q, err)
			}
		}
	})
	exec("EXEC sp_replicationdboption N'" + name + "', N'publish', N'true'")
	exec("EXEC sp_replicationdboption N'" + name + "', N'merge publish', N'true'")
	exec(in + `CREATE TABLE dbo.Manual (Id int NOT NULL PRIMARY KEY, Region int NOT NULL);
		CREATE TABLE dbo.Parent (Id int NOT NULL PRIMARY KEY, Region int NOT NULL);
		CREATE TABLE dbo.Child (Id int NOT NULL PRIMARY KEY, ParentId int NOT NULL REFERENCES dbo.Parent (Id));
		CREATE TABLE dbo.Note (Id int NOT NULL PRIMARY KEY, ParentId int NOT NULL REFERENCES dbo.Parent (Id));
		CREATE SYNONYM dbo.Syn FOR dbo.Manual;
		EXEC (N'CREATE PROCEDURE dbo.FLTR_Manual FOR REPLICATION AS
			IF EXISTS (SELECT 1 FROM dbo.Manual WHERE Region = 1) RETURN 1 ELSE RETURN 0')`)
	exec(in + `EXEC sp_addpublication @publication = N'filters_tran', @status = N'inactive', @repl_freq = N'continuous',
			@sync_method = N'native', @independent_agent = N'true', @immediate_sync = N'false';
		EXEC sp_addarticle @publication = N'filters_tran', @article = N'Manual', @source_owner = N'dbo',
			@source_object = N'Manual', @type = N'logbased manualfilter', @filter = N'dbo.FLTR_Manual';
		EXEC sp_addarticle @publication = N'filters_tran', @article = N'Syn', @source_owner = N'dbo',
			@source_object = N'Syn', @type = N'synonym schema only'`)
	exec(in + `EXEC sp_addmergepublication @publication = N'filters_merge', @sync_mode = N'native',
			@publication_compatibility_level = N'100RTM';
		EXEC sp_addmergearticle @publication = N'filters_merge', @article = N'Parent', @source_owner = N'dbo',
			@source_object = N'Parent', @subset_filterclause = N'Region = 1';
		EXEC sp_addmergearticle @publication = N'filters_merge', @article = N'Child', @source_owner = N'dbo', @source_object = N'Child';
		EXEC sp_addmergearticle @publication = N'filters_merge', @article = N'Note', @source_owner = N'dbo', @source_object = N'Note';
		EXEC sp_addmergefilter @publication = N'filters_merge', @article = N'Child', @filtername = N'Child_Parent',
			@join_articlename = N'Parent', @join_filterclause = N'[Parent].[Id] = [Child].[ParentId]', @join_unique_key = 1;
		EXEC sp_addmergefilter @publication = N'filters_merge', @article = N'Note', @filtername = N'Note_Parent',
			@join_articlename = N'Parent', @join_filterclause = N'[Parent].[Id] = [Note].[ParentId]', @join_unique_key = 1,
			@filter_type = 2;
		EXEC sp_addmergearticle @publication = N'filters_merge', @article = N'Syn', @source_owner = N'dbo',
			@source_object = N'Syn', @type = N'synonym schema only'`)

	exec("CREATE LOGIN " + QuoteName(login) + " WITH PASSWORD = N'" + pass + "', CHECK_POLICY = OFF")
	t.Cleanup(func() { liveDropLogin(t, db, login) })
	exec(in + "CREATE USER " + QuoteName(login) + "; ALTER ROLE db_datareader ADD MEMBER " + QuoteName(login))
	reader := liveOpenAs(t, login, pass)
	t.Cleanup(func() { reader.Close() })
	readerSrv, err := NewServer(ctx, reader)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		who  string
		srv  *Server
		proc string
	}{{"sysadmin", liveServer(t, db, ctx), "dbo.FLTR_Manual"}, {"db_datareader", readerSrv, ""}} {
		articles := func(pub string) map[string]*Article {
			t.Helper()
			p, err := tc.srv.DatabaseRef(name).PublicationByName(ctx, pub)
			if err != nil {
				t.Fatalf("%s: %v", tc.who, err)
			}
			arts, err := p.Articles(ctx)
			if err != nil {
				t.Fatalf("%s: %v", tc.who, err)
			}
			out := map[string]*Article{}
			for _, a := range arts {
				out[a.Name] = a
			}
			return out
		}
		tran := articles("filters_tran")
		if a := tran["Manual"]; a == nil || a.Filter != "" || a.FilterObjectID == 0 || a.FilterProcedure != tc.proc {
			t.Errorf("%s: Manual = %+v, want procedure %q", tc.who, a, tc.proc)
		}
		merge := articles("filters_merge")
		if len(merge) != 4 {
			t.Fatalf("%s: merge articles = %v, want 4", tc.who, merge)
		}
		for _, a := range []*Article{tran["Syn"], merge["Syn"]} {
			if a == nil || a.Type != "synonym schema only" || !a.SchemaOnly {
				t.Errorf("%s: Syn = %+v, want a synonym schema only article", tc.who, a)
			}
		}
		for article, want := range map[string][]ArticleJoinFilter{
			"Parent": nil,
			"Child": {{Name: "Child_Parent", JoinArticle: "Parent", Clause: "[Parent].[Id] = [Child].[ParentId]",
				UniqueKey: true, FiltersRows: true}},
			"Note": {{Name: "Note_Parent", JoinArticle: "Parent", Clause: "[Parent].[Id] = [Note].[ParentId]",
				UniqueKey: true, LogicalRecord: true}},
		} {
			if got := merge[article].JoinFilters; !slices.Equal(got, want) {
				t.Errorf("%s: %s join filters = %+v, want %+v", tc.who, article, got, want)
			}
		}
	}
}
