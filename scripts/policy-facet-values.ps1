<#
Prints, as JSON, every property of the facets gosmo evaluates (policyEvalSources)
as Microsoft's policy library reads it from an instance, for every database,
login and the server itself: what TestLivePolicyFacetValues compares gosmo's
reads with. The test runs it over ssh.

Needs Windows PowerShell 5.1 and the SQLPS module, which SQL Server's setup
installs, and a Windows login that is sysadmin on the instance. It only reads.
#>
param([string]$Instance = '.')

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = New-Object Text.UTF8Encoding $false

Push-Location
Import-Module SQLPS -DisableNameChecking -WarningAction SilentlyContinue
Pop-Location

$server = New-Object Microsoft.SqlServer.Management.Smo.Server $Instance
$server.ConnectionContext.TrustServerCertificate = $true
$contextType = [Microsoft.SqlServer.Management.Facets.FacetEvaluationContext]
$contextOf = $contextType.GetMethod('GetFacetEvaluationContext', [Type[]]@([string], [object]))
$valueOf = $contextType.GetMethod('GetPropertyValue')
$facets = @{}
foreach ($f in [Microsoft.SqlServer.Management.Dmf.PolicyStore]::Facets) { $facets[$f.Name] = $f }
$invariant = [Globalization.CultureInfo]::InvariantCulture

function Dump($facet, $target, $label) {
    $context = $contextOf.Invoke($null, [object[]]@($facet, $target.PSObject.BaseObject))
    foreach ($p in $facets[$facet].FacetPropertyDescriptors.GetEnumerator()) {
        $r = [ordered]@{ facet = $facet; target = $label; prop = $p.Name; type = 'null'; value = '' }
        try {
            $v = $valueOf.Invoke($context, [object[]]@([string]$p.Name))
            if ($null -ne $v) {
                $r.type = $v.GetType().FullName
                $r.value = if ($v -is [DateTime]) { $v.ToString('yyyy-MM-ddTHH:mm:ss.fff') }
                elseif ($v -is [byte[]]) { [BitConverter]::ToString($v).Replace('-', '') }
                elseif ($v -is [Enum]) { [string][long]$v.value__ }
                elseif ($v -is [double]) { $v.ToString('R', $invariant) }
                else { [Convert]::ToString($v, $invariant) }
            }
        }
        catch {
            $e = $_.Exception
            while ($e.InnerException) { $e = $e.InnerException }
            $r.type = 'error'
            $r.value = $e.GetType().Name
        }
        [pscustomobject]$r
    }
}

$rows = @(
    foreach ($f in 'Server', 'IServerInformation', 'IServerSettings', 'IServerSecurityFacet', 'ISurfaceAreaFacet') { Dump $f $server '' }
    foreach ($d in $server.Databases) { foreach ($f in 'Database', 'IDatabaseOptions') { Dump $f $d $d.Name } }
    foreach ($l in $server.Logins) { foreach ($f in 'Login', 'ILoginOptions') { Dump $f $l $l.Name } }
)
ConvertTo-Json -Compress -InputObject $rows
