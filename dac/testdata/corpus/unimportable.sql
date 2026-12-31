-- What Microsoft exports and cannot import. Ours should.
ALTER DATABASE CURRENT COLLATE Latin1_General_100_CS_AS;
GO
-- Tables that differ only in case: Import gives one the rows of the other. (With
-- rows in both, Export fails too.)
CREATE TABLE dbo.Item (Id int NOT NULL, a int NULL, b int NULL);
CREATE TABLE dbo.ITEM (Id int NOT NULL, a int NULL);
INSERT dbo.Item VALUES (1,2,3);
GO
-- Names taken for SQLCMD variables: "The variable var could not be found".
CREATE TABLE dbo.[$(tab)] (id int NOT NULL, [$(var)] int NULL);
INSERT dbo.[$(tab)] VALUES (1,1);
GO
