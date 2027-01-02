# Windows x64. Requires PowerShell 5.1+ or PowerShell 7. No automatic elevation.
[CmdletBinding()]
param(
    [string]$Version,
    [string]$BaseUrl,
    [string]$Sha256,
    [switch]$VerifyOnly
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3.0

function Read-JmInstallerFile([uri]$Uri, [string]$File) {
    for ($i = 0; $i -le 6; $i++) {
        if ($Uri.Scheme -ne 'https' -or $Uri.UserInfo) { throw 'Expected an HTTPS download.' }
        if ($BaseUrl) {
            if ($Uri.Authority -ne ([uri]$BaseUrl).Authority) { throw 'External mirror redirect refused.' }
        } elseif (-not $Uri.IsDefaultPort -or $Uri.Host -notin @(
            'github.com', 'release-assets.githubusercontent.com', 'objects.githubusercontent.com',
            'github-releases.githubusercontent.com')) { throw 'Unexpected release host.' }
        if (-not $File -and $Uri.Host -eq 'github.com' -and $Uri.AbsolutePath -cmatch '^/wcpe/JianManager/releases/tag/v([0-9]+\.[0-9]+\.[0-9]+)$') {
            return $Matches[1]
        }
        $response = $client.GetAsync($Uri).GetAwaiter().GetResult()
        try {
            if ([int]$response.StatusCode -in @(301, 302, 303, 307, 308)) {
                $Uri = [uri]::new($Uri, $response.Headers.Location)
                continue
            }
            if (-not $File -or [int]$response.StatusCode -ne 200) { throw 'Cannot download the release.' }
            $stream = [IO.File]::Open($File,[IO.FileMode]::CreateNew,[IO.FileAccess]::Write)
            try { $response.Content.CopyToAsync($stream).GetAwaiter().GetResult() | Out-Null } finally { $stream.Dispose() }
            return
        } finally { $response.Dispose() }
    }
    throw 'Too many redirects.'
}

function Get-JmInstallerRecord([string[]]$Lines, [bool]$Internal) {
    $pattern = if ($Internal) { '^jianmanager-([0-9A-Za-z._+-]+)-windows-amd64\.exe$' } else { '^jmctl-full-windows-amd64\.exe$' }
    $records = @()
    foreach ($line in $Lines) {
        $parts = $line.Trim() -split '\s+'
        if ($parts.Length -lt 2) { continue }
        $name = $parts[1].TrimStart('*')
        if ($name -cnotmatch $pattern) { continue }
        if ($parts.Length -ne 2 -or $parts[0] -notmatch '^[a-f0-9]{64}$') { throw 'Invalid checksum.' }
        $records += [PSCustomObject]@{ Name=$name; Hash=$parts[0].ToLowerInvariant() }
    }
    if ($records.Count -ne 1) { throw 'Expected one Windows x64 installer in checksums.txt.' }
    return $records[0]
}

function Test-JmInstallerImage([string]$File, [string]$Digest) {
    if ((Get-FileHash -Algorithm SHA256 -LiteralPath $File).Hash -ine $Digest) { throw 'SHA-256 mismatch.' }
    $reader = [IO.BinaryReader]::new([IO.File]::OpenRead($File))
    try {
        if ($reader.ReadUInt16() -ne 0x5a4d) { throw 'Expected a Windows executable.' }
        $reader.BaseStream.Position = 60
        $reader.BaseStream.Position = $reader.ReadUInt32()
        if ($reader.ReadUInt32() -ne 0x4550 -or $reader.ReadUInt16() -ne 0x8664) { throw 'Expected a Windows x64 executable.' }
    } finally { $reader.Dispose() }
}

function Start-JmInstallation {
    $arch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    if ($env:OS -ne 'Windows_NT' -or $arch -ne 'AMD64') { throw 'Requires Windows x64.' }
    if ($Sha256 -and $Sha256 -notmatch '\A[0-9a-f]{64}\z') { throw 'Invalid SHA-256.' }
    if ($BaseUrl -and ($BaseUrl -notmatch '^https://[^\s@?#]+$')) { throw 'Use an HTTPS directory URL without credentials.' }
    if (-not $VerifyOnly) {
        $user = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
        if (-not $user.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
            throw 'Start PowerShell as administrator to register local services.'
        }
    }
    Add-Type -AssemblyName System.Net.Http
    $handler = [Net.Http.HttpClientHandler]::new()
    $handler.AllowAutoRedirect = $false
    $client = [Net.Http.HttpClient]::new($handler)
    $client.Timeout = [TimeSpan]::FromMinutes(10)
    $client.MaxResponseContentBufferSize = 512MB
    $work = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
    New-Item -ItemType Directory -Path $work | Out-Null
    try {
        $url = $BaseUrl.TrimEnd('/')
        $target = $Version.TrimStart('v')
        if (-not $url) {
            $url = 'https://github.com/wcpe/JianManager/releases'
            if (-not $target) { $target = Read-JmInstallerFile "$url/latest" '' }
            if ($target -cnotmatch '\A[0-9]+\.[0-9]+\.[0-9]+\z') { throw 'Expected vX.Y.Z.' }
            $url = "$url/download/v$target"
        }
        $sums = Join-Path $work 'checksums.txt'
        Read-JmInstallerFile "$url/checksums.txt" $sums
        $record = Get-JmInstallerRecord ([IO.File]::ReadAllLines($sums)) ([bool]$BaseUrl)
        if ($Sha256 -and $Sha256 -ine $record.Hash) { throw 'Expected digest differs from release.' }
        $file = Join-Path $work 'installer.exe'
        Read-JmInstallerFile "$url/$($record.Name)" $file
        Test-JmInstallerImage $file $record.Hash
        $kind = & $file --distribution-id
        if ($LASTEXITCODE -ne 0 -or $kind -cne 'jmctl-full') { throw 'Unexpected installer identity.' }
        $actual = & $file --version
        if ($LASTEXITCODE -ne 0 -or ($target -and $actual -cne $target) -or ($BaseUrl -and "jianmanager-$actual-windows-amd64.exe" -cne $record.Name)) { throw 'Unexpected version.' }
        $raw = & $file --contents --json
        if ($LASTEXITCODE -ne 0) { throw 'Invalid or unsupported release.' }
        $inventory = ($raw -join [Environment]::NewLine) | ConvertFrom-Json
        if ($inventory.os -ne 'windows' -or $inventory.arch -ne 'amd64' -or $inventory.artifacts.role -notcontains 'victoria-logs') { throw 'Incomplete Windows release.' }
        Write-Host "Verified JianManager $actual"
        if (-not $VerifyOnly) {
            & $file install --wizard
            if ($LASTEXITCODE -ne 0) { throw 'Installation did not finish. Check the preceding message.' }
        }
    } finally {
        $client.Dispose()
        Remove-Item -LiteralPath $work -Recurse -Force
    }
}

if ($MyInvocation.InvocationName -ne '.') { Start-JmInstallation }
