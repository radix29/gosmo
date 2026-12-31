-- What Extract writes and Export refuses: filegroups, legacy objects, Service
-- Broker, signatures, unresolved names.
ALTER DATABASE CURRENT ADD FILEGROUP fg2;
DECLARE @s nvarchar(max) = N'ALTER DATABASE CURRENT ADD FILE (NAME = N''f2'', FILENAME = N''' + CONVERT(nvarchar(400), SERVERPROPERTY('InstanceDefaultDataPath')) + DB_NAME() + N'_f2.ndf'', SIZE = 8MB, FILEGROWTH = 8MB) TO FILEGROUP fg2';
EXEC (@s);
GO
CREATE PARTITION FUNCTION pf (int) AS RANGE LEFT FOR VALUES (10);
CREATE PARTITION SCHEME ps AS PARTITION pf TO ([PRIMARY], fg2, [PRIMARY]);
GO
CREATE TABLE dbo.Placed (id int NOT NULL CONSTRAINT PK_Placed PRIMARY KEY ON fg2, v nvarchar(max) NULL) ON fg2 TEXTIMAGE_ON fg2;
CREATE TABLE dbo.Parted (id int NOT NULL, v int NULL) ON ps (id);
INSERT dbo.Placed VALUES (1,N'a');
GO
CREATE RULE dbo.Positive AS @x > 0;
GO
CREATE DEFAULT dbo.Zero AS 0;
GO
CREATE TYPE dbo.Amount FROM int NULL;
GO
EXEC sys.sp_bindrule N'dbo.Positive', N'dbo.Amount';
EXEC sys.sp_bindefault N'dbo.Zero', N'dbo.Placed.id';
GO
CREATE TABLE dbo.Bound (id int NOT NULL, a dbo.Amount NULL);
GO
CREATE APPLICATION ROLE app WITH PASSWORD = 'Gosmo-dac-1!', DEFAULT_SCHEMA = dbo;
GRANT SELECT ON dbo.Placed TO app;
GO
CREATE MESSAGE TYPE [//g/req] VALIDATION = WELL_FORMED_XML;
CREATE MESSAGE TYPE [//g/rep] VALIDATION = NONE;
CREATE CONTRACT [//g/c] ([//g/req] SENT BY INITIATOR, [//g/rep] SENT BY TARGET);
GO
CREATE PROCEDURE dbo.Activated AS RETURN 0;
GO
CREATE QUEUE dbo.Q WITH STATUS = OFF, RETENTION = ON, ACTIVATION (STATUS = ON, PROCEDURE_NAME = dbo.Activated, MAX_QUEUE_READERS = 3, EXECUTE AS OWNER), POISON_MESSAGE_HANDLING (STATUS = OFF);
CREATE SERVICE [//g/s] ON QUEUE dbo.Q ([//g/c]);
CREATE ROUTE r1 WITH SERVICE_NAME = N'//g/s', ADDRESS = N'TCP://example.com:4022';
CREATE USER broker WITHOUT LOGIN;
CREATE REMOTE SERVICE BINDING rsb TO SERVICE N'//g/s' WITH USER = broker, ANONYMOUS = ON;
CREATE BROKER PRIORITY bp FOR CONVERSATION SET (CONTRACT_NAME = [//g/c], PRIORITY_LEVEL = 8);
GO
CREATE TABLE dbo.Sxi (id int NOT NULL CONSTRAINT PK_Sxi PRIMARY KEY, x xml NULL);
CREATE SELECTIVE XML INDEX sxi ON dbo.Sxi (x) FOR (p1 = '/a/b' AS SQL nvarchar(20), p2 = '/a/c' AS XQUERY 'xs:double' SINGLETON);
CREATE XML INDEX sxi2 ON dbo.Sxi (x) USING XML INDEX sxi FOR (p1);
GO
-- @since 17
ADD SENSITIVITY CLASSIFICATION TO dbo.Placed.v WITH (LABEL = 'Secret', LABEL_ID = '11111111-1111-1111-1111-111111111111', INFORMATION_TYPE = 'Name', INFORMATION_TYPE_ID = '22222222-2222-2222-2222-222222222222', RANK = HIGH);
GO
-- Unresolved and cross-database names; Export refuses both.
CREATE PROCEDURE dbo.Unresolved AS SELECT a FROM dbo.Missing; EXEC dbo.AlsoMissing;
GO
CREATE SYNONYM dbo.Elsewhere FOR other_db.dbo.Thing;
GO
CREATE VIEW dbo.Cross_db AS SELECT name FROM msdb.dbo.sysjobs;
GO
