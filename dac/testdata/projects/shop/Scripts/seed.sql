IF NOT EXISTS (SELECT 1 FROM stock.Part) INSERT stock.Part (code) VALUES ('seed');
