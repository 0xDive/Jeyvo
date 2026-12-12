; One canonical per-user Windows installer. Build with build_installer.ps1.
#ifndef AppVersion
  #error AppVersion is required (derived from the Git release tag)
#endif
#ifndef Edition
  #error Edition is required: system or bundled
#endif
#if Edition != "system" && Edition != "bundled"
  #error Unsupported FFmpeg edition
#endif

[Setup]
AppId=Jeyvo
AppName=Jeyvo
AppVersion={#AppVersion}
DefaultDirName={localappdata}\Programs\Jeyvo
DefaultGroupName=Jeyvo
OutputDir=..\..\dist\installers
OutputBaseFilename=Jeyvo-{#AppVersion}-windows-amd64-{#Edition}-Setup
Compression=lzma2
LZMANumBlockThreads=2
SolidCompression=yes
PrivilegesRequired=lowest
UninstallDisplayIcon={app}\Jeyvo.exe
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
DisableProgramGroupPage=yes
CloseApplications=yes
RestartApplications=no

[Files]
Source: "..\..\dist\bin\Jeyvo.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\..\dist\installers\EDITION-{#Edition}.txt"; DestDir: "{app}"; DestName: "EDITION.txt"; Flags: ignoreversion
Source: "..\..\scripts\jeyvo-cli.cmd"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\..\internal\webui\static\tray.ico"; DestDir: "{app}"; DestName: "Jeyvo.ico"; Flags: ignoreversion
#if Edition == "bundled"
Source: "..\..\dist\third-party\windows-amd64\ffmpeg.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\..\dist\third-party\windows-amd64\ffprobe.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\..\dist\third-party\windows-amd64\THIRD_PARTY_FFMPEG_LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\..\dist\third-party\windows-amd64\THIRD_PARTY_FFMPEG_SOURCE.txt"; DestDir: "{app}"; Flags: ignoreversion
#endif

#if Edition == "system"
[InstallDelete]
; Removing an older bundled edition must not leave stale FFmpeg executables.
Type: files; Name: "{app}\ffmpeg.exe"
Type: files; Name: "{app}\ffprobe.exe"
Type: files; Name: "{app}\THIRD_PARTY_FFMPEG_LICENSE.txt"
Type: files; Name: "{app}\THIRD_PARTY_FFMPEG_SOURCE.txt"
#endif

[Icons]
Name: "{autoprograms}\Jeyvo"; Filename: "{app}\Jeyvo.exe"; IconFilename: "{app}\Jeyvo.ico"
Name: "{autodesktop}\Jeyvo"; Filename: "{app}\Jeyvo.exe"; IconFilename: "{app}\Jeyvo.ico"; Tasks: desktopicon

[Tasks]
Name: "desktopicon"; Description: "Create desktop shortcut"; Flags: unchecked
Name: "autostart"; Description: "Start with Windows"; Flags: unchecked
; Hidden from interactive setup; selected only by the in-app updater.
Name: "restartafterupdate"; Description: "Restart after unattended upgrade"; Flags: unchecked; Check: IsSilentUpdate

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "Jeyvo"; ValueData: """{app}\Jeyvo.exe"""; Tasks: autostart; Flags: uninsdeletevalue

[Run]
Filename: "{app}\Jeyvo.exe"; Description: "Launch Jeyvo"; Flags: nowait postinstall skipifsilent
; Silent unattended upgrades restart the server only after the installer finishes.
Filename: "{app}\Jeyvo.exe"; Flags: nowait skipifnotsilent runhidden; Tasks: restartafterupdate

[Code]
function IsSilentUpdate(): Boolean;
begin
  Result := WizardSilent;
end;
