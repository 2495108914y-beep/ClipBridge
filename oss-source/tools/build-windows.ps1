# Reproducible unsigned Windows build and native FileVersionInfo check.
# Supplying the pinned public verification key requires no signing credentials.
param([string]$Go = "go", [string]$Python = "python",
      [string]$PublicUpdatePem = "", [switch]$IsolatedNativeTests)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
$candidate = Resolve-Path ".\windows\update_candidate.go"
$version = [regex]::Match((Get-Content $candidate -Raw), 'windowsVersion\s*=\s*"(\d+\.\d+\.\d+)"')
if (!$version.Success) { throw "Missing Windows version" }
$expected = $version.Groups[1].Value + ".0"
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"
$env:GOPROXY = "off"
$env:GOSUMDB = "off"
$env:GOTOOLCHAIN = "local"
if ((& $Go env GOVERSION).Trim() -ne "go1.26.12" -or $LASTEXITCODE) {
    throw "Go go1.26.12 is required"
}
$flags = "-H=windowsgui -s -w -buildid="
if ($PublicUpdatePem) {
    $pem = (Resolve-Path -LiteralPath $PublicUpdatePem).Path
    $known = "d1f840e4c0d78864dc8215e1bdc3e15488a083682c010687b47d189e98a23db7"
    if ((Get-FileHash -LiteralPath $pem -Algorithm SHA256).Hash -ine $known) {
        throw "Public update verification key does not match the current publisher"
    }
    $b64 = [Convert]::ToBase64String([IO.File]::ReadAllBytes($pem))
    $origin = "https://2495108914y-beep.github.io/ClipBridge"
    $flags += " -X main.windowsUpdateOrigin=$origin -X main.windowsUpdatePublic64=$b64"
}
$res = Join-Path $root "windows\rsrc_windows_amd64.syso"
$dist = Join-Path $root "dist"
if (Test-Path -LiteralPath $res) { throw "Clean build requires no precompiled resource object" }
if (Test-Path -LiteralPath $dist) { throw "Clean build requires no dist directory" }
try {
    & $Python tools/windows-resources.py --out $res
    if ($LASTEXITCODE) { throw "Resource generation failed" }
    New-Item -ItemType Directory -Path $dist | Out-Null
    $exe = Join-Path $dist "ClipBridge-Windows-x64.exe"
    Push-Location windows
    try {
        & $Go build -buildvcs=false -mod=vendor -trimpath "-ldflags=$flags" -o $exe .
        if ($LASTEXITCODE) { throw "Windows build failed" }
        & $Go vet -mod=vendor ./...
        if ($LASTEXITCODE) { throw "Windows vet failed" }
        if ($IsolatedNativeTests) {
            $env:CLIPBRIDGE_EPHEMERAL_NATIVE_QA = "1"
            & $Go test -buildvcs=false -mod=vendor -timeout=90s -run "Test(NativePreviewApp|NativePreviewProfile|SeparatedProfile|ExistingIdentity|Peer|FileSend|FileReceive|ReceiptAnd|MeterConfirm|BarPercent|PlainHistoryStore)" .
            if ($LASTEXITCODE) { throw "Windows synthetic units failed" }
        }
    } finally { Pop-Location }
    if ($IsolatedNativeTests) {
        Push-Location data-root
        try {
            & $Go test -buildvcs=false -mod=vendor -timeout=90s .
            if ($LASTEXITCODE) { throw "Isolated directory resolution tests failed" }
        } finally { Pop-Location }
    }
    $info = [Diagnostics.FileVersionInfo]::GetVersionInfo($exe)
    if ($info.ProductName -cne "ClipBridge" -or $info.ProductVersion -cne $expected -or
        $info.FileVersion -cne $expected -or $info.OriginalFilename -cne "ClipBridge-Windows-x64.exe") {
        throw "Windows native VERSIONINFO does not match strict signing metadata"
    }
    $info | Select-Object ProductName,ProductVersion,FileVersion,OriginalFilename | Format-List
    Copy-Item LICENSE,(Join-Path $root "windows\THIRD_PARTY.txt") -Destination $dist
    Copy-Item notices -Destination $dist -Recurse
    Get-FileHash $exe -Algorithm SHA256 | Format-List
    if (!$PublicUpdatePem) { Write-Warning "Unsigned CI build has no public update binding; not a stable release artifact." }
} finally {
    if (Test-Path -LiteralPath $res) { Remove-Item -LiteralPath $res }
}
