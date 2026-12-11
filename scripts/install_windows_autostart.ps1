# Install Jeyvo autostart using a versioned executable.
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$exe = Join-Path $root 'dist\bin\Jeyvo.exe'
if (-not (Test-Path -LiteralPath $exe)) { throw "Missing executable: $exe" }
$dir = Join-Path $env:LOCALAPPDATA 'Jeyvo'
New-Item -ItemType Directory -Force -Path $dir | Out-Null
$hash = (Get-FileHash -Algorithm SHA256 -Path $exe).Hash.Substring(0,12).ToLowerInvariant()
$installed = Join-Path $dir ("Jeyvo-$hash.exe")
if (-not (Test-Path -LiteralPath $installed)) { Copy-Item -LiteralPath $exe -Destination $installed }
$reg = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
New-Item -Path $reg -Force | Out-Null
Set-ItemProperty -Path $reg -Name 'Jeyvo' -Value ('"' + $installed + '"')
Write-Host "Jeyvo автозапуск: $installed"
