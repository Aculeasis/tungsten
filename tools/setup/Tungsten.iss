[Setup]
AppId={{774ED71C-3468-4315-98FD-29E093FDE004}
AppName=Tungsten
AppVersion={#ProductVersion}
AppPublisher=Aculeasis
VersionInfoVersion={#NumericVersion}
VersionInfoProductVersion={#NumericVersion}
VersionInfoProductTextVersion={#ProductVersion}
DefaultDirName={commonpf64}\Tungsten
DisableDirPage=auto
UsePreviousAppDir=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64os
ArchitecturesInstallIn64BitMode=x64os
MinVersion=10.0.22000
SetupIconFile={#SetupIcon}
UninstallDisplayIcon={app}\Tungsten.exe
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
SetupMutex=Global\Tungsten.Setup
CloseApplications=no
RestartApplications=no
DisableProgramGroupPage=yes
AllowCancelDuringInstall=no
ChangesAssociations=no

[Languages]
Name: "en"; MessagesFile: "compiler:Default.isl"
Name: "ru"; MessagesFile: "compiler:Languages\Russian.isl"

[CustomMessages]
en.Busy=Exit Tungsten from the system tray to continue.
ru.Busy=Для продолжения закройте Tungsten через меню в трее.
en.Privileged=Cannot install the Windows service. Check the owner and folder permissions. Error %1.
ru.Privileged=Не удалось установить службу Windows. Проверьте владельца и права доступа к папке. Код %1.
en.RemoveFailed=Cannot remove the Windows service. Error %1.
ru.RemoveFailed=Не удалось удалить службу Windows. Код %1.
en.Purge=Also permanently delete all Tungsten profiles and connection settings on this computer?
ru.Purge=Безвозвратно удалить также все профили и настройки подключений Tungsten на этом компьютере?
en.PurgeIncomplete=The Windows service was removed. Some profiles or settings may remain. Check this folder as an administrator.
ru.PurgeIncomplete=Служба Windows удалена. Часть профилей или настроек могла остаться на диске. Проверьте эту папку с правами администратора.
en.PurgeBlocked=Uninstall stopped before deleting profiles. Close any files open in this folder, check access permissions and try again.
ru.PurgeBlocked=Удаление остановлено. Профили сохранены. Закройте открытые файлы в этой папке, проверьте права доступа и повторите попытку.
en.Unsafe=Choose an empty local folder protected from changes by other users, for example Program Files\Tungsten.
ru.Unsafe=Выберите пустую локальную папку, защищённую от изменений другими пользователями, например Program Files\Tungsten.
en.Downgrade=A newer version of the Tungsten service is already installed. Use the same or a newer version of Setup.
ru.Downgrade=Уже установлена более новая версия службы Tungsten. Используйте установщик той же или более новой версии.
en.WrongOwner=The Tungsten profile store belongs to another Windows account.
ru.WrongOwner=Хранилище профилей Tungsten принадлежит другой учётной записи Windows.
en.OtherFolder=Tungsten is already installed in a different folder. Update it in the existing location.
ru.OtherFolder=Tungsten уже установлен в другой папке. Обновите программу в той же папке.
en.Recovery=Rollback did not finish. Previous files were retained. Ask an administrator to inspect them before retrying.
ru.Recovery=Откат не завершён. Сохранены предыдущие файлы. Перед повтором попросите администратора проверить их.
en.Warning=Installation restarts the Windows service. Active tunnels will disconnect and traffic may go directly through Windows.
ru.Warning=Установка перезапустит службу Windows. Туннели отключатся, и трафик может пойти напрямую.

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "{#Package}\TungstenMaintenance.exe"; Flags: dontcopy
Source: "{#Package}\TungstenService.exe"; Flags: dontcopy
Source: "{#Package}\package-manifest.json"; Flags: dontcopy
Source: "{#Package}\WinDivert.dll"; Flags: dontcopy
Source: "{#Package}\WinDivert64.sys"; Flags: dontcopy
Source: "{#Package}\Tungsten.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Package}\TungstenMaintenance.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Package}\licenses\*.txt"; DestDir: "{app}\licenses"; Flags: ignoreversion
Source: "{#Package}\Test-*.yaml"; DestDir: "{app}"; Flags: ignoreversion
Source: "setup.marker"; DestDir: "{app}"; Flags: ignoreversion; AfterInstall: InstallService

[Icons]
Name: "{commonprograms}\Tungsten"; Filename: "{app}\Tungsten.exe"
Name: "{commondesktop}\Tungsten"; Filename: "{app}\Tungsten.exe"; Tasks: desktopicon

[UninstallDelete]
Type: dirifempty; Name: "{app}"

[Run]
Filename: "{app}\Tungsten.exe"; Description: "{cm:LaunchProgram,Tungsten}"; Flags: postinstall nowait skipifsilent runasoriginaluser
Filename: "{app}\Tungsten.exe"; Flags: nowait runasoriginaluser; Check: IsUpdate

[Code]
const
  PurgePrefix = 'Tungsten.backup.';
  PurgeIncompleteCode = 8;
  PurgeBlockedCode = 9;

var
  UpdateEvent: String;
  Extracted: Boolean;

function OpenEvent(Access: Cardinal; Inherit: Boolean; Name: String): THandle;
  external 'OpenEventW@kernel32.dll stdcall';
function SetEvent(Event: THandle): Boolean;
  external 'SetEvent@kernel32.dll stdcall';
function CloseHandle(Handle: THandle): Boolean;
  external 'CloseHandle@kernel32.dll stdcall';

function IsUpdate: Boolean;
begin
  Result := UpdateEvent <> '';
end;

function ClientOpen: Boolean;
begin
  Result := CheckForMutexes('Local\Tungsten.Client');
end;

function InitializeSetup: Boolean;
var
  Event: THandle;
  I: Integer;
begin
  Result := False;
  UpdateEvent := ExpandConstant('{param:UPDATE|}');
  if IsUpdate then begin
    if (Length(UpdateEvent) <> 48) or (Pos('Tungsten.Update.', UpdateEvent) <> 1) then Exit;
    Event := OpenEvent(2, False, UpdateEvent);
    if Event = 0 then Exit;
    Result := SetEvent(Event);
    CloseHandle(Event);
    if not Result then Exit;
    for I := 1 to 200 do begin
      if not ClientOpen then Break;
      Sleep(100);
    end;
  end;
  Result := True;
end;

function PurgeFolder(const Output: TExecOutput): String;
var
  Name: String;
  I: Integer;
begin
  Result := ExpandConstant('{commonappdata}\') + PurgePrefix + '*';
  if Output.Error or (GetArrayLength(Output.StdOut) <> 1) then Exit;
  Name := Output.StdOut[0];
  if (Length(Name) <> Length(PurgePrefix) + 32) or (Pos(PurgePrefix, Name) <> 1) then Exit;
  for I := Length(PurgePrefix) + 1 to Length(Name) do
    if Pos(Name[I], '0123456789abcdef') = 0 then Exit;
  Result := ExpandConstant('{commonappdata}\') + Name;
end;

function Maintenance(Helper, Action: String): Integer;
var
  Code: Integer;
  Params: String;
  Output: TExecOutput;
begin
  Result := -1;
  Params := Action + ' "' + ExpandConstant('{app}') + '"';
  if Action = 'purge' then begin
    if not ExecAndCaptureOutput(Helper, Params, ExtractFileDir(Helper), SW_HIDE,
        ewWaitUntilTerminated, Code, Output) then Exit;
    if Code = PurgeBlockedCode then begin
      SuppressibleMsgBox(CustomMessage('PurgeBlocked') + #13#10#13#10 +
        ExpandConstant('{commonappdata}\Tungsten'), mbError, MB_OK, IDOK);
      Abort;
    end;
    if Code = PurgeIncompleteCode then begin
      { The service is already gone. Let Setup finish removing the client. }
      SuppressibleMsgBox(CustomMessage('PurgeIncomplete') + #13#10#13#10 +
        PurgeFolder(Output), mbError, MB_OK, IDOK);
      Result := 0;
      Exit;
    end;
  end else if not Exec(Helper, Params, ExtractFileDir(Helper), SW_HIDE,
      ewWaitUntilTerminated, Code) then Exit;
  Result := Code;
end;

function InstallError(Code: Integer): String;
begin
  case Code of
    2: Result := CustomMessage('WrongOwner');
    3: Result := CustomMessage('OtherFolder');
    4: Result := CustomMessage('Downgrade');
    5: Result := CustomMessage('Recovery');
    6: Result := CustomMessage('Busy');
    else Result := FmtMessage(CustomMessage('Privileged'), [IntToStr(Code)]);
  end;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
begin
  Result := '';
  if ClientOpen then begin
    Result := CustomMessage('Busy');
    Exit;
  end;
  if not Extracted then begin
    ExtractTemporaryFile('TungstenMaintenance.exe');
    ExtractTemporaryFile('TungstenService.exe');
    ExtractTemporaryFile('package-manifest.json');
    ExtractTemporaryFile('WinDivert.dll');
    ExtractTemporaryFile('WinDivert64.sys');
    Extracted := True;
  end;
  Code := Maintenance(ExpandConstant('{tmp}\TungstenMaintenance.exe'), 'prepare');
  if Code = 7 then Result := CustomMessage('Unsafe')
  else if Code <> 0 then Result := InstallError(Code);
end;

procedure InstallService;
var
  Code: Integer;
begin
  Code := Maintenance(ExpandConstant('{tmp}\TungstenMaintenance.exe'), 'setup');
  if Code <> 0 then RaiseException(InstallError(Code));
end;

function UpdateReadyMemo(Space, NewLine, UserInfo, DirInfo, TypeInfo, Components, Group, Tasks: String): String;
begin
  Result := DirInfo + NewLine + Tasks + NewLine + CustomMessage('Warning');
end;

function InitializeUninstall: Boolean;
begin
  Result := not ClientOpen;
  if not Result then SuppressibleMsgBox(CustomMessage('Busy'), mbError, MB_OK, IDOK);
end;

procedure CurUninstallStepChanged(Step: TUninstallStep);
var
  Action: String;
  Code: Integer;
begin
  if Step = usUninstall then begin
    Action := 'uninstall';
    if SuppressibleMsgBox(CustomMessage('Purge'), mbConfirmation, MB_YESNO or MB_DEFBUTTON2, IDNO) = IDYES then
      Action := 'purge';
    Code := Maintenance(ExpandConstant('{app}\TungstenMaintenance.exe'), Action);
    if Code = 5 then RaiseException(CustomMessage('Recovery'));
    if Code <> 0 then RaiseException(FmtMessage(CustomMessage('RemoveFailed'), [IntToStr(Code)]));
  end;
end;
