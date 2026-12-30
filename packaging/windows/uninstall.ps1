# Removes herdctrl and all that it added, also on GitHub. With --keep, your key, people and copies of tasks stay.
$ErrorActionPreference = 'Stop'
$to = Join-Path $env:LOCALAPPDATA 'Programs\herdctrl'
$program = Join-Path $to 'herdctrl.exe'
# Only the app. A task that is open in a window goes on, and herdctrl says so.
$running = @(Get-CimInstance Win32_Process -Filter "Name = 'herdctrl.exe'" | Where-Object { $_.ExecutablePath -eq $program -and $_.CommandLine -match '\sapp(\s|$)' })
$running | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
Start-Sleep -Milliseconds 500
if (Test-Path $program) { # It asks first. After a no, all goes on as before.
    & $program uninstall @args
    if ($LASTEXITCODE -ne 0) {
        if ($running) { Start-Process $program -ArgumentList 'app --open=false' -WindowStyle Hidden }
        exit 1
    }
}
foreach ($folder in 'Programs', 'Startup') {
    Remove-Item (Join-Path ([Environment]::GetFolderPath($folder)) 'herdctrl.lnk') -ErrorAction SilentlyContinue
}

$environment = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
$path = [string]$environment.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
$parts = @($path -split ';' | Where-Object { $_ })
if ($parts -contains $to) {
    $environment.SetValue('Path', @($parts | Where-Object { $_ -ne $to }) -join ';', 'ExpandString')
    [Environment]::SetEnvironmentVariable('HERDCTRL_INSTALLED', '1', 'User')
    [Environment]::SetEnvironmentVariable('HERDCTRL_INSTALLED', $null, 'User')
}
$environment.Close()

Remove-Item $to -Recurse -Force -ErrorAction SilentlyContinue
Write-Host "herdctrl is removed."
