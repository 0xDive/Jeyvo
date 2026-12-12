[CmdletBinding()]
param([Parameter(Mandatory=$true)][string]$Installer,
      [ValidateSet('system', 'bundled')][string]$Edition = 'system',
      [string]$SwitchInstaller,
      [ValidateSet('system', 'bundled')][string]$SwitchEdition = 'system')
$ErrorActionPreference = 'Stop'
$installer = (Resolve-Path $Installer).Path
$root = Join-Path ([System.IO.Path]::GetTempPath()) ("jeyvo-install-" + [Guid]::NewGuid().ToString('N'))
$program = Join-Path $root 'Programs/Jeyvo'
# These are the same persistent user locations Jeyvo uses by default.
# Only unique marker files are created; existing recordings are never modified.
$markerId = [Guid]::NewGuid().ToString('N')
$data = Join-Path $env:APPDATA 'Jeyvo'
$recordings = Join-Path ([Environment]::GetFolderPath('UserProfile')) 'Jeyvo_Recordings'
$marker = Join-Path $data ("ci-preserve-settings-$markerId.txt")
$recordingMarker = Join-Path $recordings ("ci-preserve-recording-$markerId.ts")
$null = New-Item -ItemType Directory -Path $data -Force
$null = New-Item -ItemType Directory -Path $recordings -Force
Set-Content -LiteralPath $marker -Value 'DO NOT DELETE' -NoNewline
Set-Content -LiteralPath $recordingMarker -Value 'TEST ORIGINAL' -NoNewline
function Invoke-TestInstaller([string]$Path, [string[]]$Arguments, [string]$Step) {
    Write-Host "Checking $Step"
    # Start-Process -Wait also waits for descendants launched by the shell.
    # Inno's own exit code signals completion of the requested operation.
    $process = Start-Process -FilePath $Path -ArgumentList $Arguments -WindowStyle Hidden -PassThru
    try {
        if (-not $process.WaitForExit(180000)) { throw "$Step timed out after 3 minutes" }
        if ($process.ExitCode -ne 0) { throw "$Step failed: $($process.ExitCode)" }
    } finally {
        $process.Dispose()
    }
}
function Assert-PersistentData {
    if ((Get-Content -LiteralPath $marker -Raw) -ne 'DO NOT DELETE') { throw 'Settings changed during install/update/uninstall' }
    if ((Get-Content -LiteralPath $recordingMarker -Raw) -ne 'TEST ORIGINAL') { throw 'Recording changed during install/update/uninstall' }
}
try {
    foreach ($cycle in @(1, 2)) {
        $args = @('/VERYSILENT','/SUPPRESSMSGBOXES','/NORESTART',("/DIR=" + '"' + $program + '"'))
        Invoke-TestInstaller $installer $args "$Edition install/upgrade #$cycle"
        $installed = Join-Path $program 'Jeyvo.exe'
        if (-not (Test-Path -LiteralPath $installed -PathType Leaf)) { throw "Missing installed $installed" }
        foreach ($tool in @('ffmpeg.exe', 'ffprobe.exe')) {
            $candidate = Join-Path $program $tool
            if ($Edition -eq 'bundled') {
                if (-not (Test-Path -LiteralPath $candidate -PathType Leaf)) { throw "Bundled installer missing $tool" }
                & $candidate -version | Out-Null
                if ($LASTEXITCODE -ne 0) { throw "Bundled $tool did not execute" }
            } elseif (Test-Path -LiteralPath $candidate) { throw "System installer unexpectedly includes $tool" }
        }
        Assert-PersistentData
    }
    if ($SwitchInstaller) {
        $second = (Resolve-Path $SwitchInstaller).Path
        $args = @('/VERYSILENT','/SUPPRESSMSGBOXES','/NORESTART',("/DIR=" + '"' + $program + '"'))
        Invoke-TestInstaller $second $args "Switch $Edition to $SwitchEdition"
        foreach ($tool in @('ffmpeg.exe', 'ffprobe.exe')) {
            $candidate = Join-Path $program $tool
            if ($SwitchEdition -eq 'bundled') {
                if (-not (Test-Path -LiteralPath $candidate -PathType Leaf)) { throw "Edition switch did not add $tool" }
            } elseif (Test-Path -LiteralPath $candidate) { throw "Edition switch did not remove $tool" }
        }
        Assert-PersistentData
    }
    $uninstaller = Join-Path $program 'unins000.exe'
    if (-not (Test-Path -LiteralPath $uninstaller -PathType Leaf)) { throw 'Missing Inno uninstaller' }
    Invoke-TestInstaller $uninstaller @('/VERYSILENT','/SUPPRESSMSGBOXES','/NORESTART') 'Uninstall'
    if (Test-Path -LiteralPath (Join-Path $program 'Jeyvo.exe')) { throw 'Jeyvo.exe not removed' }
    Assert-PersistentData
    Write-Host "PASS: $Edition native install, update, uninstall; data retained"
} finally {
    Remove-Item -LiteralPath $marker, $recordingMarker -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $root -Recurse -Force -ErrorAction SilentlyContinue
}
