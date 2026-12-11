[CmdletBinding()]
param([ValidateSet('system', 'bundled')][string]$Edition = 'system')
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
$version = (& python (Join-Path $root 'scripts/version.py') --release)
if ($LASTEXITCODE -ne 0 -or $version -notmatch '^\d+\.\d+\.\d+$') { throw 'A clean Git checkout at exactly one vMAJOR.MINOR.PATCH tag is required' }
$program = Join-Path $root 'dist/bin/Jeyvo.exe'
if (-not (Test-Path -LiteralPath $program -PathType Leaf)) { throw "Missing build: $program" }
$bundled = Join-Path $root 'dist/third-party/windows-amd64'
if ($Edition -eq 'bundled') {
    foreach ($file in @('ffmpeg.exe', 'ffprobe.exe', 'THIRD_PARTY_FFMPEG_LICENSE.txt', 'THIRD_PARTY_FFMPEG_SOURCE.txt')) {
        if (-not (Test-Path -LiteralPath (Join-Path $bundled $file) -PathType Leaf)) {
            throw "Missing bundled FFmpeg dependency: $file. First run package_release.py --edition bundled."
        }
    }
}
$installers = Join-Path $root 'dist/installers'
New-Item -ItemType Directory -Force $installers | Out-Null
[System.IO.File]::WriteAllText((Join-Path $installers "EDITION-$Edition.txt"), "$Edition`n", (New-Object System.Text.UTF8Encoding($false)))
$command = Get-Command 'ISCC.exe' -ErrorAction SilentlyContinue
$iscc = if ($command) { $command.Source } else { $null }
if (-not $iscc) {
    $programFiles = ${env:ProgramFiles(x86)}
    if (-not $programFiles) { $programFiles = $env:ProgramFiles }
    foreach ($versionDir in @('Inno Setup 7', 'Inno Setup 6')) {
        $candidate = Join-Path $programFiles ($versionDir + '/ISCC.exe')
        if (Test-Path -LiteralPath $candidate -PathType Leaf) { $iscc = $candidate; break }
    }
}
if (-not $iscc) { throw 'Install Inno Setup or add ISCC.exe to PATH.' }
& $iscc "/DAppVersion=$version" "/DEdition=$Edition" (Join-Path $PSScriptRoot 'Jeyvo.iss')
if ($LASTEXITCODE -ne 0) { throw "ISCC failed: exit code $LASTEXITCODE" }
Write-Host "Jeyvo $version ($Edition) installer created in dist/installers"
