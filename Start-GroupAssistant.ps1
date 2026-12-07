param([switch]$Configure, [switch]$ChooseCodex, [string]$InstanceID='legacy')
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'Bot-Registry.ps1')
$taskBinary = Join-Path $PSScriptRoot 'bin\group-assistant.exe'
$taskContext = Get-BotContext $PSScriptRoot $InstanceID
$taskDirectory = $taskContext.Runtime
$taskSetupPath = $taskContext.Settings
$taskLock = $null
try {
    if (-not (Test-Path -LiteralPath $taskBinary -PathType Leaf)) { throw '请先使用已有 build.ps1 构建。' }
    New-Item -ItemType Directory -Path $taskDirectory -Force | Out-Null
    try { $taskLock = [IO.File]::Open((Join-Path $taskDirectory 'launcher.lock'), 'OpenOrCreate', 'ReadWrite', 'None') }
    catch { throw '另一个终端正在配置或运行同序。请先退出该终端。' }
    $taskContext=Get-BotContext $PSScriptRoot $InstanceID
    $taskBase = $taskContext.Base
    $taskSnapshot = Read-OperatorSnapshot $taskSetupPath $taskBase
    $taskSetup = $taskSnapshot.Setup
    $taskSetupVersion = $taskSnapshot.Version
    $taskRequestedAgent = Get-SetupAgent (Merge-BotPendingSettings $taskContext $taskSetup)
    if ($taskRequestedAgent -cne 'agy') {
        if (-not $Configure) {
            $taskRepair=Repair-SharedCodexPath $PSScriptRoot $taskBinary
            if($taskRepair.State -notin @('ready','repaired')){throw $taskRepair.Message}
            if($taskRepair.Message){Write-Host $taskRepair.Message}
            $taskContext=Get-BotContext $PSScriptRoot $InstanceID
            $taskBase=$taskContext.Base
        }
        if($ChooseCodex -and $null -ne $taskBase.PSObject.Properties['SharedCodexPaths']){throw '请在桌面的共享 Codex 设置中选择程序。'}
        if ($InstanceID -cne 'legacy' -and ($ChooseCodex -or -not (Test-NativeCodexPath $taskBase.CodexCommand))) { throw '请在桌面的共享 Codex 设置中选择有效程序。' }
    }
    if ($null -eq $taskSetup) {
        if($taskContext.Platform -cne 'wecom'){throw '请先在桌面连接配置中填写应用凭据、管理员和群 ID。'}
        if ($Configure) { Write-Host '首次配置：仅保存，不连接群。' }
        else { Write-Host '首次配置：确认 SAVE 后将直接启动正式服务；取消则不连接群。' }
        $taskDraft = New-OperatorSetup $taskBase -SharedCodex:($InstanceID -cne 'legacy')
        if ($InstanceID -cne 'legacy') { $taskDraft | Add-Member -NotePropertyName InstanceID -NotePropertyValue $InstanceID }
        $taskAccountLock = Open-BotBindingLock (Get-BotDataRoot $PSScriptRoot) $taskContext.Platform $taskDraft.BotID
        try {
            Assert-BotIsolation $PSScriptRoot $taskContext $taskDraft
            if (-not (Save-OperatorSetup $taskSetupPath $taskDraft $taskBase $taskBinary -ExpectedVersion $taskSetupVersion)) { return }
        } finally { $taskAccountLock.Dispose() }
        $taskSetup = $taskDraft
    }
    if (-not $Configure) {
        # Service reloads the latest settings under the configuration lock.
        # No startup menu, automatic restart or retry after the process exits.
        Apply-BotPendingSettings $PSScriptRoot $taskContext $taskBinary
        $taskSetup=Read-OperatorSetup $taskSetupPath $taskBase
        Assert-BotIsolation $PSScriptRoot $taskContext $taskSetup
        Start-OperatorService $taskBinary $taskBase $taskSetup $taskDirectory -Mode Formal -ChooseCodex:$ChooseCodex -SettingsPath $taskSetupPath -WeComOnly -LogDirectory $taskContext.Logs
        return
    }
    while ($true) {
        $taskSnapshot = Read-OperatorSnapshot $taskSetupPath $taskBase
        $taskSetup = $taskSnapshot.Setup
        $taskSetupVersion = $taskSnapshot.Version
        Write-Host "`n2 配置管理；3 查看配置摘要；0 退出（此入口不会启动服务）"
        try {
            $taskChoice = Read-SetupText '请选择'
            switch ($taskChoice) {
                '0' { return }
                '2' {
                    $taskDraft = Edit-OperatorSetup $taskSetup $taskBase -SharedCodex:($InstanceID -cne 'legacy')
                    if ($null -eq $taskDraft) { continue }
                    $taskAccountLock = Open-BotBindingLock (Get-BotDataRoot $PSScriptRoot) $taskContext.Platform $taskDraft.BotID
                    try {
                        Assert-BotIsolation $PSScriptRoot $taskContext $taskDraft
                        if (Save-OperatorSetup $taskSetupPath $taskDraft $taskBase $taskBinary -ExpectedVersion $taskSetupVersion) { $taskSetup = $taskDraft }
                    } finally { $taskAccountLock.Dispose() }
                }
                '3' { Show-OperatorSetup $taskSetup $taskBase }
                default { Write-Host '无效选项。' }
            }
        } catch { Write-Host $_.Exception.Message }
    }
} catch {
    throw ($_.Exception.Message + ' 配置入口：Configure-GroupAssistant.ps1；未自动修复或重新启动。')
} finally { if ($null -ne $taskLock) { $taskLock.Dispose() } }
