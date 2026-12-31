-- Every column type, NOT NULL and NULL, with extremes, empty values and NULLs.
-- @since N: the next batch runs on major version N and later.
CREATE TYPE dbo.Phone FROM varchar(20) NOT NULL;
CREATE TYPE dbo.Note FROM nvarchar(max) NULL;
CREATE TYPE dbo.Price FROM decimal(9,3) NOT NULL;
GO
CREATE TABLE dbo.Numbers (
	id int IDENTITY(10,5) NOT NULL CONSTRAINT PK_Numbers PRIMARY KEY,
	ti tinyint NOT NULL, tin tinyint NULL,
	si smallint NOT NULL, sin smallint NULL,
	i int NOT NULL, inn int NULL,
	bi bigint NOT NULL, bin bigint NULL,
	b bit NOT NULL, bn bit NULL,
	r real NOT NULL, rn real NULL,
	f float NOT NULL, fn float NULL, f24 float(24) NOT NULL,
	d decimal(38,0) NOT NULL, dn decimal(38,38) NULL, d1 decimal(1,0) NOT NULL,
	n numeric(18,4) NOT NULL, nn numeric(18,4) NULL,
	m money NOT NULL, mn money NULL,
	sm smallmoney NOT NULL, smn smallmoney NULL,
	c AS (i * 2), cp AS (CONVERT(bigint, i) + 1) PERSISTED NOT NULL,
	rv rowversion NOT NULL
);
GO
INSERT dbo.Numbers (ti,tin,si,sin,i,inn,bi,bin,b,bn,r,rn,f,fn,f24,d,dn,d1,n,nn,m,mn,sm,smn) VALUES
 (0,0,-32768,-32768,-1073741824,-2147483648,-9223372036854775808,-9223372036854775808,0,0,-3.4E38,0,-1.79E308,0,0,
  -99999999999999999999999999999999999999,-0.99999999999999999999999999999999999999,-9,-99999999999999.9999,0,
  -922337203685477.5808,-0.0001,-214748.3648,-0.0001),
 (255,255,32767,32767,1073741823,2147483647,9223372036854775807,9223372036854775807,1,1,3.4E38,1.18E-38,1.79E308,2.23E-308,1.5,
  99999999999999999999999999999999999999,0.99999999999999999999999999999999999999,9,99999999999999.9999,1.5,
  922337203685477.5807,1,214748.3647,1),
 (1,NULL,1,NULL,1,NULL,1,NULL,1,NULL,1,NULL,0.1,NULL,0.1,0,NULL,0,0,NULL,0,NULL,0,NULL);
DELETE dbo.Numbers WHERE id = 15;
INSERT dbo.Numbers (ti,si,i,bi,b,r,f,f24,d,d1,n,m,sm) VALUES (7,7,7,7,1,7,7,7,7,7,7,7,7);
GO
CREATE TABLE dbo.Times (
	id int NOT NULL CONSTRAINT PK_Times PRIMARY KEY,
	d date NOT NULL, dn date NULL,
	t0 time(0) NOT NULL, t3 time(3) NULL, t7 time(7) NULL,
	d20 datetime2(0) NOT NULL, d23 datetime2(3) NULL, d27 datetime2(7) NULL,
	o0 datetimeoffset(0) NOT NULL, o3 datetimeoffset(3) NULL, o7 datetimeoffset(7) NULL,
	dt datetime NOT NULL, dtn datetime NULL,
	sd smalldatetime NOT NULL, sdn smalldatetime NULL
);
INSERT dbo.Times VALUES
 (1,'0001-01-01','0001-01-01','00:00:00','00:00:00','00:00:00','0001-01-01','0001-01-01','0001-01-01',
  '0001-01-02T00:00:00+00:00','0001-01-02T00:00:00+14:00','0001-01-01T00:00:00-14:00','17530101','17530101','19000101','19000101'),
 (2,'9999-12-31','9999-12-31','23:59:59','23:59:59.999','23:59:59.9999999','9999-12-31T23:59:59','9999-12-31T23:59:59.999','9999-12-31T23:59:59.9999999',
  '9999-12-31T09:59:59-14:00','9999-12-31T23:59:59.999+14:00','9999-12-31T23:59:59.9999999+00:00','99991231 23:59:59.997','99991231 23:59:59.997','20790606 23:59','20790606 23:59'),
 (3,'2024-02-29',NULL,'12:34:56',NULL,NULL,'2024-02-29T12:34:56',NULL,NULL,'2024-02-29T12:34:56+05:45',NULL,NULL,'20240229 12:34:56.003',NULL,'20240229 12:34',NULL);
GO
CREATE TABLE dbo.Texts (
	id int NOT NULL CONSTRAINT PK_Texts PRIMARY KEY,
	c char(8) NOT NULL, cn char(8) NULL,
	nc nchar(8) NOT NULL, ncn nchar(8) NULL,
	vc varchar(50) NOT NULL, vcn varchar(50) NULL,
	nvc nvarchar(50) NOT NULL, nvcn nvarchar(50) NULL,
	vm varchar(max) NOT NULL, vmn varchar(max) NULL,
	nm nvarchar(max) NOT NULL, nmn nvarchar(max) NULL,
	tx text NOT NULL, txn text NULL, nt ntext NOT NULL, ntn ntext NULL,
	x xml NOT NULL, xn xml NULL,
	sy sysname NOT NULL
);
INSERT dbo.Texts VALUES
 (1,'','','','','','','','','','','','','','','','','','',N''),
 (2,'abc','abc',N'日本',N'日本','caf'+CHAR(233),'x  ',N'😀 '+NCHAR(0xD800)+N'x',NCHAR(0xDC00),
  REPLICATE(CONVERT(varchar(max),'0123456789'),1000),'y',REPLICATE(CONVERT(nvarchar(max),N'aé漢😀'),2000),N'z',
  'text','text',N'ntext 漢',N'ntext',N'<a b="1">é漢</a>',N'<a/><b/>text',N'sys'),
 (3,'12345678',NULL,N'12345678',NULL,REPLICATE('v',50),NULL,REPLICATE(N'n',50),NULL,CHAR(13)+CHAR(10)+CHAR(9),NULL,N' ',NULL,' ',NULL,N' ',NULL,N'<r/>',NULL,N'dbo');
GO
-- Code pages that are not the database's: Japanese, Cyrillic, and Latin1 _BIN2.
CREATE TABLE dbo.CodePages (
	id int NOT NULL CONSTRAINT PK_CodePages PRIMARY KEY,
	ja char(8) COLLATE Japanese_CI_AS NOT NULL, jan varchar(20) COLLATE Japanese_CI_AS NULL,
	ru varchar(20) COLLATE Cyrillic_General_CI_AS NOT NULL, rum varchar(max) COLLATE Cyrillic_General_CI_AS NULL,
	bi varchar(20) COLLATE Latin1_General_BIN2 NOT NULL
);
INSERT dbo.CodePages VALUES (1,N'日本',N'日本語テスト',N'Привет',N'Мир','a'), (2,'',NULL,'',NULL,'');
GO
-- @since 17
CREATE TABLE dbo.Utf8 (
	id int NOT NULL CONSTRAINT PK_Utf8 PRIMARY KEY,
	c char(8) COLLATE Latin1_General_100_CI_AS_SC_UTF8 NOT NULL,
	v varchar(30) COLLATE Latin1_General_100_CI_AS_SC_UTF8 NULL
);
INSERT dbo.Utf8 VALUES (1,N'漢é',N'漢é😀'), (2,'',NULL);
GO
CREATE TABLE dbo.Binaries (
	id int NOT NULL CONSTRAINT PK_Binaries PRIMARY KEY,
	b binary(4) NOT NULL, bn binary(4) NULL,
	vb varbinary(20) NOT NULL, vbn varbinary(20) NULL,
	vm varbinary(max) NOT NULL, vmn varbinary(max) NULL,
	im image NOT NULL, imn image NULL,
	u uniqueidentifier ROWGUIDCOL NOT NULL, un uniqueidentifier NULL,
	rvn rowversion NULL
);
INSERT dbo.Binaries (id,b,bn,vb,vbn,vm,vmn,im,imn,u,un) VALUES
 (1,0x,0x,0x,0x,0x,0x,0x,0x,'00000000-0000-0000-0000-000000000000','00000000-0000-0000-0000-000000000000'),
 (2,0xFFFFFFFF,0x01020304,0xFFFF,0x00,0xFFFFFFFFFFFFFFFF,0x0001,0xFFFFFFFF,0x00,'00112233-4455-6677-8899-AABBCCDDEEFF','FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF'),
 (3,0x01,NULL,0x01,NULL,0x01,NULL,0x01,NULL,'6F9619FF-8B86-D011-B42D-00C04FC964FF',NULL);
GO
-- The chunked (max) form: 24 MB in one value, and 5 MB that stays plain. One
-- repeated character, so the package stays small.
CREATE TABLE dbo.Large (id int NOT NULL CONSTRAINT PK_Large PRIMARY KEY, v varchar(max) NULL, b varbinary(max) NULL);
INSERT dbo.Large VALUES
 (1,REPLICATE(CONVERT(varchar(max),'a'),12000000),NULL),
 (2,NULL,CONVERT(varbinary(max),REPLICATE(CONVERT(varchar(max),'b'),5000000))),
 (3,'end',0x00);
GO
CREATE TABLE dbo.Clr (
	id int NOT NULL CONSTRAINT PK_Clr PRIMARY KEY,
	h hierarchyid NOT NULL, hn hierarchyid NULL,
	g geometry NOT NULL, gn geometry NULL,
	gg geography NOT NULL, ggn geography NULL
);
INSERT dbo.Clr VALUES
 (1,'/','/1/2.5/','POINT (1 2)','POLYGON ((0 0, 4 0, 4 4, 0 0))',geography::STGeomFromText('POINT(-122.3 47.6)',4326),geography::STGeomFromText('LINESTRING(-122.3 47.6, -122.4 47.7)',4326)),
 (2,'/1/',NULL,'POINT EMPTY',NULL,geography::STGeomFromText('POINT EMPTY',4326),NULL);
GO
CREATE TABLE dbo.Variants (id int NOT NULL CONSTRAINT PK_Variants PRIMARY KEY, v sql_variant NULL, vr sql_variant NOT NULL);
INSERT dbo.Variants VALUES (1,NULL,CONVERT(int,-1));
INSERT dbo.Variants VALUES (2,CONVERT(bigint,1),CONVERT(smallint,2));
INSERT dbo.Variants VALUES (3,CONVERT(tinyint,3),CONVERT(bit,1));
INSERT dbo.Variants VALUES (4,CONVERT(decimal(5,2),1.25),CONVERT(numeric(38,10),-1.5));
INSERT dbo.Variants VALUES (5,CONVERT(money,1.5),CONVERT(smallmoney,-1.5));
INSERT dbo.Variants VALUES (6,CONVERT(float,0.1),CONVERT(real,0.5));
INSERT dbo.Variants VALUES (7,CONVERT(date,'2024-02-29'),CONVERT(time(3),'12:34:56.789'));
INSERT dbo.Variants VALUES (8,CONVERT(datetime2(2),'2024-02-29T12:34:56.78'),CONVERT(datetimeoffset(7),'2024-02-29T12:34:56.1234567+05:45'));
INSERT dbo.Variants VALUES (9,CONVERT(datetime,'20240229 12:34:56.003'),CONVERT(smalldatetime,'20240229 12:34'));
INSERT dbo.Variants VALUES (10,CONVERT(char(5),'abc'),'caf'+CHAR(233));
INSERT dbo.Variants VALUES (11,CONVERT(nchar(5),N'漢'),N'漢😀');
INSERT dbo.Variants VALUES (12,CONVERT(binary(4),0x0102),0x01);
INSERT dbo.Variants VALUES (13,CONVERT(uniqueidentifier,'00112233-4455-6677-8899-AABBCCDDEEFF'),'');
INSERT dbo.Variants VALUES (14,N'Мир' COLLATE Cyrillic_General_CI_AS,CONVERT(varchar(10),N'Мир' COLLATE Cyrillic_General_CI_AS));
GO
CREATE TABLE dbo.Aliased (
	id int NOT NULL CONSTRAINT PK_Aliased PRIMARY KEY,
	p dbo.Phone, pn dbo.Phone NULL, n dbo.Note, nr dbo.Note NOT NULL, pr dbo.Price, prn dbo.Price NULL
);
INSERT dbo.Aliased VALUES (1,'123','123',N'n',N'r',1.125,-1.125), (2,'',NULL,NULL,N'',0,NULL);
GO
CREATE TABLE dbo.Sparse (
	id int NOT NULL CONSTRAINT PK_Sparse PRIMARY KEY,
	a int SPARSE NULL, b nvarchar(20) SPARSE NULL, [every] xml COLUMN_SET FOR ALL_SPARSE_COLUMNS
);
INSERT dbo.Sparse (id,a,b) VALUES (1,1,N'x'), (2,NULL,NULL), (3,NULL,N'<&>');
CREATE TABLE dbo.SparsePlain (id int NOT NULL CONSTRAINT PK_SparsePlain PRIMARY KEY, a int SPARSE NULL, d datetime SPARSE NULL);
INSERT dbo.SparsePlain VALUES (1,1,NULL), (2,NULL,'20240101');
GO
-- A nullable column with a default: a NULL row must stay NULL.
CREATE TABLE dbo.NullDefaults (
	id int NOT NULL CONSTRAINT PK_NullDefaults PRIMARY KEY,
	a int NULL CONSTRAINT DF_NullDefaults_a DEFAULT (42),
	s varchar(10) NULL DEFAULT ('dflt'),
	w datetime2 NULL CONSTRAINT DF_NullDefaults_w DEFAULT (SYSUTCDATETIME())
);
INSERT dbo.NullDefaults VALUES (1,NULL,NULL,NULL), (2,1,'a','2024-01-01');
CREATE TABLE dbo.NoRows (id int NOT NULL, v nvarchar(max) NULL);
-- A heap with duplicate rows, and one with a single nullable column.
CREATE TABLE dbo.Heap (a int NULL, b varchar(5) NULL);
INSERT dbo.Heap VALUES (1,'a'),(1,'a'),(NULL,NULL),(2,'');
GO
-- @since 17
-- Two tables: Microsoft's Import hangs on one with two columns of each type.
CREATE TABLE dbo.Jsons (id int NOT NULL CONSTRAINT PK_Jsons PRIMARY KEY, j json NOT NULL, jn json NULL);
INSERT dbo.Jsons VALUES (1,N'{"a":[1,2,"é漢"]}',N'[]'), (2,N'{}',NULL);
CREATE TABLE dbo.Vectors (id int NOT NULL CONSTRAINT PK_Vectors PRIMARY KEY, v vector(3) NOT NULL, vn vector(3) NULL);
INSERT dbo.Vectors VALUES (1,'[1,2,3]','[0.1,-1e10,0]'), (2,'[0,0,0]',NULL);
GO
