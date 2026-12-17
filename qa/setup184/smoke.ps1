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
$progHash = '978e6c876b4052c9baddd17ad27769030dd446d7283861a17171674c8e044946'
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
Assert ($record.InstallLocation -eq $new -and $record.DisplayVersion -eq '1.8.4') 'Bad registration'
Assert ((Test-Path -LiteralPath $menu) -and !(Test-Path -LiteralPath $desk)) 'Bad shortcut defaults'
try {
    $wsLink = (New-Object -ComObject WScript.Shell).CreateShortcut($menu)
    Write-Host ('Legacy shortcut read: ' + ([ordered]@{RawTarget=$wsLink.TargetPath; WorkingDirectory=$wsLink.WorkingDirectory; Arguments=$wsLink.Arguments; Expected=$exe; Bytes=(Get-Item -LiteralPath $menu).Length} | ConvertTo-Json -Compress))
} catch {
    Write-Host ('Legacy shortcut read unavailable: ' + $_.Exception.Message)
}
Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Runtime.InteropServices.ComTypes;
using System.Text;
public static class ClipBridgeSmokeNative {
  [DllImport("kernel32.dll", CharSet=CharSet.Unicode, ExactSpelling=true, SetLastError=true)]
  private static extern uint GetLongPathNameW(string path, StringBuilder result, uint size);
  [ComImport, Guid("000214F9-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
  private interface IShellLinkW {
    [PreserveSig] int GetPath([Out, MarshalAs(UnmanagedType.LPWStr)] StringBuilder path, int count, IntPtr data, uint flags);
    [PreserveSig] int GetIDList(out IntPtr idList);
    [PreserveSig] int SetIDList(IntPtr idList);
    [PreserveSig] int GetDescription([Out, MarshalAs(UnmanagedType.LPWStr)] StringBuilder s, int n);
    [PreserveSig] int SetDescription([MarshalAs(UnmanagedType.LPWStr)] string s);
    [PreserveSig] int GetWorkingDirectory([Out, MarshalAs(UnmanagedType.LPWStr)] StringBuilder s, int n);
    [PreserveSig] int SetWorkingDirectory([MarshalAs(UnmanagedType.LPWStr)] string s);
    [PreserveSig] int GetArguments([Out, MarshalAs(UnmanagedType.LPWStr)] StringBuilder s, int n);
  }
  public static string[] ReadShellLink(string file) {
    var clsid = new Guid("00021401-0000-0000-C000-000000000046");
    var obj = Activator.CreateInstance(Type.GetTypeFromCLSID(clsid, true));
    try {
      ((IPersistFile)obj).Load(file, 0); // STGM_READ; never resolve/search or rewrite.
      var w = (IShellLinkW)obj;
      var path = new StringBuilder(260);
      var work = new StringBuilder(260);
      var args = new StringBuilder(260);
      Marshal.ThrowExceptionForHR(w.GetPath(path,path.Capacity,IntPtr.Zero,0));
      Marshal.ThrowExceptionForHR(w.GetWorkingDirectory(work,work.Capacity));
      Marshal.ThrowExceptionForHR(w.GetArguments(args,args.Capacity));
      return new string[] {path.ToString(), work.ToString(), args.ToString()};
    } finally { Marshal.ReleaseComObject(obj); }
  }
  public static string CanonicalLongPath(string path) {
    var b = new StringBuilder(32768);
    uint n = GetLongPathNameW(path, b, (uint)b.Capacity);
    if (n == 0) { throw new Win32Exception(Marshal.GetLastWin32Error()); }
    if (n >= b.Capacity) { throw new InvalidOperationException("Shortcut target path too long"); }
    return b.ToString();
  }
}
'@
# Use the Unicode Shell link interface (Explorer's API), not the legacy
# WScript automation object's possibly shortened or ANSI target.
$shellLink = [ClipBridgeSmokeNative]::ReadShellLink($menu)
$target = $shellLink[0]
Write-Host ('IShellLinkW: ' + ([ordered]@{Target=$target; WorkingDirectory=$shellLink[1]; Arguments=$shellLink[2]} | ConvertTo-Json -Compress))
Assert (![string]::IsNullOrWhiteSpace($target) -and [IO.Path]::IsPathFullyQualified($target)) 'Start menu shortcut has an empty or relative target'
Assert (Test-Path -LiteralPath $target -PathType Leaf) "Start menu shortcut target does not exist: $target"
Assert ([string]::IsNullOrEmpty($shellLink[2])) 'Start menu shortcut introduced unexpected arguments'
$actualLong = [ClipBridgeSmokeNative]::CanonicalLongPath($target)
$expectedLong = [ClipBridgeSmokeNative]::CanonicalLongPath($exe)
Assert ([string]::Equals($actualLong,$expectedLong,[StringComparison]::OrdinalIgnoreCase)) "Wrong start link target after expanding DOS aliases: actual=$actualLong expected=$expectedLong"
Assert ((HashFile $target) -eq $progHash) 'Start menu shortcut resolves to wrong program bytes'
Assert ([string]::Equals([ClipBridgeSmokeNative]::CanonicalLongPath($shellLink[1]),[ClipBridgeSmokeNative]::CanonicalLongPath($new),[StringComparison]::OrdinalIgnoreCase)) 'Wrong shortcut working directory'
Assert (!(Get-Process ClipBridge -ErrorAction SilentlyContinue)) 'Program unexpectedly started'
$extra = Join-Path $new 'keep.txt'
Set-Content -LiteralPath $extra 'keep' -NoNewline
RunSetup '' $true 'reinstall: reuse registered non-C folder'
# Simulate an already-applied in-app update: the installed executable is the
# pinned 1.8.4 program while Windows retains the former Setup registration.
$registryBefore = (Get-ItemProperty -LiteralPath $arp).InstallRecord
$prev = $registryBefore | ConvertFrom-Json -AsHashtable
$prev['Build'] = 10803
$prev['Version'] = '1.8.3'
$prev['Files']['ClipBridge.exe'] = 'c3ce9d4f5cc6e243d6a70716cc172732f5a3d6ef4103f077463e10ac9bf9e3ef'
Set-ItemProperty -LiteralPath $arp -Name InstallRecord -Value ($prev | ConvertTo-Json -Compress -Depth 7)
Set-ItemProperty -LiteralPath $arp -Name DisplayVersion -Value '1.8.3'
RunSetup '' $true 'upgrade stale setup registration after same build in-app update'
$current = Get-ItemProperty -LiteralPath $arp
$confirmed = $current.InstallRecord | ConvertFrom-Json -AsHashtable
Assert ($current.DisplayVersion -eq '1.8.4' -and $confirmed['Build'] -eq 10804 -and $confirmed['Files']['ClipBridge.exe'] -eq $progHash) 'Setup did not refresh stale registration'
$newer = $current.InstallRecord | ConvertFrom-Json -AsHashtable
$newer['Build'] = 10805
Set-ItemProperty -LiteralPath $arp -Name InstallRecord -Value ($newer | ConvertTo-Json -Compress -Depth 7)
try { RunSetup '' $false 'refuse downgrade of newer registered Setup' } finally {
    Set-ItemProperty -LiteralPath $arp -Name InstallRecord -Value $current.InstallRecord
}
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
