-- A reference to another project's database, through a SQLCMD variable.
CREATE VIEW dbo.AllParts AS SELECT id, code FROM [$(ShopDb)].stock.Part;
GO
CREATE TABLE dbo.Local (id int NOT NULL PRIMARY KEY, j nvarchar(max) NULL CHECK (isjson(j) = 1));
GO
