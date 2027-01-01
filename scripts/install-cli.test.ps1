# Windows PowerShell 5.1 and PowerShell 7. Never install into the caller's PATH.
[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3.0
$installer = Join-Path $PSScriptRoot 'install-cli.ps1'
$work = Join-Path ([IO.Path]::GetTempPath()) ('jm-cli-' + [Guid]::NewGuid().ToString('N'))
$registryKey = 'Software\JianManager\InstallerTests\' + [Guid]::NewGuid().ToString('N')
$previousPath = $env:Path
$previousLocal = $env:LOCALAPPDATA

function Assert-Result([bool]$Ok, [string]$Label) {
    if (-not $Ok) { throw "check failed: $Label" }
}

function Assert-Rejected([string]$Label, [scriptblock]$Operation) {
    $rejected = $false
    try { & $Operation } catch { $rejected = $true }
    Assert-Result $rejected $Label
}

function Get-TestHash([string]$File) {
    $stream = [IO.File]::OpenRead($File)
    $sha = [Security.Cryptography.SHA256]::Create()
    try { return [BitConverter]::ToString($sha.ComputeHash($stream)).Replace('-', '').ToLowerInvariant() }
    finally { $stream.Dispose(); $sha.Dispose() }
}

function New-TestRelease([string]$Number, [string]$LocalTool = 'jm', [string]$Name = $Number) {
    $dir = Join-Path $work $Name
    [void][IO.Directory]::CreateDirectory($dir)
    $lines = foreach ($tool in @('jm', 'jmctl')) {
        $asset = "$tool-windows-amd64.exe"
        $exe = Join-Path $dir $asset
        $id = if ($tool -eq 'jm') { $LocalTool } else { 'jmctl' }
        & go build -o $exe -ldflags "-X main.version=$Number -X main.id=$id" (Join-Path $work 'fixture.go')
        if ($LASTEXITCODE -ne 0) { throw "cannot build fixture" }
        "$(Get-TestHash $exe)  $asset"
    }
    [IO.File]::WriteAllLines((Join-Path $dir 'checksums.txt'), $lines, [Text.Encoding]::ASCII)
    return $dir
}

function Assert-Installed([string]$Bin, [string]$Tool, [string]$Number) {
    $exe = Join-Path $Bin "$Tool.exe"
    Assert-Result ((& $exe --version) -ceq $Number) "$Tool version"
    $hash = Get-TestHash $exe
    $receipt = [IO.File]::ReadAllText((Join-Path $Bin ".$Tool.install"))
    Assert-Result ($receipt -ceq ("$Number $hash" + [char]10)) "$Tool receipt"
    Assert-Result (-not (Test-Path -LiteralPath (Join-Path $Bin ".$Tool.install.lock"))) 'lock cleanup'
}

try {
    Assert-Result ([IO.File]::Exists($installer)) 'PowerShell installer exists'
    $raw = [IO.File]::ReadAllText($installer)
    Assert-Result ($raw -cnotmatch '[^\x00-\x7f]') 'PowerShell 5.1 script block encoding'
    $block = [scriptblock]::Create($raw)
    [void][IO.Directory]::CreateDirectory($work)
    $env:LOCALAPPDATA = $work
    [IO.File]::WriteAllText((Join-Path $work 'fixture.go'), @'
package main
import ("fmt";"os")
var version, id string
func main(){
 if len(os.Args)!=2 {os.Exit(2)}
 switch os.Args[1] {
 case "--version": fmt.Println(version)
 case "--distribution-id":
   if id=="legacy" {os.Exit(2)}
   fmt.Println(id)
 case "--help":
   if id!="legacy" {os.Exit(2)}
   fmt.Fprintln(os.Stderr, "jm \u2014 JianManager \u547d\u4ee4\u884c\u5ba2\u6237\u7aef\njm auth login|status|logout")
 default: os.Exit(2)
 }
}
'@, [Text.Encoding]::ASCII)
    $one = New-TestRelease '1.2.3'
    $two = New-TestRelease '1.2.4'
    $default = Join-Path $work 'Programs\JianManager\bin'
    $custom = Join-Path $work ("CLI test " + [char]0x76ee + [char]0x5f55)
    $params = @{ InstallDir = $custom; NoPath = $true; Source = $one; Version = 'v1.2.3' }
    & $block -Source $one -Version 1.2.3 -NoPath
    Assert-Installed $default 'jm' '1.2.3'
    Assert-Result (-not (Test-Path -LiteralPath (Join-Path $default 'jmctl.exe'))) 'default tool'
    foreach ($identity in 'jmctl', 'jmctl-full', 'legacy') {
        $wrong = New-TestRelease '1.2.3' $identity "unexpected-$identity"
        $reject = Join-Path $work 'reject'
        Assert-Rejected 'wrong or missing identity with a valid digest and version' {
            & $installer -Source $wrong -Version 1.2.3 -NoPath -InstallDir $reject
        }
        Assert-Result (-not [IO.File]::Exists((Join-Path $reject 'jm.exe'))) 'wrong tool unpublished'
    }
    $legacy = New-TestRelease '0.26.0' 'legacy'
    $old = Join-Path $work 'legacy'
    & $installer -Source $legacy -Version 0.26.0 -NoPath -InstallDir $old
    Assert-Installed $old 'jm' '0.26.0'
    $media = @(Get-ChildItem -LiteralPath $one)
    foreach ($file in $media) { $file.IsReadOnly = $true }
    try {
        & $installer @params -Tool both
        foreach ($file in $media) {
            $file.Refresh()
            Assert-Result $file.IsReadOnly 'original read-only file unchanged'
        }
    } finally {
        foreach ($file in $media) { $file.IsReadOnly = $false }
    }
    $time = [IO.File]::GetLastWriteTimeUtc((Join-Path $custom 'jm.exe'))
    Assert-Result (-not (Get-Item -LiteralPath (Join-Path $custom 'jm.exe')).IsReadOnly) 'upgradable copy'
    & $installer @params -Tool both
    Assert-Installed $custom 'jm' '1.2.3'
    Assert-Installed $custom 'jmctl' '1.2.3'
    Assert-Result ($time -eq [IO.File]::GetLastWriteTimeUtc((Join-Path $custom 'jm.exe'))) 'no rewrite'
    $lock = Join-Path $custom '.jmctl.install.lock'
    [void][IO.Directory]::CreateDirectory($lock)
    Assert-Rejected 'active update lock' { & $installer @params -Tool both }
    [IO.Directory]::Delete($lock)
    $record = Join-Path $custom '.jm.install'
    $prior = [IO.File]::ReadAllBytes($record)
    try {
        [IO.File]::WriteAllText($record, [IO.File]::ReadAllText($record), [Text.Encoding]::UTF8)
        Assert-Rejected 'receipt must be ASCII, no BOM' { & $installer @params }
    } finally { [IO.File]::WriteAllBytes($record, $prior) }
    [IO.File]::WriteAllText("$record.next", 'pending')
    Assert-Rejected 'pending update' { & $installer @params }
    Assert-Result ([IO.File]::ReadAllText("$record.next") -ceq 'pending') 'pending record unchanged'
    [IO.File]::Delete("$record.next")
    $next = @{ InstallDir = $custom; NoPath = $true; Source = $two; Version = '1.2.4'; Tool = 'both' }
    $sums = Join-Path $two 'checksums.txt'
    $original = [IO.File]::ReadAllText($sums)
    [IO.File]::AppendAllText($sums, $original)
    Assert-Rejected 'duplicate checksum' { & $installer @next }
    [IO.File]::WriteAllText($sums, $original.Replace('jmctl-windows-amd64.exe','other.exe'))
    Assert-Rejected 'missing checksum' { & $installer @next }
    [IO.File]::WriteAllText($sums, ('0' * 64) + '  jmctl-windows-amd64.exe' + [char]10 + $original.Split([char]10)[0])
    Assert-Rejected 'second tool corrupt' { & $installer @next }
    [IO.File]::WriteAllText($sums, $original)
    Assert-Installed $custom 'jm' '1.2.3'
    Assert-Installed $custom 'jmctl' '1.2.3'
    Assert-Rejected 'wrong version' { & $installer -InstallDir $custom -NoPath -Source $two -Version 2.0.0 }
    $handle = [IO.File]::OpenRead((Join-Path $custom 'jmctl.exe'))
    try { Assert-Rejected 'locked second tool' { & $installer @next } } finally { $handle.Dispose() }
    Assert-Installed $custom 'jm' '1.2.3'
    Assert-Installed $custom 'jmctl' '1.2.3'
    & $installer @next
    Assert-Installed $custom 'jm' '1.2.4'
    Assert-Installed $custom 'jmctl' '1.2.4'
    Assert-Rejected 'downgrade' { & $installer @params }
    Assert-Rejected 'bad version' { & $installer -Source $one -Version 'v01.2.3' -NoPath }
    Assert-Rejected 'local version required' { & $installer -Source $one -NoPath }
    Assert-Rejected 'empty source' { & $installer -Source '' -Version 1.2.3 -NoPath }
    $wrongArch = Join-Path $work 'wrong-arch'
    [void][IO.Directory]::CreateDirectory($wrongArch)
    $wrongExe = Join-Path $wrongArch 'jm-windows-amd64.exe'
    $pe = [IO.File]::ReadAllBytes((Join-Path $one 'jm-windows-amd64.exe'))
    $pe[[BitConverter]::ToInt32($pe, 60) + 4] = 0x4c
    [IO.File]::WriteAllBytes($wrongExe, $pe)
    $wrongHash = Get-TestHash $wrongExe
    [IO.File]::WriteAllText((Join-Path $wrongArch 'checksums.txt'), "$wrongHash  jm-windows-amd64.exe")
    Assert-Rejected 'wrong PE architecture even with a valid checksum' {
        & $installer -Source $wrongArch -Version 1.2.3 -InstallDir (Join-Path $work 'reject') -NoPath
    }
    Assert-Rejected 'same version with conflicting digest' {
        & $installer -Source $wrongArch -Version 1.2.3 -InstallDir $default -NoPath
    }
    Assert-Installed $default 'jm' '1.2.3'
    Assert-Rejected 'PATH separator' { & $installer -Source $one -Version v1.2.3 -InstallDir "$custom;name" -NoPath }
    Assert-Rejected 'npm-managed directory' { & $installer -Source $one -Version v1.2.3 -InstallDir (Join-Path $custom 'node_modules\cli') -NoPath }
    Assert-Result (-not (Test-Path -LiteralPath (Join-Path $custom 'node_modules'))) 'npm tree untouched'
    $foreign = Join-Path $work 'foreign'
    [void][IO.Directory]::CreateDirectory($foreign)
    $foreignExe = Join-Path $foreign 'jm.exe'
    [IO.File]::WriteAllText($foreignExe, 'existing')
    Assert-Rejected 'foreign' { & $installer -Source $one -Version 1.2.3 -InstallDir $foreign -NoPath }
    Assert-Result ([IO.File]::ReadAllText($foreignExe) -ceq 'existing') 'foreign protected'
    [IO.File]::WriteAllText((Join-Path $foreign 'install.json'), '{}')
    Assert-Rejected 'managed root' { & $installer -Tool jmctl -Source $one -Version 1.2.3 -InstallDir $foreign -NoPath }
    Assert-Rejected 'managed subdirectory' { & $installer -Tool jmctl -Source $one -Version 1.2.3 -InstallDir (Join-Path $foreign 'versions\bin') -NoPath }
    [IO.File]::WriteAllText((Join-Path $custom 'jmctl.exe'), 'unexpected')
    Assert-Rejected 'local digest mismatch' { & $installer @next }
    Assert-Result ($env:Path -ceq $previousPath) 'NoPath preserved process PATH'
    Assert-Rejected 'drive root installation' {
        & $installer -Source $one -Version 1.2.3 -InstallDir ($env:SystemDrive + '\') -NoPath
    }
    $npmPrefix = Join-Path $work 'npm-prefix'
    [void][IO.Directory]::CreateDirectory($npmPrefix)
    $npmShim = Join-Path $npmPrefix 'jm.ps1'
    [IO.File]::WriteAllText($npmShim, 'Write-Output npm-shim')
    Assert-Rejected 'npm shim conflict' {
        & $installer -Source $one -Version 1.2.3 -InstallDir $npmPrefix -NoPath
    }
    Assert-Result ([IO.File]::ReadAllText($npmShim) -ceq 'Write-Output npm-shim') 'npm shim preserved'

    # Evaluate the actual registry writer against an isolated temporary subkey.
    $functions = $block.Ast.FindAll({param($n) $n -is [Management.Automation.Language.FunctionDefinitionAst]}, $true)
    foreach ($fn in $functions) { . ([scriptblock]::Create($fn.Extent.Text)) }
    $pathLockRoot = Join-Path $env:LOCALAPPDATA 'JianManager'
    [void][IO.Directory]::CreateDirectory($pathLockRoot)
    $pathLock = Join-Path $pathLockRoot '.jianmanager.path.lock'
    $acquired = Enter-JmCliPathLock
    Assert-Result ($acquired -ceq $pathLock) 'user PATH lock path'
    Assert-Rejected 'user PATH lock conflict' { Enter-JmCliPathLock }
    [IO.Directory]::Delete($acquired)
    Assert-Rejected 'non-HTTPS redirect' { Receive-JmCliRelease $null 'http://github.com/wcpe/JianManager/releases/tag/v1.2.3' '' }
    Assert-Rejected 'different host' { Receive-JmCliRelease $null 'https://example.invalid/release' '' }
    $stage = Join-Path $custom '.jm.install.lock'
    [void][IO.Directory]::CreateDirectory($stage)
    $unknown = Join-Path $stage 'foreign-file'
    [IO.File]::WriteAllText($unknown, 'keep')
    Assert-Rejected 'unexpected lock contents' { Remove-JmCliStage $stage $custom }
    Assert-Result ([IO.File]::ReadAllText($unknown) -ceq 'keep') 'foreign lock file preserved'
    $testKey = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($registryKey)
    try {
        Set-JmCliUserPath $testKey $default
        Assert-Result ($testKey.GetValue('Path') -ceq $default) 'new user path'
        $testKey.SetValue('Path', 5, [Microsoft.Win32.RegistryValueKind]::DWord)
        Assert-Rejected 'non-string path' { Set-JmCliUserPath $testKey $default }
        Assert-Result ($testKey.GetValue('Path') -eq 5) 'non-string value untouched'
        $prior = '%LOCALAPPDATA%\Programs\Other'
        $testKey.SetValue('Path', $prior, [Microsoft.Win32.RegistryValueKind]::ExpandString)
        Set-JmCliUserPath $testKey $custom
        Set-JmCliUserPath $testKey $custom.ToUpperInvariant()
        $actual = $testKey.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        Assert-Result ($actual -ceq ($custom + ';' + $prior)) 'idempotent user path'
        Assert-Result ($testKey.GetValueKind('Path') -eq [Microsoft.Win32.RegistryValueKind]::ExpandString) 'preserve type'
        $testKey.SetValue('Path', '%LOCALAPPDATA%\Programs\JianManager\bin', [Microsoft.Win32.RegistryValueKind]::ExpandString)
        Set-JmCliUserPath $testKey $default
        Assert-Result ($testKey.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames) -ceq '%LOCALAPPDATA%\Programs\JianManager\bin') 'expanded equivalent'
    } finally {
        $testKey.Dispose()
        [Microsoft.Win32.Registry]::CurrentUser.DeleteSubKey($registryKey)
    }
    Write-Host 'PASS Windows CLI installation, receipt, rollback, ownership, user PATH'
} finally {
    $env:LOCALAPPDATA = $previousLocal
    $env:Path = $previousPath
    if ([IO.Directory]::Exists($work)) {
        $resolved = [IO.Path]::GetFullPath($work)
        if ([IO.Path]::GetDirectoryName($resolved) -ne [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\') -or
            [IO.Path]::GetFileName($resolved) -notmatch '^jm-cli-[0-9a-f]{32}$') { throw "unexpected test directory" }
        [IO.Directory]::Delete($resolved, $true)
    }
}
