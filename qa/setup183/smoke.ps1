# Run in pwsh on a new, disposable GitHub-hosted Windows x64 runner only.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Setup,
    [Parameter(Mandatory)][ValidatePattern('^[a-fA-F0-9]{64}$')][string]$Sha256
)
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
if (!$IsWindows -or !$env:GITHUB_ACTIONS -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted' -or
    $env:RUNNER_OS -ne 'Windows' -or $env:RUNNER_ARCH -ne 'X64') {
    throw 'Disposable GitHub-hosted Windows x64 runner required'
}
$Setup = (Resolve-Path -LiteralPath $Setup).Path
function Assert([bool]$Test, [string]$What) { if (!$Test) { throw $What } }
function HashFile([string]$Path) { return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash }
Assert ((HashFile $Setup) -eq $Sha256) 'Installer hash mismatch'
$progHash = 'c3ce9d4f5cc6e243d6a70716cc172732f5a3d6ef4103f077463e10ac9bf9e3ef'
$arp = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Nya.ClipBridge'
$appData = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'ClipBridge'
$menu = Join-Path ([Environment]::GetFolderPath('Programs')) '剪桥 ClipBridge.lnk'
$desk = Join-Path ([Environment]::GetFolderPath('DesktopDirectory')) '剪桥 ClipBridge.lnk'
foreach ($p in @($arp,$appData,$menu,$desk)) { Assert (!(Test-Path -LiteralPath $p)) 'Refusing existing installation or profile' }
$session = 'ClipBridge-smoke-' + [guid]::NewGuid().ToString('N')
$root = $null
foreach ($drive in [IO.DriveInfo]::GetDrives()) {
    if ($drive.DriveType -ne 'Fixed' -or !$drive.IsReady -or $drive.Name -like 'C:*') { continue }
    foreach ($parent in @($env:GITHUB_WORKSPACE, (Join-Path $drive.Name 'a'), $drive.Name)) {
        if (!$parent -or !$parent.StartsWith($drive.Name, [StringComparison]::OrdinalIgnoreCase) -or
            !(Test-Path -LiteralPath $parent -PathType Container)) { continue }
        try {
            $candidate = Join-Path $parent $session
            $root = (New-Item -ItemType Directory -Path $candidate -ErrorAction Stop).FullName
            break
        } catch { continue }
    }
    if ($root) { break }
}
if (!$root) { throw 'No existing non-C fixed writable disk; use different Windows runner, do not map a drive.' }
$new = Join-Path $root '中文 测试'
$portable = Join-Path $root 'portable'
$probe = Join-Path $portable 'ClipBridge.exe'
$exe = Join-Path $new 'ClipBridge.exe'
$custom = Join-Path $root 'profile'
$null = New-Item -ItemType Directory -Path $appData,$portable,$custom
Set-Content -LiteralPath $probe 'portable sentinel' -NoNewline
$sentinels = @($probe, (Join-Path $appData 'keep.bin'), (Join-Path $custom 'keep.bin'))
foreach ($p in $sentinels) { Set-Content -LiteralPath $p 'keep' -NoNewline }
function RunSetup([string]$Path, [bool]$ShouldWork, [string]$Label) {
    $cmd = if ($Path) { "/S /D=$Path" } else { '/S' }
    $p = Start-Process -FilePath $Setup -ArgumentList $cmd -Wait -PassThru
    Write-Host "$Label : $($p.ExitCode)"
    Assert (($p.ExitCode -eq 0) -eq $ShouldWork) "Unexpected setup result: $Label"
}
$c = Join-Path 'C:\' $session
RunSetup $c $false 'refuse C'
Assert (!(Test-Path -LiteralPath $c)) 'Created folder on C'
RunSetup $portable $false 'refuse unregistered portable directory'
$junction = Join-Path $root 'junction'
$null = New-Item -ItemType Junction -Path $junction -Target $custom
RunSetup (Join-Path $junction 'ClipBridge') $false 'refuse reparse parent'
Assert (!(Test-Path -LiteralPath (Join-Path $custom 'ClipBridge'))) 'Followed junction'
$mutex = [Threading.Mutex]::new($false, 'Local\ClipBridge.Desktop.v1')
try { RunSetup $new $false 'refuse concurrent ClipBridge session' } finally { $mutex.Dispose() }
Assert (!(Test-Path -LiteralPath $new)) 'Busy app left partial directory'
RunSetup $new $true 'install'
Assert ((HashFile $exe) -eq $progHash) 'Delivered EXE mismatch'
$record = Get-ItemProperty -LiteralPath $arp
Assert ($record.InstallLocation -eq $new -and $record.DisplayVersion -eq '1.8.3') 'Bad registration'
Assert ((Test-Path -LiteralPath $menu) -and !(Test-Path -LiteralPath $desk)) 'Bad shortcut defaults'
Assert (((New-Object -ComObject WScript.Shell).CreateShortcut($menu)).TargetPath -eq $exe) 'Wrong start link target'
Assert (!(Get-Process ClipBridge -ErrorAction SilentlyContinue)) 'Program unexpectedly started'
$extra = Join-Path $new 'keep.txt'
Set-Content -LiteralPath $extra 'keep' -NoNewline
RunSetup '' $true 'reinstall: reuse registered non-C folder'
RunSetup (Join-Path $root 'other') $false 'refuse silent relocation'
$lock = [IO.File]::Open($exe, 'Open', 'Read', 'None')
try { RunSetup $new $false 'refuse locked EXE' } finally { $lock.Dispose() }
Assert ((HashFile $exe) -eq $progHash) 'Locked file changed'
$old = Join-Path $root 'saved.exe'
Move-Item -LiteralPath $exe -Destination $old
Set-Content -LiteralPath $exe 'unrelated' -NoNewline
RunSetup $new $false 'refuse changed EXE'
Assert ((Get-Content -Raw -LiteralPath $exe) -eq 'unrelated') 'Foreign EXE overwritten'
Move-Item -LiteralPath $exe -Destination (Join-Path $root 'unknown.bin')
Move-Item -LiteralPath $old -Destination $exe
$un = Join-Path $new 'Uninstall.exe'
$u = Start-Process -FilePath $un -ArgumentList '/S' -PassThru -Wait
Assert ($u.ExitCode -eq 0) 'Uninstaller error'
for ($i=0; $i -lt 50 -and (Test-Path -LiteralPath $arp); $i++) { Start-Sleep -Milliseconds 200 }
foreach ($p in @($arp,$menu,$desk,$exe,$un)) { Assert (!(Test-Path -LiteralPath $p)) 'Managed asset remained' }
foreach ($p in ($sentinels+@($extra))) { Assert ((Get-Content -Raw -LiteralPath $p) -eq 'keep') 'Unmanaged content changed' }
Write-Host 'PASS: setup, reinstall, refusal cases, uninstallation, data retention'
