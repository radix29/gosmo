-- Every object type of tier v1 A that Export also accepts, with its attributes.
ALTER DATABASE CURRENT SET CHANGE_TRACKING = ON (CHANGE_RETENTION = 3 DAYS, AUTO_CLEANUP = OFF);
ALTER DATABASE CURRENT SET RECURSIVE_TRIGGERS ON;
ALTER DATABASE CURRENT SET READ_COMMITTED_SNAPSHOT ON;
ALTER DATABASE CURRENT SET ALLOW_SNAPSHOT_ISOLATION ON;
ALTER DATABASE CURRENT SET RECOVERY SIMPLE;
ALTER DATABASE CURRENT SET QUERY_STORE = ON (OPERATION_MODE = READ_WRITE, MAX_STORAGE_SIZE_MB = 123, QUERY_CAPTURE_MODE = AUTO);
GO
ALTER DATABASE SCOPED CONFIGURATION SET MAXDOP = 3;
ALTER DATABASE SCOPED CONFIGURATION SET LEGACY_CARDINALITY_ESTIMATION = ON;
ALTER DATABASE SCOPED CONFIGURATION SET PARAMETER_SNIFFING = OFF;
GO
CREATE ROLE app_role;
CREATE ROLE app_owner AUTHORIZATION dbo;
CREATE USER app_user WITHOUT LOGIN WITH DEFAULT_SCHEMA = dbo;
CREATE USER gosmo_dac_login FOR LOGIN gosmo_dac_login WITH DEFAULT_SCHEMA = dbo;
ALTER ROLE app_role ADD MEMBER app_user;
ALTER ROLE db_datareader ADD MEMBER app_role;
GO
CREATE SCHEMA sales AUTHORIZATION app_owner;
GO
CREATE SCHEMA hist;
GO
CREATE TYPE dbo.Code FROM char(4) NOT NULL;
CREATE TYPE sales.Lines AS TABLE (
	n int NOT NULL IDENTITY(1,1), code char(4) COLLATE Latin1_General_BIN2 NOT NULL DEFAULT ('none'), qty int NULL CHECK (qty > 0),
	twice AS (qty * 2), PRIMARY KEY NONCLUSTERED (n), UNIQUE CLUSTERED (code, n DESC), INDEX ix_qty (qty)
);
GO
CREATE XML SCHEMA COLLECTION dbo.Orders AS N'<xsd:schema xmlns:xsd="http://www.w3.org/2001/XMLSchema" targetNamespace="urn:o"><xsd:element name="o" type="xsd:int"/></xsd:schema>';
CREATE SEQUENCE sales.OrderNo AS bigint START WITH 100 INCREMENT BY 5 MINVALUE 100 MAXVALUE 100000 CYCLE CACHE 20;
CREATE SEQUENCE dbo.Plain AS tinyint START WITH 1 NO CACHE;
CREATE SYNONYM dbo.Cust FOR sales.Customer;
GO
CREATE PARTITION FUNCTION pf_year (datetime2(0)) AS RANGE RIGHT FOR VALUES ('2023-01-01','2024-01-01');
CREATE PARTITION FUNCTION pf_int (int) AS RANGE LEFT FOR VALUES (10,20);
CREATE PARTITION SCHEME ps_year AS PARTITION pf_year ALL TO ([PRIMARY]);
CREATE PARTITION SCHEME ps_int AS PARTITION pf_int ALL TO ([PRIMARY]);
GO
CREATE FUNCTION sales.Tax (@amount money, @rate decimal(5,4) = 0.19) RETURNS money WITH SCHEMABINDING, RETURNS NULL ON NULL INPUT AS
BEGIN
	RETURN @amount * @rate;
END
GO
CREATE FUNCTION dbo.Valid (@c varchar(10)) RETURNS bit AS BEGIN RETURN CASE WHEN @c LIKE '[A-Z]%' OR @c IS NULL THEN 1 ELSE 0 END END
GO
CREATE TABLE sales.Customer (
	id int IDENTITY(1,1) NOT FOR REPLICATION NOT NULL,
	guid uniqueidentifier ROWGUIDCOL NOT NULL CONSTRAINT DF_Customer_guid DEFAULT (NEWSEQUENTIALID()),
	code dbo.Code,
	name nvarchar(100) COLLATE Latin1_General_CS_AS NOT NULL,
	email varchar(100) MASKED WITH (FUNCTION = 'email()') NULL,
	secret int MASKED WITH (FUNCTION = 'random(1, 100)') NULL,
	grade varchar(10) NULL CONSTRAINT DF_Customer_grade DEFAULT ('A'),
	created datetime2(0) NOT NULL DEFAULT (SYSUTCDATETIME()),
	balance money NOT NULL CONSTRAINT DF_Customer_balance DEFAULT ((0)),
	tax AS (sales.Tax([balance],(0.2))) PERSISTED,
	upname AS (UPPER([name])),
	doc xml (DOCUMENT dbo.Orders) NULL,
	free xml NULL,
	place geography NULL,
	shape geometry NULL,
	CONSTRAINT PK_Customer PRIMARY KEY CLUSTERED (id) WITH (FILLFACTOR = 80, PAD_INDEX = ON),
	CONSTRAINT UQ_Customer_guid UNIQUE NONCLUSTERED (guid) WITH (IGNORE_DUP_KEY = ON),
	CONSTRAINT CK_Customer_grade CHECK (dbo.Valid([grade]) = 1),
	CHECK (balance >= -1000)
);
ALTER TABLE sales.Customer SET (LOCK_ESCALATION = DISABLE);
ALTER TABLE sales.Customer ENABLE CHANGE_TRACKING WITH (TRACK_COLUMNS_UPDATED = ON);
GO
CREATE TABLE sales.[Order] (
	id bigint NOT NULL CONSTRAINT DF_Order_id DEFAULT (NEXT VALUE FOR sales.OrderNo),
	customer int NOT NULL, placed datetime2(0) NOT NULL, state tinyint NOT NULL, note nvarchar(max) NULL, parent bigint NULL,
	CONSTRAINT PK_Order PRIMARY KEY NONCLUSTERED (id) ON [PRIMARY],
	CONSTRAINT FK_Order_Customer FOREIGN KEY (customer) REFERENCES sales.Customer (id) ON DELETE CASCADE ON UPDATE NO ACTION,
	CONSTRAINT FK_Order_Parent FOREIGN KEY (parent) REFERENCES sales.[Order] (id) NOT FOR REPLICATION,
	CONSTRAINT CK_Order_state CHECK NOT FOR REPLICATION (state < 10),
	CONSTRAINT CK_Order_placed CHECK (placed > '2000-01-01')
) ON ps_year (placed);
CREATE CLUSTERED INDEX CX_Order ON sales.[Order] (placed, id DESC) WITH (DATA_COMPRESSION = PAGE ON PARTITIONS (1), DATA_COMPRESSION = ROW ON PARTITIONS (2 TO 3)) ON ps_year (placed);
CREATE NONCLUSTERED INDEX IX_Order_customer ON sales.[Order] (customer) INCLUDE (state) WHERE state > 1
	WITH (ALLOW_ROW_LOCKS = OFF, ALLOW_PAGE_LOCKS = OFF, STATISTICS_NORECOMPUTE = ON, FILLFACTOR = 70);
CREATE UNIQUE INDEX UX_Order ON sales.[Order] (id, placed) WITH (IGNORE_DUP_KEY = ON) ON ps_year (placed);
CREATE INDEX IX_Order_off ON sales.[Order] (state) ON [PRIMARY];
CREATE STATISTICS st_order ON sales.[Order] (state, customer) WHERE state > 2 WITH NORECOMPUTE;
ALTER INDEX IX_Order_off ON sales.[Order] DISABLE;
ALTER TABLE sales.[Order] SET (LOCK_ESCALATION = AUTO);
GO
INSERT sales.Customer (guid,code,name,email,secret,grade,created,balance,doc,free,place,shape) VALUES
 ('00000000-0000-0000-0000-000000000001','AB',N'Ann','ann@example.com',5,'A','2024-01-01',10,N'<o xmlns="urn:o">1</o>',N'<f a="1"/>',geography::Point(47,-122,4326),'POINT (1 1)'),
 ('00000000-0000-0000-0000-000000000002','CDEF',N'Bob',NULL,NULL,NULL,'2024-01-02',-5,NULL,NULL,NULL,NULL);
INSERT sales.[Order] (id,customer,placed,state,note,parent) VALUES
 (100,1,'2022-06-01',1,NULL,NULL),(105,1,'2023-06-01',2,N'n',100),(110,2,'2024-06-01',3,N'',NULL);
SELECT NEXT VALUE FOR sales.OrderNo;
GO
-- Untrusted and disabled constraints.
CREATE TABLE dbo.Trust (id int NOT NULL CONSTRAINT PK_Trust PRIMARY KEY, a int NULL, c int NULL);
INSERT dbo.Trust VALUES (1,-1,99);
ALTER TABLE dbo.Trust WITH NOCHECK ADD CONSTRAINT CK_untrusted CHECK (a > 0);
ALTER TABLE dbo.Trust WITH NOCHECK ADD CONSTRAINT FK_untrusted FOREIGN KEY (c) REFERENCES sales.Customer (id) ON DELETE SET NULL;
ALTER TABLE dbo.Trust WITH NOCHECK ADD CONSTRAINT CK_disabled CHECK (a > 1);
ALTER TABLE dbo.Trust NOCHECK CONSTRAINT CK_disabled;
ALTER TABLE dbo.Trust WITH NOCHECK ADD CONSTRAINT FK_disabled FOREIGN KEY (a) REFERENCES sales.Customer (id);
ALTER TABLE dbo.Trust NOCHECK CONSTRAINT FK_disabled;
GO
-- Two tables whose foreign keys form a cycle, with rows.
CREATE TABLE dbo.CycleA (id int NOT NULL CONSTRAINT PK_CycleA PRIMARY KEY, b int NULL);
CREATE TABLE dbo.CycleB (id int NOT NULL CONSTRAINT PK_CycleB PRIMARY KEY, a int NULL CONSTRAINT FK_BA REFERENCES dbo.CycleA (id));
ALTER TABLE dbo.CycleA ADD CONSTRAINT FK_AB FOREIGN KEY (b) REFERENCES dbo.CycleB (id) ON UPDATE CASCADE;
INSERT dbo.CycleA VALUES (1,NULL);
INSERT dbo.CycleB VALUES (1,1);
UPDATE dbo.CycleA SET b = 1;
GO
CREATE TABLE dbo.Docs (id int NOT NULL CONSTRAINT PK_Docs PRIMARY KEY, x xml NULL, p geometry NULL, g geography NULL) WITH (DATA_COMPRESSION = ROW);
CREATE PRIMARY XML INDEX XP ON dbo.Docs (x);
CREATE XML INDEX XS_path ON dbo.Docs (x) USING XML INDEX XP FOR PATH;
CREATE XML INDEX XS_value ON dbo.Docs (x) USING XML INDEX XP FOR VALUE;
CREATE SPATIAL INDEX SP_p ON dbo.Docs (p) USING GEOMETRY_GRID WITH (BOUNDING_BOX = (0,0,500,200), GRIDS = (LOW,LOW,MEDIUM,HIGH), CELLS_PER_OBJECT = 64);
CREATE SPATIAL INDEX SP_g ON dbo.Docs (g) USING GEOGRAPHY_AUTO_GRID;
INSERT dbo.Docs VALUES (1,N'<a/>','POINT (3 4)',NULL);
GO
CREATE TABLE dbo.Facts (d int NOT NULL, k int NOT NULL, v decimal(18,2) NULL, INDEX CCI CLUSTERED COLUMNSTORE WITH (COMPRESSION_DELAY = 10));
-- Inline: as a statement of its own it needs more memory than a small server grants.
CREATE TABLE dbo.FactsNc (
	d int NOT NULL, k int NOT NULL, v decimal(18,2) NULL,
	INDEX NCCI NONCLUSTERED COLUMNSTORE (d, k) WHERE k > 5 WITH (DATA_COMPRESSION = COLUMNSTORE_ARCHIVE)
) ON ps_int (d);
INSERT dbo.Facts VALUES (1,1,1.5),(2,2,NULL);
INSERT dbo.FactsNc VALUES (5,1,1.5),(15,6,NULL),(25,7,0);
GO
-- The period is added over fixed values, so the rows are the same in every run.
CREATE TABLE dbo.Temporal (
	id int NOT NULL CONSTRAINT PK_Temporal PRIMARY KEY, v nvarchar(20) NULL, f datetime2 NOT NULL, t datetime2 NOT NULL
);
CREATE TABLE hist.Temporal (id int NOT NULL, v nvarchar(20) NULL, f datetime2 NOT NULL, t datetime2 NOT NULL);
INSERT dbo.Temporal VALUES (1,N'uno','2024-02-01','9999-12-31T23:59:59.9999999'),(2,N'two','2024-01-01','9999-12-31T23:59:59.9999999');
INSERT hist.Temporal VALUES (1,N'one','2024-01-01','2024-02-01');
GO
ALTER TABLE dbo.Temporal ADD PERIOD FOR SYSTEM_TIME (f, t);
GO
ALTER TABLE dbo.Temporal ALTER COLUMN f ADD HIDDEN;
ALTER TABLE dbo.Temporal ALTER COLUMN t ADD HIDDEN;
ALTER TABLE dbo.Temporal SET (SYSTEM_VERSIONING = ON (HISTORY_TABLE = hist.Temporal, DATA_CONSISTENCY_CHECK = ON));
GO
-- @since 14
CREATE TABLE dbo.Retained (
	id int NOT NULL CONSTRAINT PK_Retained PRIMARY KEY,
	f datetime2 GENERATED ALWAYS AS ROW START NOT NULL, t datetime2 GENERATED ALWAYS AS ROW END NOT NULL, PERIOD FOR SYSTEM_TIME (f, t)
) WITH (SYSTEM_VERSIONING = ON (HISTORY_TABLE = hist.Retained, HISTORY_RETENTION_PERIOD = 6 MONTHS));
GO
-- @since 14
CREATE TABLE dbo.Person (id int NOT NULL CONSTRAINT PK_Person PRIMARY KEY, name nvarchar(50) NULL) AS NODE;
CREATE TABLE dbo.Likes (since date NULL) AS EDGE;
INSERT dbo.Person VALUES (1,N'a'),(2,N'b');
INSERT dbo.Likes SELECT p.$node_id, q.$node_id, '2024-01-01' FROM dbo.Person p, dbo.Person q WHERE p.id = 1 AND q.id = 2;
GO
-- @since 17
CREATE TABLE dbo.Knows (CONSTRAINT EC_Knows CONNECTION (dbo.Person TO dbo.Person) ON DELETE CASCADE) AS EDGE;
CREATE TABLE dbo.Resumable (id int NOT NULL, INDEX ix_seq (id) WITH (OPTIMIZE_FOR_SEQUENTIAL_KEY = ON), INDEX ix_xml (id DESC));
GO
CREATE VIEW sales.Totals WITH SCHEMABINDING AS
	SELECT customer, COUNT_BIG(*) AS n FROM sales.[Order] GROUP BY customer;
GO
CREATE UNIQUE CLUSTERED INDEX CX_Totals ON sales.Totals (customer);
CREATE INDEX IX_Totals ON sales.Totals (n);
GO
-- Text kept as written: comments before the head, odd spacing, WITH CHECK OPTION.
/* leading */ create   VIEW dbo.Checked (a, [b c]) WITH VIEW_METADATA
AS SELECT id, name FROM sales.Customer WHERE id > 0 WITH CHECK OPTION -- trailing
GO
CREATE VIEW dbo.Nested AS SELECT v.a, t.n FROM dbo.Checked v JOIN sales.Totals t ON t.customer = v.a;
GO
CREATE PROCEDURE sales.Place
	@customer int, @when datetime2(0) = NULL, @lines sales.Lines READONLY, @text nvarchar(20) = N'it''s, AS', @n money = $1.5, @id bigint = 0 OUTPUT
WITH EXECUTE AS 'app_user', RECOMPILE
AS
BEGIN
	SET NOCOUNT ON;
	INSERT sales.[Order] (customer, placed, state) SELECT @customer, @when, 1;
	EXEC dbo.Log1 @text;
END
GO
CREATE PROCEDURE dbo.Log1 @t nvarchar(20) = N'x' AS SELECT 1 AS x WHERE @t <> '';
GO
CREATE FUNCTION sales.ByCustomer (@c int) RETURNS TABLE WITH SCHEMABINDING AS RETURN (SELECT id, placed FROM sales.[Order] WHERE customer = @c);
GO
CREATE FUNCTION dbo.Split (@s nvarchar(max), @d nchar(1) = N',')
RETURNS @r TABLE (n int IDENTITY(1,1) PRIMARY KEY, v nvarchar(100) COLLATE Latin1_General_BIN NULL DEFAULT (N''))
AS
BEGIN
	INSERT @r (v) SELECT value FROM STRING_SPLIT(@s, @d);
	RETURN;
END
GO
SET ANSI_NULLS OFF;
SET QUOTED_IDENTIFIER OFF;
GO
CREATE PROCEDURE dbo.OldSettings AS SELECT "text" AS a WHERE NULL = NULL;
GO
SET ANSI_NULLS ON;
SET QUOTED_IDENTIFIER ON;
GO
CREATE TRIGGER sales.TR_Order1 ON sales.[Order] AFTER INSERT, UPDATE AS SET NOCOUNT ON;
GO
CREATE TRIGGER sales.TR_Order2 ON sales.[Order] WITH EXECUTE AS CALLER FOR INSERT NOT FOR REPLICATION AS RETURN;
GO
CREATE TRIGGER sales.TR_Order3 ON sales.[Order] AFTER DELETE AS RETURN;
GO
DISABLE TRIGGER sales.TR_Order3 ON sales.[Order];
EXEC sys.sp_settriggerorder N'sales.TR_Order2', N'First', N'INSERT';
EXEC sys.sp_settriggerorder N'sales.TR_Order1', N'Last', N'INSERT';
GO
CREATE TRIGGER dbo.TR_Nested ON dbo.Nested INSTEAD OF INSERT AS RETURN;
GO
CREATE TRIGGER TR_Ddl ON DATABASE FOR CREATE_TABLE, DROP_TABLE AS RETURN;
GO
DISABLE TRIGGER TR_Ddl ON DATABASE;
GO
CREATE FUNCTION dbo.Allow (@c int) RETURNS TABLE WITH SCHEMABINDING AS RETURN SELECT 1 AS ok WHERE @c > 0 OR USER_NAME() = N'dbo';
GO
CREATE SECURITY POLICY dbo.OrderPolicy
	ADD FILTER PREDICATE dbo.Allow(id) ON dbo.Trust,
	ADD BLOCK PREDICATE dbo.Allow(id) ON dbo.Trust AFTER INSERT
	WITH (STATE = OFF, SCHEMABINDING = ON);
GO
GRANT SELECT ON sales.Customer TO app_role;
GRANT UPDATE ON sales.Customer (name, grade) TO app_role;
DENY DELETE ON sales.Customer TO app_role;
GRANT EXECUTE ON SCHEMA::sales TO app_role WITH GRANT OPTION;
GRANT VIEW DEFINITION TO app_user;
GRANT EXECUTE ON TYPE::sales.Lines TO app_user;
GRANT IMPERSONATE ON USER::app_user TO app_role;
GRANT REFERENCES ON XML SCHEMA COLLECTION::dbo.Orders TO app_role;
GRANT UNMASK TO app_role;
GO
EXEC sys.sp_addextendedproperty N'MS_Description', N'The database';
EXEC sys.sp_addextendedproperty N'MS_Description', N'Customers', N'SCHEMA', N'sales', N'TABLE', N'Customer';
EXEC sys.sp_addextendedproperty N'MS_Description', N'Name', N'SCHEMA', N'sales', N'TABLE', N'Customer', N'COLUMN', N'name';
EXEC sys.sp_addextendedproperty N'n', 5, N'SCHEMA', N'sales', N'TABLE', N'Customer', N'CONSTRAINT', N'PK_Customer';
EXEC sys.sp_addextendedproperty N'p', N'param', N'SCHEMA', N'sales', N'PROCEDURE', N'Place', N'PARAMETER', N'@customer';
EXEC sys.sp_addextendedproperty N'i', NULL, N'SCHEMA', N'sales', N'TABLE', N'Order', N'INDEX', N'CX_Order';
GO
