create view stock.Cheap as select id, code, price from stock.Part where price < 10
GO
CREATE FUNCTION stock.Twice (@n int) RETURNS int AS BEGIN RETURN @n * 2 END
GO
CREATE PROCEDURE stock.AddPart @code varchar(10), @qty int = 1 AS
	-- The region comes from a SQLCMD variable.
	INSERT stock.Part (code, qty) VALUES (@code + N'$(Region)', stock.Twice(@qty));
GO
CREATE ROLE clerk;
GO
GRANT EXECUTE ON stock.AddPart TO clerk;
GO
EXECUTE sp_addextendedproperty @name = N'MS_Description', @value = N'Parts', @level0type = N'SCHEMA', @level0name = N'stock', @level1type = N'TABLE', @level1name = N'Part';
GO
