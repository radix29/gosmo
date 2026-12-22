<#
Prints testdata/policy/evaluations.json with Microsoft's policy library's answers
filled in: for each xml, what it evaluates to, or the type of the error, and the
two values compared. A case is added there with a name and xml only.

Needs Windows PowerShell 5.1 and the SQLPS module, which SQL Server's setup
installs, on a host whose default instance has a case-insensitive collation: the
expressions are evaluated against its master database, which gives the comparison
of strings its collation. It writes nothing there. jq undoes ConvertTo-Json's
escapes:

    powershell -NoProfile -ExecutionPolicy Bypass -File policy-evaluations.ps1 -In evaluations.json | jq .
#>
param([Parameter(Mandatory)][string]$In)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = New-Object Text.UTF8Encoding $false
[Threading.Thread]::CurrentThread.CurrentCulture = 'en-US'
$cases = [IO.File]::ReadAllText((Resolve-Path $In).ProviderPath) | ConvertFrom-Json

Push-Location
Import-Module SQLPS -DisableNameChecking -WarningAction SilentlyContinue
Pop-Location

$server = New-Object Microsoft.SqlServer.Management.Smo.Server '.'
$server.ConnectionContext.TrustServerCertificate = $true
$node = [Microsoft.SqlServer.Management.Dmf.ExpressionNode]
$any = [Reflection.BindingFlags]'Public,NonPublic,Static,Instance'
$read = $node.GetMethod('Deserialize', $any, $null, [Type[]]@([string]), $null)
$contextType = [Microsoft.SqlServer.Management.Facets.FacetEvaluationContext]
$context = $contextType.GetMethod('GetFacetEvaluationContext', [Type[]]@([string], [object])).Invoke($null,
    [object[]]@('IDatabaseOptions', $server.Databases['master'].PSObject.BaseObject))
$evaluate = $node.GetMethod('Evaluate', [Type[]]@($contextType))
$text = $node.GetMethod('ConvertToString', $any, $null, [Type[]]@([object]), $null)

# A list and a date have no text of their own that could be compared.
function Text-Of($n) {
    $v = $evaluate.Invoke($n, [object[]]@($context))
    if ($v -is [Array] -or $v -is [DateTime]) { return $null }
    $text.Invoke($null, [object[]]@(, $v))
}

ConvertTo-Json -Compress -InputObject @(foreach ($c in $cases) {
        $o = [ordered]@{ name = $c.name; xml = $c.xml }
        try {
            $e = $read.Invoke($null, @([string]$c.xml))
            $o.result = [bool]$evaluate.Invoke($e, [object[]]@($context))
            if ($e.OpType -notin 'AND', 'OR' -and $e.Left) {
                $o.actual = Text-Of $e.Left
                $o.expected = Text-Of $e.Right
            }
        }
        catch {
            $x = $_.Exception
            while ($x.InnerException) { $x = $x.InnerException }
            $o.error = $x.GetType().Name
        }
        $o
    })
