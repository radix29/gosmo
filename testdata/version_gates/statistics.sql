-- major 13

SELECT s.name, s.stats_id,
       s.auto_created, s.user_created,
       s.has_filter, ISNULL(s.filter_definition, ''),
       sp.last_updated, sp.rows_sampled, sp.rows,
       sp.steps, sp.unfiltered_rows,
       s.no_recompute, s.is_incremental, sp.modification_counter,
       CAST(0 AS bit),
       CAST(NULL AS float)
FROM   sys.stats s
OUTER  APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) sp
WHERE  s.object_id = @p1
-- major 14

SELECT s.name, s.stats_id,
       s.auto_created, s.user_created,
       s.has_filter, ISNULL(s.filter_definition, ''),
       sp.last_updated, sp.rows_sampled, sp.rows,
       sp.steps, sp.unfiltered_rows,
       s.no_recompute, s.is_incremental, sp.modification_counter,
       CAST(0 AS bit),
       CAST(NULL AS float)
FROM   sys.stats s
OUTER  APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) sp
WHERE  s.object_id = @p1
-- major 15

SELECT s.name, s.stats_id,
       s.auto_created, s.user_created,
       s.has_filter, ISNULL(s.filter_definition, ''),
       sp.last_updated, sp.rows_sampled, sp.rows,
       sp.steps, sp.unfiltered_rows,
       s.no_recompute, s.is_incremental, sp.modification_counter,
       CAST(0 AS bit),
       sp.persisted_sample_percent
FROM   sys.stats s
OUTER  APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) sp
WHERE  s.object_id = @p1
-- major 16

SELECT s.name, s.stats_id,
       s.auto_created, s.user_created,
       s.has_filter, ISNULL(s.filter_definition, ''),
       sp.last_updated, sp.rows_sampled, sp.rows,
       sp.steps, sp.unfiltered_rows,
       s.no_recompute, s.is_incremental, sp.modification_counter,
       s.auto_drop,
       sp.persisted_sample_percent
FROM   sys.stats s
OUTER  APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) sp
WHERE  s.object_id = @p1
-- major 17

SELECT s.name, s.stats_id,
       s.auto_created, s.user_created,
       s.has_filter, ISNULL(s.filter_definition, ''),
       sp.last_updated, sp.rows_sampled, sp.rows,
       sp.steps, sp.unfiltered_rows,
       s.no_recompute, s.is_incremental, sp.modification_counter,
       s.auto_drop,
       sp.persisted_sample_percent
FROM   sys.stats s
OUTER  APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) sp
WHERE  s.object_id = @p1
