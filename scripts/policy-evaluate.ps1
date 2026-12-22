<#
Prints, as JSON, what Microsoft's policy library finds when it evaluates the
policies whose names start with a prefix: each target and whether it complies.
TestLivePolicyEvaluate runs it over ssh and compares gosmo's Policy.Evaluate.

Needs Windows PowerShell 5.1 and the SQLPS module, which SQL Server's setup
installs, and a Windows login that is sysadmin on the instance. The library
records what it finds in the policy history of the instance; deleting a policy
deletes its part.
#>
param([string]$Instance = '.', [Parameter(Mandatory)][string]$Prefix)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = New-Object Text.UTF8Encoding $false

Push-Location
Import-Module SQLPS -DisableNameChecking -WarningAction SilentlyContinue
Pop-Location

$sql = New-Object System.Data.SqlClient.SqlConnection "Server=$Instance;Integrated Security=true;TrustServerCertificate=true"
$connection = New-Object Microsoft.SqlServer.Management.Sdk.Sfc.SqlStoreConnection $sql
$store = New-Object Microsoft.SqlServer.Management.Dmf.PolicyStore $connection

function Innermost($e) {
    while ($e.InnerException) { $e = $e.InnerException }
    $e.GetType().Name + ': ' + $e.Message
}

ConvertTo-Json -Depth 5 -Compress -InputObject @(foreach ($p in $store.Policies) {
        if (-not $p.Name.StartsWith($Prefix)) { continue }
        $script:targets = New-Object Collections.ArrayList
        $script:failure = ''
        $p.add_TargetProcessed({
                param($sender, $e)
                $o = $e.TargetObject
                $parent = if ($o.Parent -is [Microsoft.SqlServer.Management.Smo.Database]) { $o.Parent.Name } else { '' }
                $why = if ($e.EvaluationException) { Innermost $e.EvaluationException } else { '' }
                [void]$script:targets.Add([ordered]@{ object = $o.GetType().Name; database = $parent; schema = [string]$o.Schema
                        name = [string]$o.Name; passed = [bool]$e.Result; error = $why })
            })
        $p.add_ConnectionProcessingFinished({
                param($sender, $e)
                if ($e.EvaluationException) { $script:failure = Innermost $e.EvaluationException }
            })
        try {
            [void]$p.Evaluate([Microsoft.SqlServer.Management.Dmf.AdHocPolicyEvaluationMode]::Check,
                [Microsoft.SqlServer.Management.Common.ISfcConnection[]]@($connection))
        }
        catch { $script:failure = Innermost $_.Exception }
        [ordered]@{ policy = $p.Name; failure = $script:failure; targets = [object[]]$script:targets.ToArray() }
    })
