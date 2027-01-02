# Exercise the same parser and image checks under both PowerShell editions.
param([string]$Image)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3.0
. (Join-Path $PSScriptRoot 'install-jm.ps1')

function Assert-JmRejected([scriptblock]$Operation) {
    $failed = $false
    try { & $Operation | Out-Null } catch { $failed = $true }
    if (-not $failed) { throw 'Unexpectedly accepted invalid input.' }
}
$sum = 'a' * 64
$release = "$sum  jmctl-full-windows-amd64.exe"
$local = "$sum  jianmanager-1.2.3-dev+g001.pack20270101010101-windows-amd64.exe"
$other = "$sum  jianmanager-1.2.3-dev+g001.pack20270101010101-linux-amd64"
if ((Get-JmInstallerRecord @($release, $other) $false).Hash -cne $sum) { throw 'Public installer mismatch.' }
if ((Get-JmInstallerRecord @($local, $other) $true).Hash -cne $sum) { throw 'Portable installer mismatch.' }
Assert-JmRejected { Get-JmInstallerRecord @($local, $local) $true }
Assert-JmRejected { Get-JmInstallerRecord @($local) $false }
Assert-JmRejected { Get-JmInstallerRecord @($other) $true }
Assert-JmRejected { Get-JmInstallerRecord @("$sum  ../jianmanager-1.0-windows-amd64.exe") $true }
Assert-JmRejected { Get-JmInstallerRecord @("bad  jmctl-full-windows-amd64.exe") $false }
if ($Image) {
    $digest = (Get-FileHash -Algorithm SHA256 -LiteralPath $Image).Hash
    Test-JmInstallerImage $Image $digest
    Assert-JmRejected { Test-JmInstallerImage $Image $sum }
}
Write-Host 'PASS installer filename, platform and duplicate checks'
