-- Names that break quoting, in a case-sensitive database.
ALTER DATABASE CURRENT COLLATE Latin1_General_100_CS_AS;
GO
CREATE SCHEMA [s.dot] AUTHORIZATION dbo;
GO
CREATE SCHEMA [s]]br] AUTHORIZATION dbo;
GO
CREATE TABLE dbo.Item (Id int NOT NULL CONSTRAINT PK_Item PRIMARY KEY, ID int NULL, [id] int NULL);
CREATE TABLE dbo.ITEM (Id int NOT NULL CONSTRAINT PK_ITEM PRIMARY KEY, a int NULL);
CREATE INDEX IX_a ON dbo.Item (ID);
CREATE INDEX ix_A ON dbo.Item ([id]);
INSERT dbo.Item VALUES (1,2,3);
-- dbo.ITEM stays empty: Export fails when two tables with rows differ only in case.
GO
CREATE TABLE [s.dot].[we ird.$%/x] (
	[a]]b] int NOT NULL, [a.b] int NULL, [it's] nvarchar(20) NULL, ["q"] int NULL, [ lead] int NULL, [漢字 😀] int NULL,
	[per%cent] int NULL, [a<b>&c] int NULL, [select] int NULL,
	CONSTRAINT [PK ]]'.x] PRIMARY KEY ([a]]b]),
	CONSTRAINT [CK it's] CHECK ([a.b] > 0 OR [it's] = N'[a]]b]')
);
INSERT [s.dot].[we ird.$%/x] VALUES (1,2,N'it''s ]',4,5,6,7,8,9);
CREATE INDEX [IX ]] . ' "] ON [s.dot].[we ird.$%/x] ([a.b]) INCLUDE ([漢字 😀]);
EXEC sys.sp_addextendedproperty N'MS ''Desc]', N'it''s [x]', N'SCHEMA', N's.dot', N'TABLE', N'we ird.$%/x', N'COLUMN', N'a]b';
GO
CREATE TABLE [s]]br].[t.[u]]] (id int NOT NULL CONSTRAINT [PK.t] PRIMARY KEY, r int NULL CONSTRAINT [FK ]]x] REFERENCES [s.dot].[we ird.$%/x] ([a]]b]));
INSERT [s]]br].[t.[u]]] VALUES (1,1);
GO
DECLARE @s nvarchar(max) = N'CREATE TABLE dbo.[line' + NCHAR(13) + NCHAR(10) + N'break] ([c' + NCHAR(10) + N'd] int NOT NULL, [t' + NCHAR(9) + N'b] int NULL)';
EXEC (@s);
SET @s = N'INSERT dbo.[line' + NCHAR(13) + NCHAR(10) + N'break] VALUES (1,2)';
EXEC (@s);
GO
CREATE TABLE dbo.[-- not a comment */ /*] (id int NOT NULL, [$(var)] int NULL);
INSERT dbo.[-- not a comment */ /*] VALUES (1,1);
GO
CREATE VIEW [s.dot].[v]]w] AS SELECT [a]]b], [it's] AS [x]]y] FROM [s.dot].[we ird.$%/x];
GO
CREATE PROCEDURE [s]]br].[p.[q]]] @Id int, @Id_2 int = 2 AS
SELECT [a]]b] FROM [s.dot].[we ird.$%/x] WHERE [a.b] IN (@Id, @Id_2); -- ]]
GO
CREATE USER [dom.us'er]]] WITHOUT LOGIN;
CREATE ROLE [r.x] AUTHORIZATION [dom.us'er]]];
GRANT SELECT ON [s.dot].[we ird.$%/x] ([a]]b]) TO [r.x];
GO
