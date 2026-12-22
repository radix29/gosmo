<#
Prints testdata/policy/expressions.json with Microsoft's policy library's answers
filled in: for each xml, its text (ToString), the xml it writes back, and the
name condition it derives. A case is added there with a name and xml only.

Needs Windows PowerShell 5.1 and the SQLPS module, which SQL Server's setup
installs. It connects to nothing. jq undoes ConvertTo-Json's escapes:

    powershell -NoProfile -ExecutionPolicy Bypass -File policy-expressions.ps1 -In expressions.json | jq .
#>
param([Parameter(Mandatory)][string]$In)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = New-Object Text.UTF8Encoding $false
$cases = [IO.File]::ReadAllText((Resolve-Path $In).ProviderPath) | ConvertFrom-Json

Push-Location
Import-Module SQLPS -DisableNameChecking -WarningAction SilentlyContinue
Pop-Location

$node = [Microsoft.SqlServer.Management.Dmf.ExpressionNode]
$any = [Reflection.BindingFlags]'Public,NonPublic,Static,Instance'
$read = $node.GetMethod('Deserialize', $any, $null, [Type[]]@([string]), $null)
$write = $node.GetMethod('SerializeNode', $any)

ConvertTo-Json -Compress -InputObject @(foreach ($c in $cases) {
        $e = $read.Invoke($null, @([string]$c.xml))
        [ordered]@{
            name       = $c.name
            xml        = $c.xml
            text       = $e.ToString()
            written    = $write.Invoke($null, @($e))
            nameType   = [int]$node.GetProperty('NameConditionType', $any).GetValue($e, $null)
            objectName = [string]$node.GetProperty('ObjectName', $any).GetValue($e, $null)
        }
    })
