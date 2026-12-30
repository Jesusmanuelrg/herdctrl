# Installs herdctrl for you alone: herdctrl.exe in your user folder and on your PATH, herdctrl in the Start menu,
# and the watcher at login. No administrator rights are needed. Run it from the unzipped folder:
#   powershell -ExecutionPolicy Bypass -File install.ps1
# Run it again to update.
$ErrorActionPreference = 'Stop'
$to = Join-Path $env:LOCALAPPDATA 'Programs\herdctrl'
$exe = Join-Path $to 'herdctrl.exe'
New-Item -ItemType Directory -Force -Path $to | Out-Null

# Only the watcher stops. A window that works on a task keeps the old program, which Windows can rename but not replace.
Get-CimInstance Win32_Process -Filter "Name = 'herdctrl.exe'" |
    Where-Object { $_.ExecutablePath -eq $exe -and $_.CommandLine -match 'herdctrl(\.exe)?"?\s+app\b' } |
    ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
Start-Sleep -Milliseconds 500
Remove-Item "$exe.old-*" -Force -ErrorAction SilentlyContinue
if (Test-Path $exe) { Move-Item $exe "$exe.old-$PID" }
foreach ($name in 'herdctrl.exe', 'herdctrl.ico', 'uninstall.ps1') {
    Copy-Item (Join-Path $PSScriptRoot $name) -Destination $to -Force
}
# You chose to install it, so Windows need not ask again each time it starts at login.
Unblock-File $exe

# The registry keeps entries like %USERPROFILE%\bin unexpanded, so read and write it as it is.
$environment = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
$path = [string]$environment.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
$parts = @($path -split ';' | Where-Object { $_ })
if ($parts -notcontains $to) {
    $environment.SetValue('Path', (@($parts) + $to) -join ';', 'ExpandString')
    # Setting any variable this way tells Windows that the environment changed, so new terminals see the new PATH.
    [Environment]::SetEnvironmentVariable('HERDCTRL_INSTALLED', '1', 'User')
    [Environment]::SetEnvironmentVariable('HERDCTRL_INSTALLED', $null, 'User')
}
$environment.Close()

$shell = New-Object -ComObject WScript.Shell
function Add-Shortcut($file, $arguments) {
    $link = $shell.CreateShortcut($file)
    $link.TargetPath = $exe
    $link.Arguments = $arguments
    $link.IconLocation = Join-Path $to 'herdctrl.ico'
    $link.WorkingDirectory = $env:USERPROFILE
    $link.WindowStyle = 7 # minimized, so the console herdctrl leaves at once does not flash
    $link.Description = 'Hand an unfinished agent task to a teammate'
    $link.Save()
}
Add-Shortcut (Join-Path ([Environment]::GetFolderPath('Programs')) 'herdctrl.lnk') 'app'
Add-Shortcut (Join-Path ([Environment]::GetFolderPath('Startup')) 'herdctrl.lnk') 'app --open=false'

Start-Process $exe -ArgumentList 'app' -WindowStyle Hidden
Write-Host 'herdctrl is installed and watching. It starts again when you log in.'
Write-Host 'Open it from the Start menu, or run herdctrl app in a new terminal.'
Write-Host "To remove it: powershell -ExecutionPolicy Bypass -File `"$to\uninstall.ps1`""
