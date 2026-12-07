param([switch]$StatusOnly, [switch]$ChooseCodex, [string]$ProjectRoot=$PSScriptRoot, [string]$InstanceID='legacy')
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'Bot-Registry.ps1')
Import-Module (Join-Path $PSHOME 'Modules\Microsoft.PowerShell.Security\Microsoft.PowerShell.Security.psd1') -ErrorAction Stop
$taskConfigPath = Join-Path $PSScriptRoot 'config.group-assistant.json'
$taskBinary = Join-Path $PSScriptRoot 'bin\group-assistant.exe'
if (-not (Test-Path -LiteralPath $taskBinary -PathType Leaf)) { throw 'Build group-assistant.exe first.' }
$taskContext = Get-BotContext $ProjectRoot $InstanceID
$taskBase = $taskContext.Base
$taskRuntime = $taskContext.Runtime
New-Item -ItemType Directory -Path $taskRuntime -Force | Out-Null
$taskLoginLock = Open-OperatorLock $taskRuntime 'operator.lock'
$taskLoginServiceLock = $null
$taskOtherLocks = [Collections.Generic.List[IDisposable]]::new()
$taskRegistryLock = $null
try {
$taskRegistryLock = Open-OperatorLock (Get-BotDataRoot $ProjectRoot) 'bots.lock'
$taskContext=Get-BotContext $ProjectRoot $InstanceID
$taskBase=$taskContext.Base
if($ChooseCodex -and $null -ne $taskBase.PSObject.Properties['SharedCodexPaths']){throw '请在桌面的共享 Codex 设置中选择程序。'}
$taskLoginServiceLock = Open-OperatorLock $taskRuntime 'service.lock'
foreach ($taskBot in (Get-BotRegistry $ProjectRoot).Bots) {
    if ($taskBot.ID -ceq $InstanceID) { continue }
    $taskOther = Get-BotContext $ProjectRoot $taskBot.ID
    if (Test-Path -LiteralPath $taskOther.Runtime) { $taskOtherLocks.Add((Open-OperatorLock $taskOther.Runtime 'service.lock')) }
}
$taskSetup = Read-OperatorSetup $taskContext.Settings $taskBase
if ($null -eq $taskSetup) { throw '请先保存该机器人的连接配置。' }
Assert-BotIsolation $ProjectRoot $taskContext $taskSetup
$taskConfig = Merge-OperatorPaths $taskBase $taskSetup
# Portable defaults may contain placeholder IDs. Login checks the saved roster.
$taskConfig.Owner = $taskSetup.Owner
$taskConfig.Groups = @($taskSetup.Groups | ForEach-Object ID)
$taskConfig.PSObject.Properties.Remove('Members')
$taskConfig.CodexCommand = Select-NativeCodex $taskConfig.CodexCommand -Choose:$ChooseCodex
if ($null -ne $taskSetup) {
    $taskSetup = $taskSetup | ConvertTo-Json -Depth 20 | ConvertFrom-Json
    if ($null -eq $taskSetup.PSObject.Properties['Paths']) { $taskSetup | Add-Member -NotePropertyName Paths -NotePropertyValue ([pscustomobject]@{}) }
    $taskSetup.Paths | Add-Member -NotePropertyName CodexCommand -NotePropertyValue $taskConfig.CodexCommand -Force
}
if ($null -ne $taskSetup) { Assert-OperatorPaths $taskBase $taskSetup }
if (-not (Test-NativeCodexPath $taskConfig.CodexCommand)) { throw 'Codex path unavailable. Select an existing native executable in the configuration menu first; no login started.' }
$taskCheckPath = Join-Path $taskRuntime ('.login-check-' + [guid]::NewGuid().ToString('N') + '.json')
try {
    New-Item -ItemType Directory -Path $taskRuntime -Force | Out-Null
    Write-PrivateJson $taskCheckPath $taskConfig
    & $taskBinary -config $taskCheckPath -check
    if ($LASTEXITCODE -ne 0) { throw 'Configuration check failed; no login started.' }
} finally { if (Test-Path -LiteralPath $taskCheckPath) { Remove-Item -LiteralPath $taskCheckPath } }
$taskLoginTemp = Join-Path $taskRuntime 'login-temp'
New-Item -ItemType Directory -Path $taskConfig.CodexHome,$taskLoginTemp -Force | Out-Null
$taskStart = [Diagnostics.ProcessStartInfo]::new()
$taskStart.FileName = $taskConfig.CodexCommand
$taskStart.UseShellExecute = $false
$taskStart.WorkingDirectory = $PSScriptRoot
$taskStart.Arguments = '-c windows.sandbox=mxc -c cli_auth_credentials_store="file" login'
if ($StatusOnly) { $taskStart.Arguments += ' status' } else { $taskStart.Arguments += ' --device-auth' }
$taskStart.EnvironmentVariables.Clear()
foreach ($taskKey in @(
    'PATH','PATHEXT','SYSTEMROOT','SYSTEMDRIVE','WINDIR','COMSPEC','USERPROFILE',
    'LOCALAPPDATA','APPDATA','PROGRAMFILES','PROGRAMFILES(X86)','PROGRAMW6432',
    'PROGRAMDATA','HOMEDRIVE','HOMEPATH','NO_PROXY','OS','NUMBER_OF_PROCESSORS','PROCESSOR_ARCHITECTURE'
)) {
    $taskValue = [Environment]::GetEnvironmentVariable($taskKey, 'Process')
    if ($null -ne $taskValue) { $taskStart.EnvironmentVariables[$taskKey] = $taskValue }
}
$taskStart.EnvironmentVariables['CODEX_HOME'] = $taskConfig.CodexHome
$taskStart.EnvironmentVariables['TEMP'] = $taskLoginTemp
$taskStart.EnvironmentVariables['TMP'] = $taskLoginTemp
Write-Output "Dedicated Codex home: $($taskConfig.CodexHome)"
Write-Output 'This only manages the dedicated login. It does not start group work or change system environment variables.'
$taskProcess = [Diagnostics.Process]::new()
$taskProcess.StartInfo = $taskStart
try {
    if (-not $taskProcess.Start()) { throw 'Could not start existing Codex.' }
    $taskProcess.WaitForExit()
    if ($taskProcess.ExitCode -ne 0) { throw 'Codex login/status failed. No group runtime was enabled.' }
} finally {
    $taskProcess.Dispose()
}
} finally {
    if ($null -ne $taskLoginServiceLock) { $taskLoginServiceLock.Dispose() }
    foreach ($taskOtherLock in $taskOtherLocks) { $taskOtherLock.Dispose() }
    if ($null -ne $taskRegistryLock) { $taskRegistryLock.Dispose() }
    $taskLoginLock.Dispose()
}
