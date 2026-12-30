[CmdletBinding()]
param(
    [string]$Dist = "dist",
    [string]$Version = "dev",
    [ValidateSet("windows", "linux", "all", "manifest")]
    [string]$Os = "windows",
    [string]$Arch = "amd64"
)
$ErrorActionPreference = "Stop"
$distPath = (Resolve-Path -LiteralPath $Dist).ProviderPath
Push-Location -LiteralPath (Split-Path -Parent $PSScriptRoot)
try {
    go run ./scripts/jmctl-package -dist $distPath -version $Version -os $Os -arch $Arch
    if ($LASTEXITCODE -ne 0) { throw "jmctl package failed ($LASTEXITCODE)" }
} finally {
    Pop-Location
}
