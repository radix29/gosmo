-- major 13

SELECT i.name, i.index_id, i.type_desc, i.is_unique, i.is_primary_key,
       i.is_unique_constraint, i.is_disabled, i.is_hypothetical, i.fill_factor,
       CASE WHEN i.has_filter = 1 AND i.filter_definition IS NULL THEN NULL ELSE ISNULL(i.filter_definition, '') END,
       i.is_padded, i.ignore_dup_key, i.allow_row_locks, i.allow_page_locks,
       CASE WHEN xi.xml_index_type IN (0, 1) THEN (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, CAST(0 AS bit) AS x
        FROM sys.internal_tables xit
        JOIN sys.indexes xii ON xii.object_id = xit.object_id AND xii.name = i.name
        JOIN sys.partitions pp ON pp.object_id = xii.object_id AND pp.index_id = xii.index_id
        WHERE xit.parent_id = i.object_id AND xit.parent_minor_id = ISNULL(xi.using_xml_index_id, i.index_id)
        ORDER BY pp.partition_number
        FOR JSON PATH)
        ELSE (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, CAST(0 AS bit) AS x
        FROM sys.partitions pp WHERE pp.object_id = i.object_id AND pp.index_id = i.index_id
        ORDER BY pp.partition_number
        FOR JSON PATH) END,
       ISNULL(ds.name, ''), CASE WHEN ds.type = 'PS' THEN 1 ELSE 0 END,
       ISNULL(fg.is_default, 0), ISNULL(pc.name, ''),
       ISNULL(st.no_recompute, CAST(0 AS bit)), ISNULL(st.is_incremental, CAST(0 AS bit)),
       CAST(0 AS bit),
       ISNULL(h.bucket_count, 0), ISNULL(i.compression_delay, 0),
       CAST(CASE WHEN xi.xml_index_type = 0 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type IN (1, 3) THEN ISNULL(pxi.name, '') ELSE '' END,
       CASE WHEN xi.xml_index_type = 1 THEN ISNULL(xi.secondary_type_desc, '') ELSE '' END,
       CAST(CASE WHEN xi.xml_index_type = 2 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type = 3 THEN ISNULL(sxp.name, '') ELSE '' END,
       ISNULL(sit.tessellation_scheme, ''),
       sit.bounding_box_xmin, sit.bounding_box_ymin, sit.bounding_box_xmax, sit.bounding_box_ymax,
       ISNULL(sit.level_1_grid_desc, ''), ISNULL(sit.level_2_grid_desc, ''),
       ISNULL(sit.level_3_grid_desc, ''), ISNULL(sit.level_4_grid_desc, ''),
       ISNULL(sit.cells_per_object, 0)
FROM   sys.indexes i
LEFT   JOIN sys.hash_indexes h ON h.object_id = i.object_id AND h.index_id = i.index_id
LEFT   JOIN sys.xml_indexes xi ON xi.object_id = i.object_id AND xi.index_id = i.index_id
LEFT   JOIN sys.xml_indexes pxi ON pxi.object_id = xi.object_id AND pxi.index_id = xi.using_xml_index_id
LEFT   JOIN sys.selective_xml_index_paths sxp ON sxp.object_id = xi.object_id
                AND sxp.index_id = xi.using_xml_index_id AND sxp.path_id = xi.path_id
LEFT   JOIN sys.spatial_index_tessellations sit ON sit.object_id = i.object_id AND sit.index_id = i.index_id
LEFT   JOIN sys.stats st ON st.object_id = i.object_id AND st.stats_id = i.index_id
LEFT   JOIN sys.data_spaces ds ON ds.data_space_id = i.data_space_id
LEFT   JOIN sys.filegroups fg ON fg.data_space_id = ds.data_space_id
OUTER  APPLY (SELECT TOP 1 c.name
              FROM   sys.index_columns pic
              JOIN   sys.columns c ON c.object_id = pic.object_id AND c.column_id = pic.column_id
              WHERE  pic.object_id = i.object_id AND pic.index_id = i.index_id
                AND  pic.partition_ordinal > 0
              ORDER  BY pic.partition_ordinal) pc
WHERE  i.object_id = @p1 AND i.type > 0
-- major 14

SELECT i.name, i.index_id, i.type_desc, i.is_unique, i.is_primary_key,
       i.is_unique_constraint, i.is_disabled, i.is_hypothetical, i.fill_factor,
       CASE WHEN i.has_filter = 1 AND i.filter_definition IS NULL THEN NULL ELSE ISNULL(i.filter_definition, '') END,
       i.is_padded, i.ignore_dup_key, i.allow_row_locks, i.allow_page_locks,
       CASE WHEN xi.xml_index_type IN (0, 1) THEN (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, CAST(0 AS bit) AS x
        FROM sys.internal_tables xit
        JOIN sys.indexes xii ON xii.object_id = xit.object_id AND xii.name = i.name
        JOIN sys.partitions pp ON pp.object_id = xii.object_id AND pp.index_id = xii.index_id
        WHERE xit.parent_id = i.object_id AND xit.parent_minor_id = ISNULL(xi.using_xml_index_id, i.index_id)
        ORDER BY pp.partition_number
        FOR JSON PATH)
        ELSE (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, CAST(0 AS bit) AS x
        FROM sys.partitions pp WHERE pp.object_id = i.object_id AND pp.index_id = i.index_id
        ORDER BY pp.partition_number
        FOR JSON PATH) END,
       ISNULL(ds.name, ''), CASE WHEN ds.type = 'PS' THEN 1 ELSE 0 END,
       ISNULL(fg.is_default, 0), ISNULL(pc.name, ''),
       ISNULL(st.no_recompute, CAST(0 AS bit)), ISNULL(st.is_incremental, CAST(0 AS bit)),
       CAST(0 AS bit),
       ISNULL(h.bucket_count, 0), ISNULL(i.compression_delay, 0),
       CAST(CASE WHEN xi.xml_index_type = 0 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type IN (1, 3) THEN ISNULL(pxi.name, '') ELSE '' END,
       CASE WHEN xi.xml_index_type = 1 THEN ISNULL(xi.secondary_type_desc, '') ELSE '' END,
       CAST(CASE WHEN xi.xml_index_type = 2 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type = 3 THEN ISNULL(sxp.name, '') ELSE '' END,
       ISNULL(sit.tessellation_scheme, ''),
       sit.bounding_box_xmin, sit.bounding_box_ymin, sit.bounding_box_xmax, sit.bounding_box_ymax,
       ISNULL(sit.level_1_grid_desc, ''), ISNULL(sit.level_2_grid_desc, ''),
       ISNULL(sit.level_3_grid_desc, ''), ISNULL(sit.level_4_grid_desc, ''),
       ISNULL(sit.cells_per_object, 0)
FROM   sys.indexes i
LEFT   JOIN sys.hash_indexes h ON h.object_id = i.object_id AND h.index_id = i.index_id
LEFT   JOIN sys.xml_indexes xi ON xi.object_id = i.object_id AND xi.index_id = i.index_id
LEFT   JOIN sys.xml_indexes pxi ON pxi.object_id = xi.object_id AND pxi.index_id = xi.using_xml_index_id
LEFT   JOIN sys.selective_xml_index_paths sxp ON sxp.object_id = xi.object_id
                AND sxp.index_id = xi.using_xml_index_id AND sxp.path_id = xi.path_id
LEFT   JOIN sys.spatial_index_tessellations sit ON sit.object_id = i.object_id AND sit.index_id = i.index_id
LEFT   JOIN sys.stats st ON st.object_id = i.object_id AND st.stats_id = i.index_id
LEFT   JOIN sys.data_spaces ds ON ds.data_space_id = i.data_space_id
LEFT   JOIN sys.filegroups fg ON fg.data_space_id = ds.data_space_id
OUTER  APPLY (SELECT TOP 1 c.name
              FROM   sys.index_columns pic
              JOIN   sys.columns c ON c.object_id = pic.object_id AND c.column_id = pic.column_id
              WHERE  pic.object_id = i.object_id AND pic.index_id = i.index_id
                AND  pic.partition_ordinal > 0
              ORDER  BY pic.partition_ordinal) pc
WHERE  i.object_id = @p1 AND i.type > 0
-- major 15

SELECT i.name, i.index_id, i.type_desc, i.is_unique, i.is_primary_key,
       i.is_unique_constraint, i.is_disabled, i.is_hypothetical, i.fill_factor,
       CASE WHEN i.has_filter = 1 AND i.filter_definition IS NULL THEN NULL ELSE ISNULL(i.filter_definition, '') END,
       i.is_padded, i.ignore_dup_key, i.allow_row_locks, i.allow_page_locks,
       CASE WHEN xi.xml_index_type IN (0, 1) THEN (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, CAST(0 AS bit) AS x
        FROM sys.internal_tables xit
        JOIN sys.indexes xii ON xii.object_id = xit.object_id AND xii.name = i.name
        JOIN sys.partitions pp ON pp.object_id = xii.object_id AND pp.index_id = xii.index_id
        WHERE xit.parent_id = i.object_id AND xit.parent_minor_id = ISNULL(xi.using_xml_index_id, i.index_id)
        ORDER BY pp.partition_number
        FOR JSON PATH)
        ELSE (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, CAST(0 AS bit) AS x
        FROM sys.partitions pp WHERE pp.object_id = i.object_id AND pp.index_id = i.index_id
        ORDER BY pp.partition_number
        FOR JSON PATH) END,
       ISNULL(ds.name, ''), CASE WHEN ds.type = 'PS' THEN 1 ELSE 0 END,
       ISNULL(fg.is_default, 0), ISNULL(pc.name, ''),
       ISNULL(st.no_recompute, CAST(0 AS bit)), ISNULL(st.is_incremental, CAST(0 AS bit)),
       i.optimize_for_sequential_key,
       ISNULL(h.bucket_count, 0), ISNULL(i.compression_delay, 0),
       CAST(CASE WHEN xi.xml_index_type = 0 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type IN (1, 3) THEN ISNULL(pxi.name, '') ELSE '' END,
       CASE WHEN xi.xml_index_type = 1 THEN ISNULL(xi.secondary_type_desc, '') ELSE '' END,
       CAST(CASE WHEN xi.xml_index_type = 2 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type = 3 THEN ISNULL(sxp.name, '') ELSE '' END,
       ISNULL(sit.tessellation_scheme, ''),
       sit.bounding_box_xmin, sit.bounding_box_ymin, sit.bounding_box_xmax, sit.bounding_box_ymax,
       ISNULL(sit.level_1_grid_desc, ''), ISNULL(sit.level_2_grid_desc, ''),
       ISNULL(sit.level_3_grid_desc, ''), ISNULL(sit.level_4_grid_desc, ''),
       ISNULL(sit.cells_per_object, 0)
FROM   sys.indexes i
LEFT   JOIN sys.hash_indexes h ON h.object_id = i.object_id AND h.index_id = i.index_id
LEFT   JOIN sys.xml_indexes xi ON xi.object_id = i.object_id AND xi.index_id = i.index_id
LEFT   JOIN sys.xml_indexes pxi ON pxi.object_id = xi.object_id AND pxi.index_id = xi.using_xml_index_id
LEFT   JOIN sys.selective_xml_index_paths sxp ON sxp.object_id = xi.object_id
                AND sxp.index_id = xi.using_xml_index_id AND sxp.path_id = xi.path_id
LEFT   JOIN sys.spatial_index_tessellations sit ON sit.object_id = i.object_id AND sit.index_id = i.index_id
LEFT   JOIN sys.stats st ON st.object_id = i.object_id AND st.stats_id = i.index_id
LEFT   JOIN sys.data_spaces ds ON ds.data_space_id = i.data_space_id
LEFT   JOIN sys.filegroups fg ON fg.data_space_id = ds.data_space_id
OUTER  APPLY (SELECT TOP 1 c.name
              FROM   sys.index_columns pic
              JOIN   sys.columns c ON c.object_id = pic.object_id AND c.column_id = pic.column_id
              WHERE  pic.object_id = i.object_id AND pic.index_id = i.index_id
                AND  pic.partition_ordinal > 0
              ORDER  BY pic.partition_ordinal) pc
WHERE  i.object_id = @p1 AND i.type > 0
-- major 16

SELECT i.name, i.index_id, i.type_desc, i.is_unique, i.is_primary_key,
       i.is_unique_constraint, i.is_disabled, i.is_hypothetical, i.fill_factor,
       CASE WHEN i.has_filter = 1 AND i.filter_definition IS NULL THEN NULL ELSE ISNULL(i.filter_definition, '') END,
       i.is_padded, i.ignore_dup_key, i.allow_row_locks, i.allow_page_locks,
       CASE WHEN xi.xml_index_type IN (0, 1) THEN (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, pp.xml_compression AS x
        FROM sys.internal_tables xit
        JOIN sys.indexes xii ON xii.object_id = xit.object_id AND xii.name = i.name
        JOIN sys.partitions pp ON pp.object_id = xii.object_id AND pp.index_id = xii.index_id
        WHERE xit.parent_id = i.object_id AND xit.parent_minor_id = ISNULL(xi.using_xml_index_id, i.index_id)
        ORDER BY pp.partition_number
        FOR JSON PATH)
        ELSE (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, pp.xml_compression AS x
        FROM sys.partitions pp WHERE pp.object_id = i.object_id AND pp.index_id = i.index_id
        ORDER BY pp.partition_number
        FOR JSON PATH) END,
       ISNULL(ds.name, ''), CASE WHEN ds.type = 'PS' THEN 1 ELSE 0 END,
       ISNULL(fg.is_default, 0), ISNULL(pc.name, ''),
       ISNULL(st.no_recompute, CAST(0 AS bit)), ISNULL(st.is_incremental, CAST(0 AS bit)),
       i.optimize_for_sequential_key,
       ISNULL(h.bucket_count, 0), ISNULL(i.compression_delay, 0),
       CAST(CASE WHEN xi.xml_index_type = 0 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type IN (1, 3) THEN ISNULL(pxi.name, '') ELSE '' END,
       CASE WHEN xi.xml_index_type = 1 THEN ISNULL(xi.secondary_type_desc, '') ELSE '' END,
       CAST(CASE WHEN xi.xml_index_type = 2 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type = 3 THEN ISNULL(sxp.name, '') ELSE '' END,
       ISNULL(sit.tessellation_scheme, ''),
       sit.bounding_box_xmin, sit.bounding_box_ymin, sit.bounding_box_xmax, sit.bounding_box_ymax,
       ISNULL(sit.level_1_grid_desc, ''), ISNULL(sit.level_2_grid_desc, ''),
       ISNULL(sit.level_3_grid_desc, ''), ISNULL(sit.level_4_grid_desc, ''),
       ISNULL(sit.cells_per_object, 0)
FROM   sys.indexes i
LEFT   JOIN sys.hash_indexes h ON h.object_id = i.object_id AND h.index_id = i.index_id
LEFT   JOIN sys.xml_indexes xi ON xi.object_id = i.object_id AND xi.index_id = i.index_id
LEFT   JOIN sys.xml_indexes pxi ON pxi.object_id = xi.object_id AND pxi.index_id = xi.using_xml_index_id
LEFT   JOIN sys.selective_xml_index_paths sxp ON sxp.object_id = xi.object_id
                AND sxp.index_id = xi.using_xml_index_id AND sxp.path_id = xi.path_id
LEFT   JOIN sys.spatial_index_tessellations sit ON sit.object_id = i.object_id AND sit.index_id = i.index_id
LEFT   JOIN sys.stats st ON st.object_id = i.object_id AND st.stats_id = i.index_id
LEFT   JOIN sys.data_spaces ds ON ds.data_space_id = i.data_space_id
LEFT   JOIN sys.filegroups fg ON fg.data_space_id = ds.data_space_id
OUTER  APPLY (SELECT TOP 1 c.name
              FROM   sys.index_columns pic
              JOIN   sys.columns c ON c.object_id = pic.object_id AND c.column_id = pic.column_id
              WHERE  pic.object_id = i.object_id AND pic.index_id = i.index_id
                AND  pic.partition_ordinal > 0
              ORDER  BY pic.partition_ordinal) pc
WHERE  i.object_id = @p1 AND i.type > 0
-- major 17

SELECT i.name, i.index_id, i.type_desc, i.is_unique, i.is_primary_key,
       i.is_unique_constraint, i.is_disabled, i.is_hypothetical, i.fill_factor,
       CASE WHEN i.has_filter = 1 AND i.filter_definition IS NULL THEN NULL ELSE ISNULL(i.filter_definition, '') END,
       i.is_padded, i.ignore_dup_key, i.allow_row_locks, i.allow_page_locks,
       CASE WHEN xi.xml_index_type IN (0, 1) THEN (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, pp.xml_compression AS x
        FROM sys.internal_tables xit
        JOIN sys.indexes xii ON xii.object_id = xit.object_id AND xii.name = i.name
        JOIN sys.partitions pp ON pp.object_id = xii.object_id AND pp.index_id = xii.index_id
        WHERE xit.parent_id = i.object_id AND xit.parent_minor_id = ISNULL(xi.using_xml_index_id, i.index_id)
        ORDER BY pp.partition_number
        FOR JSON PATH)
        ELSE (SELECT pp.partition_number AS n, pp.data_compression_desc AS c, pp.xml_compression AS x
        FROM sys.partitions pp WHERE pp.object_id = i.object_id AND pp.index_id = i.index_id
        ORDER BY pp.partition_number
        FOR JSON PATH) END,
       ISNULL(ds.name, ''), CASE WHEN ds.type = 'PS' THEN 1 ELSE 0 END,
       ISNULL(fg.is_default, 0), ISNULL(pc.name, ''),
       ISNULL(st.no_recompute, CAST(0 AS bit)), ISNULL(st.is_incremental, CAST(0 AS bit)),
       i.optimize_for_sequential_key,
       ISNULL(h.bucket_count, 0), ISNULL(i.compression_delay, 0),
       CAST(CASE WHEN xi.xml_index_type = 0 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type IN (1, 3) THEN ISNULL(pxi.name, '') ELSE '' END,
       CASE WHEN xi.xml_index_type = 1 THEN ISNULL(xi.secondary_type_desc, '') ELSE '' END,
       CAST(CASE WHEN xi.xml_index_type = 2 THEN 1 ELSE 0 END AS bit),
       CASE WHEN xi.xml_index_type = 3 THEN ISNULL(sxp.name, '') ELSE '' END,
       ISNULL(sit.tessellation_scheme, ''),
       sit.bounding_box_xmin, sit.bounding_box_ymin, sit.bounding_box_xmax, sit.bounding_box_ymax,
       ISNULL(sit.level_1_grid_desc, ''), ISNULL(sit.level_2_grid_desc, ''),
       ISNULL(sit.level_3_grid_desc, ''), ISNULL(sit.level_4_grid_desc, ''),
       ISNULL(sit.cells_per_object, 0)
FROM   sys.indexes i
LEFT   JOIN sys.hash_indexes h ON h.object_id = i.object_id AND h.index_id = i.index_id
LEFT   JOIN sys.xml_indexes xi ON xi.object_id = i.object_id AND xi.index_id = i.index_id
LEFT   JOIN sys.xml_indexes pxi ON pxi.object_id = xi.object_id AND pxi.index_id = xi.using_xml_index_id
LEFT   JOIN sys.selective_xml_index_paths sxp ON sxp.object_id = xi.object_id
                AND sxp.index_id = xi.using_xml_index_id AND sxp.path_id = xi.path_id
LEFT   JOIN sys.spatial_index_tessellations sit ON sit.object_id = i.object_id AND sit.index_id = i.index_id
LEFT   JOIN sys.stats st ON st.object_id = i.object_id AND st.stats_id = i.index_id
LEFT   JOIN sys.data_spaces ds ON ds.data_space_id = i.data_space_id
LEFT   JOIN sys.filegroups fg ON fg.data_space_id = ds.data_space_id
OUTER  APPLY (SELECT TOP 1 c.name
              FROM   sys.index_columns pic
              JOIN   sys.columns c ON c.object_id = pic.object_id AND c.column_id = pic.column_id
              WHERE  pic.object_id = i.object_id AND pic.index_id = i.index_id
                AND  pic.partition_ordinal > 0
              ORDER  BY pic.partition_ordinal) pc
WHERE  i.object_id = @p1 AND i.type > 0
