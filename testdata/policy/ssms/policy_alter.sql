
EXEC msdb.dbo.sp_syspolicy_update_target_set @target_set_id=97, @enabled=True
EXEC msdb.dbo.sp_syspolicy_update_target_set_level @target_set_id=97, @type_skeleton=N'Server/Database', @condition_name=N''


GO

EXEC msdb.dbo.sp_syspolicy_update_policy @policy_id=97, @execution_mode=0, @schedule_uid=N'00000000-0000-0000-0000-000000000000', @description=N'W1 throwaway policy changed'

GO


