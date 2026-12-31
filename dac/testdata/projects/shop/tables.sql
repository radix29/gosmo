CREATE SCHEMA [stock];
GO
-- Constraints without names, and expressions the server would rewrite.
create table stock.Part (
	id int identity primary key,
	code varchar(10) not null unique,
	qty int not null default 1 check (qty between 1 and 500),
	kind char(1) null check (kind in ('a', 'b', 'c')),
	made datetime2 not null default sysutcdatetime(),
	price decimal(9, 2) null,
	total as qty * price,
	label as convert(varchar(20), code) persisted,
	constraint CK_price check (price > 0 and price is not null)
);
GO
create index IX_kind on stock.Part (kind) include (qty) where kind is not null and qty > 5;
GO
create table dbo.PartUse (part int not null references stock.Part, [when] date not null, primary key (part, [when] desc));
GO
