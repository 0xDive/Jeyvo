$ErrorActionPreference = 'Stop'
$reg = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
Remove-ItemProperty -Path $reg -Name 'Jeyvo' -ErrorAction SilentlyContinue
Write-Host 'Автозапуск Jeyvo отключён.'
