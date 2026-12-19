; Per-user installer for tenkyu. Built by packaging/build.ps1 -Target installer.
; AppVersion, SourceExe and OutputDir are passed with /D from build.ps1.

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif
#ifndef SourceExe
  #define SourceExe "..\build\tenkyu.exe"
#endif
#ifndef OutputDir
  #define OutputDir "..\dist"
#endif

[Setup]
AppId={{508D61AF-57BA-4ABC-8304-FD698C8532BC}
AppName=tenkyu
AppVersion={#AppVersion}
AppVerName=tenkyu {#AppVersion}
DefaultDirName={autopf}\tenkyu
DefaultGroupName=tenkyu
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0.22000
OutputDir={#OutputDir}
OutputBaseFilename=tenkyu-{#AppVersion}-setup
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
SetupIconFile=windows\icon.ico
UninstallDisplayIcon={app}\tenkyu.exe
CloseApplications=yes

[Languages]
Name: "japanese"; MessagesFile: "compiler:Languages\Japanese.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "{#SourceExe}"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\tenkyu"; Filename: "{app}\tenkyu.exe"
Name: "{autodesktop}\tenkyu"; Filename: "{app}\tenkyu.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\tenkyu.exe"; Description: "{cm:LaunchProgram,tenkyu}"; Flags: nowait postinstall skipifsilent
