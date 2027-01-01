# Windows x64, PowerShell 5.1+ or PowerShell 7. This installs standalone CLIs only.
# .\install-cli.ps1 -Tool both
# .\install-cli.ps1 -Tool jmctl -Source .\dist -Version v1.2.3 -NoPath
[CmdletBinding()]
param(
    [ValidateSet('jm', 'jmctl', 'both')][string]$Tool = 'jm',
    [ValidateNotNullOrEmpty()][string]$Version,
    [ValidateNotNullOrEmpty()][string]$InstallDir,
    [ValidateNotNullOrEmpty()][string]$Source,
    [switch]$NoPath
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3.0

function Get-JmCliVersion([string]$Value) {
    if ($Value -cnotmatch '\Av?(?:0|[1-9][0-9]{0,8})(?:\.(?:0|[1-9][0-9]{0,8})){2}\z') {
        throw 'Expected a stable version such as v1.2.3.'
    }
    return $Value.TrimStart('v')
}

function Assert-JmCliDirectory([string]$Directory) {
    if ($Directory -notmatch '^[A-Za-z]:\\' -or $Directory.Substring(2) -match '[:;\x00-\x1f%]') {
        throw 'Use a local installation path without PATH delimiters, stream names or variable expansions.'
    }
    if ($Directory -match '^[A-Za-z]:\\?$') {
        throw 'Use a child directory instead of a drive root.'
    }
    for ($dir = [IO.DirectoryInfo]::new($Directory); $null -ne $dir; $dir = $dir.Parent) {
        if ($dir.Name -eq 'node_modules') { throw 'Use the package manager to update npm installations.' }
        if ($dir.Exists -and ($dir.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw 'The installation path cannot contain reparse points.'
        }
        if (Test-Path -LiteralPath (Join-Path $dir.FullName 'install.json')) {
            throw 'This is a managed deployment. Use jmctl upgrade there, or choose a separate CLI directory.'
        }
    }
}

function Get-JmCliDigest([string]$File) {
    $info = Get-Item -LiteralPath $File -Force
    if ($info.PSIsContainer -or ($info.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Expected a regular file, not a directory or link.'
    }
    $stream = [IO.File]::OpenRead($File)
    $sha = [Security.Cryptography.SHA256]::Create()
    try { return [BitConverter]::ToString($sha.ComputeHash($stream)).Replace('-', '').ToLowerInvariant() }
    finally { $stream.Dispose(); $sha.Dispose() }
}

# Never follow an HTTP downgrade. Resolve latest once, then use the same tag
# for checksums.txt and every selected executable.
function Receive-JmCliRelease($Client, [uri]$Uri, [string]$File) {
    for ($redirect = 0; $redirect -le 6; $redirect++) {
        if ($Uri.Scheme -ne 'https' -or -not $Uri.IsDefaultPort -or $Uri.UserInfo -or
            $Uri.Host -notin @('github.com', 'release-assets.githubusercontent.com',
                              'objects.githubusercontent.com', 'github-releases.githubusercontent.com')) {
            throw 'Unexpected release download origin.'
        }
        if (-not $File -and $Uri.Host -eq 'github.com' -and
            $Uri.AbsolutePath -match '^/wcpe/JianManager/releases/tag/([^/]+)$') {
            return Get-JmCliVersion $Matches[1]
        }
        $response = $Client.GetAsync($Uri).GetAwaiter().GetResult()
        try {
            if ([int]$response.StatusCode -in @(301, 302, 303, 307, 308)) {
                $Uri = [uri]::new($Uri, $response.Headers.Location)
                continue
            }
            if (-not $File -or [int]$response.StatusCode -ne 200) {
                throw "Cannot resolve or fetch the release (HTTP $([int]$response.StatusCode))."
            }
            [IO.File]::WriteAllBytes($File, $response.Content.ReadAsByteArrayAsync().GetAwaiter().GetResult())
            return
        } finally {
            $response.Dispose()
        }
    }
    throw 'Too many release redirects.'
}

function Get-JmCliArtifact([string]$Name, [string]$File) {
    if ($Source) {
        $local = Join-Path $Source $Name
        # Keep media attributes off our writable, temporary copy.
        $inputFile = [IO.File]::OpenRead($local)
        try {
            if ($inputFile.Length -gt 128MB) { throw 'Unexpected release file size.' }
            $output = [IO.File]::Open($File, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write)
            try { $inputFile.CopyTo($output) } finally { $output.Dispose() }
        } finally { $inputFile.Dispose() }
    } else {
        Receive-JmCliRelease $client "$releaseBase/download/v$Version/$Name" $File
    }
}

function Invoke-JmCliProbe([string]$File, [string]$Argument) {
    $start = [Diagnostics.ProcessStartInfo]::new()
    $start.FileName = $File
    $start.Arguments = $Argument
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $start.StandardOutputEncoding = $start.StandardErrorEncoding = [Text.Encoding]::UTF8
    $process = [Diagnostics.Process]::Start($start)
    try {
        $out = $process.StandardOutput.ReadToEndAsync()
        $err = $process.StandardError.ReadToEndAsync()
        if (-not $process.WaitForExit(15000)) {
            $process.Kill()
            throw 'CLI probe timed out.'
        }
        return @{ ExitCode = $process.ExitCode; Output = $out.Result; ErrorText = $err.Result }
    } finally { $process.Dispose() }
}

function Test-JmCliProgram([string]$File, [string]$Expected, [string]$Name) {
    $reader = [IO.BinaryReader]::new([IO.File]::OpenRead($File))
    try {
        if ($reader.ReadUInt16() -ne 0x5a4d) { throw 'Invalid executable format.' }
        $reader.BaseStream.Position = 0x3c
        $reader.BaseStream.Position = $reader.ReadUInt32()
        if ($reader.ReadUInt32() -ne 0x4550 -or $reader.ReadUInt16() -ne 0x8664) {
            throw 'Expected a Windows x64 executable.'
        }
    } finally {
        $reader.Dispose()
    }
    $versionInfo = Invoke-JmCliProbe $File '--version'
    if ($versionInfo.ExitCode -ne 0 -or $versionInfo.Output -cnotmatch ('\A' + [regex]::Escape($Expected) + '\r?\n?\z')) {
        throw 'Executable version differs from the selected release.'
    }
    $identity = Invoke-JmCliProbe $File '--distribution-id'
    if ($identity.ExitCode -eq 0) {
        if ($identity.Output -cmatch ('\A' + $Name + '\r?\n?\z')) { return }
    } elseif ([version]$Expected -le [version]'0.26.0') {
        # Older published tools have no identity flag. Their command help
        # identifies them independently of the filename in the archive.
        $help = Invoke-JmCliProbe $File '--help'
        $text = $help.Output + $help.ErrorText
        if ($help.ExitCode -eq 0) {
            if ($Name -eq 'jm' -and $text -cmatch '(?m)^jm \u2014 JianManager \u547d\u4ee4\u884c\u5ba2\u6237\u7aef' -and
                $text.Contains('jm auth login|status|logout')) { return }
            if ($Name -eq 'jmctl' -and $text -cmatch '(?m)^jmctl \u2014 JianManager \u7d27\u6025\u63a7\u5236\u53f0' -and
                $text.Contains('jmctl emergency')) { return }
        }
    }
    throw "Unexpected distribution identity for $Name."
}

function Add-JmCliPathEntry([string]$Current, [string]$Directory, [bool]$Expand) {
    foreach ($part in $Current.Split(';')) {
        $entry = $part.Trim().Trim('"')
        if ($Expand) { $entry = [Environment]::ExpandEnvironmentVariables($entry) }
        if ($entry -match '^[a-z]:[\\/]') {
            try { $entry = [IO.Path]::GetFullPath($entry) } catch { continue }
            if ($entry.TrimEnd('\') -eq $Directory.TrimEnd('\')) { return $Current }
        }
    }
    if (-not $Current) { return $Directory }
    return "$Directory;$Current"
}

function Write-JmCliPathValue([Microsoft.Win32.RegistryKey]$Key, [string]$Directory) {
    $options = [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames
    $current = $Key.GetValue('Path', $null, $options)
    $kind = [Microsoft.Win32.RegistryValueKind]::String
    if ($null -ne $current) {
        $kind = $Key.GetValueKind('Path')
        if ($kind -notin @('String', 'ExpandString')) { throw 'Unexpected user PATH type.' }
    }
    $next = Add-JmCliPathEntry $current $Directory ($kind -eq 'ExpandString')
    if ($current -ceq $next) { return }
    if ($next.Length -ge 32767) { throw 'User PATH would exceed the Windows limit.' }
    if ($current -cne $Key.GetValue('Path', $null, $options)) { throw 'User PATH changed concurrently.' }
    $Key.SetValue('Path', $next, $kind)
}

function Enter-JmCliPathLock {
    # jmctl uses os.Mkdir on this exact LOCALAPPDATA path, not roaming APPDATA.
    if ($env:LOCALAPPDATA -notmatch '^(?:[a-z]:[\\/]|\\\\[^\\]+\\[^\\]+)') {
        throw 'LOCALAPPDATA must be an absolute path.'
    }
    $root = [IO.Path]::Combine($env:LOCALAPPDATA, 'JianManager')
    [void][IO.Directory]::CreateDirectory($root)
    $lock = [IO.Path]::Combine($root, '.jianmanager.path.lock')
    # Directory.Move never replaces an existing destination on Windows.
    $scratch = [IO.Path]::Combine($root, '.jm-path-' + [Guid]::NewGuid().ToString('N'))
    [void][IO.Directory]::CreateDirectory($scratch)
    try {
        [IO.Directory]::Move($scratch, $lock)
    } catch {
        [IO.Directory]::Delete($scratch)
        if ([IO.Directory]::Exists($lock)) {
            throw 'User PATH is locked by another JianManager operation. Retry later.'
        }
        throw
    }
    return $lock
}

function Set-JmCliUserPath([string]$SubKey, [string]$Directory) {
    $pathLock = Enter-JmCliPathLock
    try {
        $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($SubKey)
        try { Write-JmCliPathValue $key $Directory } finally { $key.Dispose() }
    } finally {
        [IO.Directory]::Delete($pathLock)
    }
}

function Send-JmCliEnvironmentChange {
    try {
        if (-not ('JianManager.CliEnvironment' -as [type])) {
            Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
namespace JianManager {
    public static class CliEnvironment {
        [DllImport("user32.dll", CharSet = CharSet.Unicode)]
        public static extern IntPtr SendMessageTimeout(IntPtr window, uint message,
            UIntPtr parameter, string area, uint flags, uint timeout, out UIntPtr result);
    }
}
'@
        }
        $result = [UIntPtr]::Zero
        $sent = [JianManager.CliEnvironment]::SendMessageTimeout(
            [IntPtr]65535, 0x001A, [UIntPtr]::Zero, 'Environment', 3, 1000, [ref]$result)
        if ($sent -eq [IntPtr]::Zero) { throw 'Notification not delivered.' }
    } catch {
        Write-Warning 'User PATH was saved. Sign out and back in to refresh other sessions.'
    }
}

function Install-JmCliFile([string]$Staged, [string]$Target, [string]$PriorHash, [string]$Expected) {
    $backup = "$Staged.original"
    if ((Get-JmCliDigest $Staged) -cne $Expected) { throw 'Staged file changed during installation.' }
    if ($PriorHash) {
        if ((Get-JmCliDigest $Target) -cne $PriorHash) { throw 'Local file changed during installation.' }
        try {
            [IO.File]::Replace($Staged, $Target, $backup)
        } catch {
            # ReplaceFileW can move the old target to the backup and still fail.
            # Register every observable backup before propagating the exception,
            # so the outer rollback keeps the lock directory when state is unclear.
            if ([IO.File]::Exists($backup)) {
                $published.Add(@{ Path = $Target; Backup = $backup; Hash = $Expected })
                $script:retain = $true
            }
            throw
        }
    } else {
        [IO.File]::Move($Staged, $Target)
    }
    $published.Add(@{ Path = $Target; Backup = $backup; Hash = $Expected })
    if ((Get-JmCliDigest $Target) -cne $Expected) { throw 'Installed file changed unexpectedly.' }
}

# Never recursively delete a lock directory. Keep unrecognized content for inspection.
function Remove-JmCliStage([string]$Stage, [string]$Directory) {
    Assert-JmCliDirectory $Directory
    $info = Get-Item -LiteralPath $Stage -Force
    if (-not $info.PSIsContainer -or ($info.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
        $info.Parent.FullName.TrimEnd('\') -ne [IO.DirectoryInfo]::new($Directory).FullName.TrimEnd('\') -or
        $info.Name -cnotin @('.jm.install.lock', '.jmctl.install.lock')) {
        throw 'Unexpected installation lock. Inspect the directory before retrying.'
    }
    $files = @(Get-ChildItem -LiteralPath $Stage -Force)
    foreach ($file in $files) {
        if ($file.PSIsContainer -or ($file.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
            $file.Name -cnotmatch '^(checksums\.txt|(?:receipt|jm(?:ctl)?-windows-amd64\.exe)(?:\.original(?:\.rejected)?)?)$') {
            throw 'Unexpected files in the installation lock. Check pending updates before retrying.'
        }
    }
    foreach ($file in $files) { [IO.File]::Delete($file.FullName) }
    [IO.Directory]::Delete($Stage)
}

if ($env:OS -ne 'Windows_NT') { throw 'Use install-cli.sh on Linux or macOS.' }
$arch = $env:PROCESSOR_ARCHITEW6432
if (-not $arch) { $arch = $env:PROCESSOR_ARCHITECTURE }
if ($arch -ne 'AMD64') { throw 'The Windows CLI release requires AMD64.' }
if ($Source -and -not $Version) { throw 'Local releases require -Source and -Version.' }
if ($Version) { $Version = Get-JmCliVersion $Version }
if (-not $InstallDir) { $InstallDir = Join-Path $env:LOCALAPPDATA 'Programs\JianManager\bin' }
$InstallDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($InstallDir)
if ($Source) {
    $Source = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Source)
    if ($Source -notmatch '^[A-Za-z]:\\' -or -not [IO.Directory]::Exists($Source)) {
        throw 'A local release directory is required.'
    }
}
Assert-JmCliDirectory $InstallDir
[void][IO.Directory]::CreateDirectory($InstallDir)
Assert-JmCliDirectory $InstallDir

$tools = if ($Tool -eq 'both') { @('jm', 'jmctl') } else { @($Tool.ToLowerInvariant()) }
$releaseBase = 'https://github.com/wcpe/JianManager/releases'
$locks = [Collections.Generic.List[string]]::new()
$published = [Collections.Generic.List[object]]::new()
$updates = @()
$client = $null
$oldTls = [Net.ServicePointManager]::SecurityProtocol
$retain = $false
try {
    # Atomic directory rename also respects locks held by self-update.
    foreach ($name in $tools) {
        $lock = Join-Path $InstallDir ".$name.install.lock"
        $scratch = Join-Path $InstallDir ('.jm-stage-' + [Guid]::NewGuid().ToString('N'))
        [void][IO.Directory]::CreateDirectory($scratch)
        try { [IO.Directory]::Move($scratch, $lock) } catch {
            [IO.Directory]::Delete($scratch)
            throw "Cannot acquire $name install lock. Check pending updates and backups before retrying."
        }
        $locks.Add($lock)
    }
    if (-not $Source) {
        Add-Type -AssemblyName System.Net.Http
        if ($PSVersionTable.PSVersion.Major -le 5) {
            [Net.ServicePointManager]::SecurityProtocol = $oldTls -bor [Net.SecurityProtocolType]::Tls12
        }
        $handler = [Net.Http.HttpClientHandler]::new()
        $handler.AllowAutoRedirect = $false
        $client = [Net.Http.HttpClient]::new($handler)
        $client.DefaultRequestHeaders.UserAgent.ParseAdd('JianManager-CLI-Installer/1')
        $client.MaxResponseContentBufferSize = 128MB
        if (-not $Version) { $Version = Receive-JmCliRelease $client "$releaseBase/latest" '' }
    }
    $sums = Join-Path $locks[0] 'checksums.txt'
    Get-JmCliArtifact 'checksums.txt' $sums
    if ((Get-Item -LiteralPath $sums).Length -gt 4MB) { throw 'Checksum list too large.' }
    $lines = [IO.File]::ReadAllLines($sums)
    foreach ($name in $tools) {
        $asset = "$name-windows-amd64.exe"
        $pattern = '^([a-fA-F0-9]{64}) [ *]' + [regex]::Escape($asset) + '$'
        $entries = @($lines -cmatch $pattern)
        if ($entries.Count -ne 1) { throw "Missing or duplicate checksum for $asset." }
        $hash = $entries[0].Substring(0,64).ToLowerInvariant()
        $target = Join-Path $InstallDir "$name.exe"
        $receipt = Join-Path $InstallDir ".$name.install"
        foreach ($shim in @("$name.ps1", "$name.cmd", "$name.bat", $name)) {
            if (Test-Path -LiteralPath (Join-Path $InstallDir $shim)) {
                throw "An existing $shim package-manager shim conflicts with the standalone $name. Choose a separate installation directory."
            }
        }
        if ((Test-Path -LiteralPath "$receipt.next") -or (Test-Path -LiteralPath "$receipt.previous")) {
            throw "Unfinished $name self-update. Preserve the recovery files before retrying."
        }
        $old = $oldRecord = ''
        if (Test-Path -LiteralPath $receipt) {
            if ((Get-Item -LiteralPath $receipt -Force).Length -gt 128) { throw 'Invalid receipt size.' }
            $oldRecord = Get-JmCliDigest $receipt
            $line = [Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($receipt))
            if ($line -cnotmatch '\A([0-9.]+) ([a-f0-9]{64})\n\z') { throw "Invalid $name installation receipt." }
            $old = $Matches[2]
            $installed = Get-JmCliVersion $Matches[1]
            if ((Get-JmCliDigest $target) -cne $old) { throw "Unrecognized local $name executable." }
            if ([version]$Version -lt [version]$installed) { throw "Refusing to downgrade $name." }
            if ($installed -ceq $Version) {
                if ($hash -cne $old) { throw "Conflicting digest for the same $name version." }
                continue
            }
        } elseif (Test-Path -LiteralPath $target) {
            throw "Unmanaged $name executable found. Choose a separate installation directory."
        }
        $stage = Join-Path $InstallDir ".$name.install.lock"
        $binary = Join-Path $stage $asset
        Get-JmCliArtifact $asset $binary
        if ((Get-JmCliDigest $binary) -cne $hash) { throw "Invalid SHA-256 for $asset." }
        Test-JmCliProgram $binary $Version $name
        $record = Join-Path $stage 'receipt'
        [IO.File]::WriteAllText($record, "$Version $hash" + [char]10, [Text.Encoding]::ASCII)
        $updates += @{
            Binary = $binary; Target = $target; Receipt = $receipt; Record = $record
            Old = $old; OldRecord = $oldRecord; Hash = $hash; RecordHash = Get-JmCliDigest $record
        }
    }
    Assert-JmCliDirectory $InstallDir
    foreach ($item in $updates) {
        Install-JmCliFile $item.Binary $item.Target $item.Old $item.Hash
        Install-JmCliFile $item.Record $item.Receipt $item.OldRecord $item.RecordHash
    }
} catch {
    for ($i = $published.Count - 1; $i -ge 0; $i--) {
        $file = $published[$i]
        try {
            if ((Get-JmCliDigest $file.Path) -cne $file.Hash) { throw 'File changed.' }
            if ([IO.File]::Exists($file.Backup)) {
                [IO.File]::Replace($file.Backup, $file.Path, $file.Backup + '.rejected')
            } else {
                [IO.File]::Delete($file.Path)
            }
        } catch {
            $retain = $true
        }
    }
    if ($retain) { throw 'Rollback incomplete. Preserve the .install.lock directories and inspect the original files.' }
    throw
} finally {
    if ($client) { $client.Dispose() }
    if ([Net.ServicePointManager]::SecurityProtocol -ne $oldTls) { [Net.ServicePointManager]::SecurityProtocol = $oldTls }
    if (-not $retain) {
        foreach ($lock in $locks) {
            Remove-JmCliStage $lock $InstallDir
        }
    }
}

if (-not $NoPath) {
    try {
        Set-JmCliUserPath 'Environment' $InstallDir
        $env:Path = Add-JmCliPathEntry $env:Path $InstallDir $false
    } catch {
        throw "CLI files are installed but user PATH could not be updated. $($_.Exception.Message) Retry or use -NoPath."
    }
    Send-JmCliEnvironmentChange
    Write-Host 'User PATH configured. For other shells start a new login session.'
}
Write-Host "Installed $Tool $Version in $InstallDir. Run jm doctor or jmctl --help."
