<#
Writes policy_facet_catalog.json.gz: what Microsoft's policy library knows about
each Policy-Based Management facet and the server does not store. gosmo embeds
it (policy_facet_catalog.go).

Needs Windows PowerShell 5.1 and the SQLPS module, which SQL Server's setup
installs. It only reflects over the library's types: it connects to nothing.

    powershell -NoProfile -ExecutionPolicy Bypass -File policy-facet-catalog.ps1 -Out policy_facet_catalog.json.gz

Everything is sorted, so the same library always writes the same JSON. Run it
against the newest SQL Server's library, then the tests in
policy_facet_catalog_test.go and TestLivePolicyFacetCatalog.
#>
param([Parameter(Mandatory)][string]$Out)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$Out = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Out)

# Display names and descriptions are localized.
[Threading.Thread]::CurrentThread.CurrentUICulture = 'en-US'
[Threading.Thread]::CurrentThread.CurrentCulture = 'en-US'

# Importing SQLPS moves the current location to its own drive.
Push-Location
Import-Module SQLPS -DisableNameChecking -WarningAction SilentlyContinue
Pop-Location

$dmf = 'Microsoft.SqlServer.Management.Dmf'
$library = [Microsoft.SqlServer.Management.Dmf.PolicyStore].Assembly

# The facets the server lists and the library has no entry for, with the
# server's execution_mode. They are catalogued by name only.
$serverOnly = [ordered]@{
    IServerProtocolSettingsFacet                  = 4
    ISurfaceAreaConfigurationForAnalysisServer    = 0
    ISurfaceAreaConfigurationForReportingServices = 0
    Processor                                     = 4
}

# Where the server's execution_mode is less than the library claims. It has no
# row in syspolicy_facet_events for these two, so an on-change policy on them
# would never fire.
$serverModes = @{
    IDataFilePerformanceFacet = 4
    ILogFilePerformanceFacet  = 4
}

# ClassifyType and SupportedOperators are internal, and overloaded by type.
$evaluation = $library.GetType("$dmf.EvaluationFactory", $true)
$anyStatic = [Reflection.BindingFlags]'Public,NonPublic,Static'
$classify = $evaluation.GetMethod('ClassifyType', $anyStatic, $null, [Type[]]@([Type]), $null)
$operators = $evaluation.GetMethod('SupportedOperators', $anyStatic, $null, [Type[]]@([Type]), $null)
$operatorNode = $library.GetType("$dmf.ExpressionNodeOperator", $true)

# Sort-Ordinal returns one array, not its elements: assign it before looping.
function Sort-Ordinal([object[]]$items, [scriptblock]$key) {
    $keys = [string[]]@($items | ForEach-Object $key)
    [Array]::Sort($keys, $items, [StringComparer]::Ordinal)
    , $items
}

function Describe-Type([Type]$type) {
    $d = [ordered]@{
        class = [string]$classify.Invoke($null, @(, $type))
        ops   = [string[]]@($operators.Invoke($null, @(, $type)) | ForEach-Object { $operatorNode::OperatorTypeToString($_) })
    }
    if ($type.IsEnum) {
        if ($type.IsDefined([FlagsAttribute], $false)) { $d.flags = $true }
        # Two members can share a value, so each is read by its own name.
        $d.values = [object[]]@([Enum]::GetNames($type) | ForEach-Object {
                [ordered]@{ name = $_; value = [long][Enum]::Parse($type, $_).value__ }
            })
    }
    $d
}

$store = New-Object "$dmf.PolicyStore" # never connected
$rootFacets = @([Microsoft.SqlServer.Management.Dmf.PolicyStore]::EnumRootFacets([Microsoft.SqlServer.Management.Smo.Server]) | ForEach-Object { $_.Name })
$types = @{}

$facets = foreach ($facet in [Microsoft.SqlServer.Management.Dmf.PolicyStore]::Facets) {
    # The collection is a dictionary, which PowerShell enumerates only when told.
    $properties = foreach ($p in $facet.FacetPropertyDescriptors.GetEnumerator()) {
        $types[$p.PropertyType.FullName] = $p.PropertyType
        [ordered]@{ name = $p.Name; display = $p.DisplayName.Trim(); desc = $p.Description.Trim(); type = $p.PropertyType.FullName }
    }

    # An unsaved object set on the facet has the target sets a policy would get.
    $set = New-Object "$dmf.ObjectSet" $store, 'catalog'
    $set.Facet = $facet.Name
    $targets = foreach ($t in @($set.TargetSets)) {
        [ordered]@{
            skeleton = $t.TargetTypeSkeleton
            type     = $t.TargetType
            object   = $t.Type.Name
            levels   = [object[]]@($t.GetLevelsSorted() | ForEach-Object {
                    [ordered]@{ skeleton = $_.TargetTypeSkeleton; name = $_.LevelName; object = $_.TargetType.Name }
                })
        }
    }

    $modes = [int]$facet.EvaluationMode
    if ($serverModes.ContainsKey($facet.Name)) { $modes = $serverModes[$facet.Name] }

    [ordered]@{
        name    = $facet.Name
        display = $facet.DisplayName
        desc    = $facet.Description.Trim()
        modes   = $modes
        root    = $rootFacets -contains $facet.Name
        targets = Sort-Ordinal @($targets) { $_.skeleton }
        props   = Sort-Ordinal @($properties) { $_.name }
    }
}
foreach ($name in $serverOnly.Keys) {
    if ($facets.name -contains $name) { throw "$name is in the library now: remove it from `$serverOnly" }
    $facets += [ordered]@{ name = $name; display = $name; desc = ''; modes = $serverOnly[$name]; root = $false; targets = [object[]]@(); props = [object[]]@() }
}

$typeMap = [ordered]@{}
$sortedTypes = Sort-Ordinal @($types.Values) { $_.FullName }
foreach ($type in $sortedTypes) { $typeMap[$type.FullName] = Describe-Type $type }

$json = [ordered]@{
    library = [Diagnostics.FileVersionInfo]::GetVersionInfo($library.Location).FileVersion
    types   = $typeMap
    facets  = Sort-Ordinal @($facets) { $_.name }
} | ConvertTo-Json -Depth 8 -Compress

$file = [IO.File]::Create($Out)
try {
    $gzip = New-Object IO.Compression.GZipStream $file, ([IO.Compression.CompressionLevel]::Optimal)
    $bytes = (New-Object Text.UTF8Encoding $false).GetBytes($json)
    $gzip.Write($bytes, 0, $bytes.Length)
    $gzip.Dispose()
}
finally { $file.Dispose() }
"$($facets.Count) facets, $(($facets | ForEach-Object { $_.props.Count } | Measure-Object -Sum).Sum) properties, $($types.Count) types"
