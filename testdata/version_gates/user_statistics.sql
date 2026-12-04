-- major 13

SELECT s.name, s.has_filter, ISNULL(s.filter_definition, ''),
       s.no_recompute, s.is_incremental, CAST(0 AS bit),
       CAST(NULL AS float), c.name, s.object_id
FROM   sys.stats s
JOIN   sys.stats_columns sc ON sc.object_id = s.object_id AND sc.stats_id = s.stats_id
JOIN   sys.columns c ON c.object_id = sc.object_id AND c.column_id = sc.column_id
WHERE  s.user_created = 1 AND s.object_id = @p1
ORDER  BY s.object_id, s.name, sc.stats_column_id
-- major 14

SELECT s.name, s.has_filter, ISNULL(s.filter_definition, ''),
       s.no_recompute, s.is_incremental, CAST(0 AS bit),
       CAST(NULL AS float), c.name, s.object_id
FROM   sys.stats s
JOIN   sys.stats_columns sc ON sc.object_id = s.object_id AND sc.stats_id = s.stats_id
JOIN   sys.columns c ON c.object_id = sc.object_id AND c.column_id = sc.column_id
WHERE  s.user_created = 1 AND s.object_id = @p1
ORDER  BY s.object_id, s.name, sc.stats_column_id
-- major 15

SELECT s.name, s.has_filter, ISNULL(s.filter_definition, ''),
       s.no_recompute, s.is_incremental, CAST(0 AS bit),
       sp.persisted_sample_percent, c.name, s.object_id
FROM   sys.stats s
JOIN   sys.stats_columns sc ON sc.object_id = s.object_id AND sc.stats_id = s.stats_id
JOIN   sys.columns c ON c.object_id = sc.object_id AND c.column_id = sc.column_id
OUTER  APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) sp
WHERE  s.user_created = 1 AND s.object_id = @p1
ORDER  BY s.object_id, s.name, sc.stats_column_id
-- major 16

SELECT s.name, s.has_filter, ISNULL(s.filter_definition, ''),
       s.no_recompute, s.is_incremental, s.auto_drop,
       sp.persisted_sample_percent, c.name, s.object_id
FROM   sys.stats s
JOIN   sys.stats_columns sc ON sc.object_id = s.object_id AND sc.stats_id = s.stats_id
JOIN   sys.columns c ON c.object_id = sc.object_id AND c.column_id = sc.column_id
OUTER  APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) sp
WHERE  s.user_created = 1 AND s.object_id = @p1
ORDER  BY s.object_id, s.name, sc.stats_column_id
-- major 17

SELECT s.name, s.has_filter, ISNULL(s.filter_definition, ''),
       s.no_recompute, s.is_incremental, s.auto_drop,
       sp.persisted_sample_percent, c.name, s.object_id
FROM   sys.stats s
JOIN   sys.stats_columns sc ON sc.object_id = s.object_id AND sc.stats_id = s.stats_id
JOIN   sys.columns c ON c.object_id = sc.object_id AND c.column_id = sc.column_id
OUTER  APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) sp
WHERE  s.user_created = 1 AND s.object_id = @p1
ORDER  BY s.object_id, s.name, sc.stats_column_id
