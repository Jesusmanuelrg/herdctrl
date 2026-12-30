# Builds herdctrl from this folder and installs it for you, on Windows. Run it again to update:
#   powershell -ExecutionPolicy Bypass -File install.ps1
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
foreach ($tool in @('git', 'https://git-scm.com/downloads'), @('go', 'https://go.dev/dl/')) {
    if (-not (Get-Command $tool[0] -ErrorAction SilentlyContinue)) {
        Write-Host "$($tool[0]) is missing. Install it from $($tool[1]), open a new terminal and run this again."
        exit 1
    }
}
$env:GOTOOLCHAIN = 'local'
if ((go version) -match ' go1\.(\d+)' -and [int]$Matches[1] -lt 21) {
    Write-Host 'herdctrl needs Go 1.21 or later, and yours is older. Install it from https://go.dev/dl/, open a new terminal and run this again.'
    exit 1
}
Write-Host "Building herdctrl $((Get-Content app/VERSION).Trim())."
$build = Join-Path ([IO.Path]::GetTempPath()) "herdctrl-$PID"
New-Item -ItemType Directory -Force -Path $build | Out-Null
try {
    $env:CGO_ENABLED = '0'
    $env:GOTOOLCHAIN = 'auto' # An older Go then downloads the version that go.mod asks for.
    go build -trimpath -ldflags '-s -w' -o (Join-Path $build 'herdctrl.exe') ./cmd/herdctrl
    if ($LASTEXITCODE -ne 0) { throw 'Go could not build herdctrl. The reason is above.' }
    Copy-Item packaging/windows/* -Destination $build
    & (Join-Path $build 'install.ps1')
} finally {
    Remove-Item $build -Recurse -Force -ErrorAction SilentlyContinue
}
