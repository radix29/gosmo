Declare @object_set_id int
EXEC msdb.dbo.sp_syspolicy_add_object_set @object_set_name=N'gossms_w1_pol_ObjectSet', @facet=N'IDatabaseOptions', @object_set_id=@object_set_id OUTPUT
Select @object_set_id

Declare @target_set_id int
EXEC msdb.dbo.sp_syspolicy_add_target_set @object_set_name=N'gossms_w1_pol_ObjectSet', @type_skeleton=N'Server/Database', @type=N'DATABASE', @enabled=True, @target_set_id=@target_set_id OUTPUT
Select @target_set_id

EXEC msdb.dbo.sp_syspolicy_add_target_set_level @target_set_id=@target_set_id, @type_skeleton=N'Server/Database', @level_name=N'Database', @condition_name=N'', @target_set_level_id=0


GO

Declare @policy_id int
EXEC msdb.dbo.sp_syspolicy_add_policy @name=N'gossms_w1_pol', @condition_name=N'gossms_w1_cond', @description=N'W1 throwaway policy', @help_text=N'Help text', @help_link=N'http://example.com/w1', @execution_mode=0, @policy_id=@policy_id OUTPUT, @object_set=N'gossms_w1_pol_ObjectSet'
Select @policy_id


GO


