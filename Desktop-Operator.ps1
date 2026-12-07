param([ValidateSet('read','save','bind','launch','login','bots','create','rename','remove-check','remove','restore','delete-preview','delete','codex-read','codex-save','codex-recover','claude-read','claude-save','chat-models')][string]$Action='read',[string]$ProjectRoot=$PSScriptRoot,[string]$InstanceID='legacy')
$ErrorActionPreference='Stop'
$ProgressPreference='SilentlyContinue'
[Console]::InputEncoding=[Text.UTF8Encoding]::new($false)
[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)
$OutputEncoding=[Text.UTF8Encoding]::new($false)
. (Join-Path $PSScriptRoot 'Bot-Registry.ps1')
$taskBinary=Join-Path $ProjectRoot 'bin\group-assistant.exe'
function Get-DesktopSnapshot {
    if(-not(Test-Path -LiteralPath $taskSettings -PathType Leaf)){return [pscustomobject]@{Setup=$null;Version='';DiskVersion='';Pending=$false}}
    $taskBytes=[IO.File]::ReadAllBytes($taskSettings)
    if($taskBytes.Length -gt 262144){throw '设置文件过大。'}
    $taskValue=[Text.Encoding]::UTF8.GetString($taskBytes)|ConvertFrom-Json
    Assert-OperatorSetup $taskValue $taskBase
    $taskHasher=[Security.Cryptography.SHA256]::Create()
    try{$taskVersion=([BitConverter]::ToString($taskHasher.ComputeHash($taskBytes))).Replace('-','').ToLowerInvariant()}finally{$taskHasher.Dispose()}
    $taskDiskVersion=$taskVersion
    $taskPendingPath=Join-Path $taskRuntime 'next-config.json'
    $taskPending=Test-Path -LiteralPath $taskPendingPath
    if($taskPending){
        # Data and version must describe the same bytes even if another window
        # atomically replaces the pending file during this read.
        $taskPendingBytes=[IO.File]::ReadAllBytes($taskPendingPath)
        $taskValue=Merge-BotPendingSettings $taskContext $taskValue $taskPendingBytes
        $taskHasher=[Security.Cryptography.SHA256]::Create()
        try{$taskVersion+='-'+([BitConverter]::ToString($taskHasher.ComputeHash($taskPendingBytes))).Replace('-','').ToLowerInvariant()}finally{$taskHasher.Dispose()}
    }
    return [pscustomobject]@{Setup=$taskValue;Version=$taskVersion;DiskVersion=$taskDiskVersion;Pending=$taskPending}
}
function Get-DesktopWeComChat($Context, $Setup) {
    $defaultCLI = @(
        (Join-Path $ProjectRoot 'tools\wecom-cli.exe'),
        (Join-Path $ProjectRoot 'validation\wecom-cli\node_modules\@wecom\cli-win32-x64\bin\wecom-cli.exe')
    ) | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
    $display = [ordered]@{CLIPath=[string]$defaultCLI;CLIConfigDir=(Join-Path $Context.Runtime 'wecom-cli');ReadTimeZone='Asia/Shanghai';Model='';Effort='';Agent='';Groups=@()}
    $saved = $null
    if ($null -ne $Setup -and $null -ne $Setup.PSObject.Properties['WeComChat']) {
        $saved = Convert-WeComChatSetup $Setup.WeComChat
    } elseif ($null -ne $Setup -and $null -ne $Context.Base.PSObject.Properties['WeComChat'] -and $null -ne $Context.Base.WeComChat -and $Context.Base.WeComChat.BotID -ceq $Setup.BotID) {
        $saved = Convert-WeComChatSetup $Context.Base.WeComChat
    }
    if ($null -ne $saved) {
        foreach ($key in @('CLIPath','CLIConfigDir','ReadTimeZone','Model','Effort','Agent')) { if ($saved.$key) { $display[$key] = [string]$saved.$key } }
        $enrolled = @($Setup.Groups | ForEach-Object ID)
        $display.Groups = @($saved.Groups | Where-Object { $enrolled -ccontains $_.Group })
    }
    return [pscustomobject]$display
}

function Set-DesktopWeComChat($Setup, $Request) {
    if ($null -eq $Request.PSObject.Properties['Groups'] -or $null -ne $Request.PSObject.Properties['ProtectedTextKey']) { throw '读群设置字段无效。' }
    $enrolled = @($Setup.Groups | ForEach-Object ID)
    foreach ($group in $Request.Groups) {
        if ($enrolled -cnotcontains $group.Group) { throw '请先登记读群对应的目标群。' }
    }
    if ($Request.Model -and $Request.Agent -cne (Get-SetupAgent $Setup)) { throw '接话模型和当前连接不匹配。' }
    $Setup | Add-Member -NotePropertyName WeComChat -NotePropertyValue $Request -Force
}
function Invoke-DesktopBinding($Request) {
    $platform=$taskContext.Platform
    foreach($field in @('BotID','Secret','Code','RobotCode')){
        if($null -eq $Request.PSObject.Properties[$field] -or $Request.$field -isnot [string]){throw '绑定请求无效。'}
    }
    Assert-SetupID $Request.BotID
    if([string]::IsNullOrWhiteSpace($Request.Secret) -or $Request.Secret.Length -gt 4096 -or $Request.Secret -match '[\x00\r\n]'){throw '机器人凭据无效。'}
    if($Request.Code -cnotmatch '\A[0-9A-F]{8}\z' -or $Request.RobotCode.Length -gt 128 -or $Request.RobotCode -match '[\x00-\x20\x7f]'){throw '绑定请求无效。'}
    if($platform -ceq 'qq'){$null=ConvertTo-QQScope $Request.BotID 'group'}
    if($platform -cin @('feishu','dingtalk')){$null=ConvertTo-AppScope $platform $Request.BotID 'group'}
    $root=Get-BotDataRoot $ProjectRoot
    $lease=$null
    $launcher=$null
    try {
        $registryLock=Open-OperatorLock $root 'bots.lock'
        try {
            $context=Get-BotContext $ProjectRoot $InstanceID
            if(Test-Path -LiteralPath $context.Settings){throw '机器人已完成首次配置，请刷新。'}
            try{$lease=Open-BotBindingLock $root $platform $Request.BotID}
            catch{
                if($platform -cnotin @('dingtalk','feishu')){throw}
                return ([pscustomobject]@{Success=$false;Code='BindingBusy'}|ConvertTo-Json -Compress)
            }
            if(Test-Path -LiteralPath $context.Runtime){$launcher=Open-OperatorLock $context.Runtime 'launcher.lock'}
            Assert-BotIsolation $ProjectRoot $context ([pscustomobject]@{InstanceID=$InstanceID;Platform=$platform;BotID=$Request.BotID})
        } finally {$registryLock.Dispose()}
        $start=[Diagnostics.ProcessStartInfo]::new($taskBinary,('-bind-platform '+$platform))
        $start.WorkingDirectory=$ProjectRoot
        $start.UseShellExecute=$false
        $start.CreateNoWindow=$true
        $start.RedirectStandardOutput=$true
        $start.RedirectStandardError=$true
        $start.StandardOutputEncoding=[Text.UTF8Encoding]::new($false)
        $start.EnvironmentVariables['CC_GROUP_BOT_ID']=$Request.BotID
        $start.EnvironmentVariables['CC_GROUP_BOT_SECRET']=$Request.Secret
        $start.EnvironmentVariables['CC_GROUP_ROBOT_CODE']=$Request.RobotCode
        $start.EnvironmentVariables['CC_GROUP_BIND_CODE']=$Request.Code
        $reportReady=$platform -cin @('dingtalk','feishu') -and $null -ne $Request.PSObject.Properties['ReportReady'] -and $Request.ReportReady -is [bool] -and $Request.ReportReady
        $start.EnvironmentVariables.Remove('CC_GROUP_BIND_REPORT_READY')
        if($reportReady){$start.EnvironmentVariables['CC_GROUP_BIND_REPORT_READY']='1'}
        $process=[Diagnostics.Process]::Start($start)
        try {
            $drain=$process.StandardError.BaseStream.CopyToAsync([IO.Stream]::Null)
            if($reportReady){
                $firstLine=$process.StandardOutput.ReadLine()
                if($firstLine -ceq '{"Ready":true}'){
                    [Console]::WriteLine($firstLine)
                    [Console]::Out.Flush()
                    $firstLine=''
                }
            }else{$firstLine=''}
            $output=$process.StandardOutput.ReadToEndAsync()
            $process.WaitForExit()
            $null=$drain.GetAwaiter().GetResult()
            if($process.ExitCode -ne 0){throw '机器人身份查询连接失败。'}
            return ($firstLine+$output.GetAwaiter().GetResult())
        } finally {$process.Dispose()}
    } finally {
        if($null -ne $launcher){$launcher.Dispose()}
        if($null -ne $lease){$lease.Dispose()}
    }
}
try {
    & $taskBinary -check-local-client 1>$null 2>$null
    if($LASTEXITCODE -ne 0){throw '当前进程不满足本机管理员控制边界，拒绝读取或修改设置。'}
    # Hosted Windows PowerShell can load the utility cmdlets without its
    # script functions. Load the already-installed manifest explicitly so the
    # original save path has Get-FileHash; no module installation/config change.
    Import-Module (Join-Path $PSHOME 'Modules\Microsoft.PowerShell.Utility\Microsoft.PowerShell.Utility.psd1') -ErrorAction Stop
    Import-Module (Join-Path $PSHOME 'Modules\Microsoft.PowerShell.Security\Microsoft.PowerShell.Security.psd1') -ErrorAction Stop
    if($Action -eq 'codex-recover'){
        Repair-SharedCodexPath $ProjectRoot $taskBinary|ConvertTo-Json -Depth 5 -Compress
        return
    }
    if($Action -in @('remove-check','remove','restore','delete-preview','delete')){
        if($Action -eq 'delete-preview'){
            [pscustomobject]@{Success=$true;Plan=(Get-BotDeletionPlan $ProjectRoot $InstanceID)}|ConvertTo-Json -Depth 10 -Compress
        }elseif($Action -eq 'delete'){
            $taskInput=[Console]::In.ReadToEnd().TrimStart([char]0xfeff)
            if([Text.Encoding]::UTF8.GetByteCount($taskInput) -gt 16384){throw '请求过大。'}
            Remove-BotPermanently $ProjectRoot $InstanceID ($taskInput|ConvertFrom-Json)|ConvertTo-Json -Depth 10 -Compress
        }elseif($Action -eq 'remove-check'){
            Set-BotRemoved $ProjectRoot $InstanceID -CheckOnly
            [pscustomobject]@{Success=$true}|ConvertTo-Json -Compress
        }else{
            Set-BotRemoved $ProjectRoot $InstanceID -Restore:($Action -eq 'restore')
            [pscustomobject]@{Success=$true;Message=$(if($Action -eq 'restore'){'已恢复机器人；未启动。'}else{'已移除机器人，数据保留。'})}|ConvertTo-Json -Compress
        }
        return
    }
    if($Action -in @('claude-read','claude-save')){
        if($Action -eq 'claude-save'){
            $inputText=[Console]::In.ReadToEnd()
            if($inputText.Length -gt 16384){throw '共享 Claude 设置过大。'}
            Save-SharedClaudeSettings $ProjectRoot ($inputText|ConvertFrom-Json) $taskBinary
        }
        $shared=Read-SharedClaudeSnapshot $ProjectRoot
        [pscustomobject]@{Success=$true;Version=$shared.Version;Paths=$shared.Paths;Message='共享 Claude 设置已读取。'}|ConvertTo-Json -Depth 5 -Compress
        return
    }
    if($Action -in @('codex-read','codex-save')){
        if($Action -eq 'codex-save'){
            $taskInput=[Console]::In.ReadToEnd().TrimStart([char]0xfeff)
            if([Text.Encoding]::UTF8.GetByteCount($taskInput) -gt 16384){throw '请求过大。'}
            Save-SharedCodexSettings $ProjectRoot ($taskInput|ConvertFrom-Json) $taskBinary
        }
        $taskShared=Read-SharedCodexSnapshot $ProjectRoot
        [pscustomobject]@{Success=$true;Version=$taskShared.Version;Paths=$taskShared.Paths;Message='共享 Codex 设置已保存；登录状态未改变。'}|ConvertTo-Json -Depth 5 -Compress
        return
    }
    if($Action -eq 'bots') {
        $taskRegistry=Get-BotRegistry $ProjectRoot
        $taskBots=@($taskRegistry.Bots | ForEach-Object {
            $context=Get-BotContext $ProjectRoot $_.ID
            $agent=$_.Agent
            try{$agent=Get-SetupAgent (Read-OperatorSetup $context.Settings $context.Base)}catch{Write-Verbose '机器人 Agent 无法读取。'}
            [pscustomobject]@{ID=$_.ID;Name=$_.Name;Platform=$_.Platform;Agent=$agent;Settings=$context.Settings;Configured=(Test-Path -LiteralPath $context.Settings -PathType Leaf)}
        })
        $taskRemoved=@($taskRegistry.RemovedBots|ForEach-Object{[pscustomobject]@{ID=$_.ID;Name=$_.Name;Platform=$_.Platform;Agent=$_.Agent;DeleteStarted=($null -ne $_.PSObject.Properties['DeleteStarted'] -and $_.DeleteStarted)}})
        [pscustomobject]@{Success=$true;Bots=$taskBots;RemovedBots=$taskRemoved}|ConvertTo-Json -Depth 8 -Compress
        return
    }
    if($Action -in @('create','rename')) {
        $taskInput=[Console]::In.ReadToEnd().TrimStart([char]0xfeff)
        if([Text.Encoding]::UTF8.GetByteCount($taskInput) -gt 65536){throw '请求过大。'}
        $taskRequest=$taskInput|ConvertFrom-Json
        foreach($taskProperty in $taskRequest.PSObject.Properties){if($taskProperty.Name -notin @('Name','Platform') -or ($Action -eq 'rename' -and $taskProperty.Name -ceq 'Platform')){throw '不支持的设置字段。'}}
            $taskPlatform=if($null -ne $taskRequest.PSObject.Properties['Platform']){[string]$taskRequest.Platform}else{'wecom'}
            $taskCreated=Update-BotRegistry $ProjectRoot $InstanceID $taskRequest.Name -Create:($Action -eq 'create') -Platform $taskPlatform
            [pscustomobject]@{Success=$true;ID=$taskCreated.ID;Message='机器人已保存；尚未启动或连接。'}|ConvertTo-Json -Compress
        return
    }
    $taskContext=Get-BotContext $ProjectRoot $InstanceID
    $taskRuntime=$taskContext.Runtime
    $taskSettings=$taskContext.Settings
    $taskBase=$taskContext.Base
    $taskSnapshot=Get-DesktopSnapshot
    if($Action -eq 'launch' -and (Get-SetupAgent $taskSnapshot.Setup) -cne 'agy'){
        $taskRepair=Repair-SharedCodexPath $ProjectRoot $taskBinary
        if($taskRepair.State -notin @('ready','repaired')){throw $taskRepair.Message}
    }
    if($Action -eq 'bind'){
        $taskInput=[Console]::In.ReadToEnd().TrimStart([char]0xfeff)
        if([Text.Encoding]::UTF8.GetByteCount($taskInput) -gt 16384){throw '绑定请求过大。'}
        Invoke-DesktopBinding ($taskInput|ConvertFrom-Json)
        return
    }
    if($Action -eq 'chat-models'){
        if($taskContext.Platform -cne 'wecom'){throw '读群模型仅用于企业微信。'}
        $taskInput=[Console]::In.ReadToEnd().TrimStart([char]0xfeff)
        if([Text.Encoding]::UTF8.GetByteCount($taskInput) -gt 4096){throw '请求过大。'}
        $selection=$taskInput|ConvertFrom-Json
        $agent=$selection.Agent
        if($agent -cnotin @('codex','claude','agy')){throw 'Agent 配置无效。'}
        $paths=Merge-OperatorPaths $taskBase $taskSnapshot.Setup
        $options=[ordered]@{Agent=$agent;ClaudeCommand='';ClaudeProfile='';AGYCommand=''}
        foreach($name in @('CodexCommand','CodexHome','DataDir','WorkDir','StateDir','SoftwareDir')){$options[$name]=[string]$paths.$name}
        if($agent -ceq 'claude' -and $null -ne $taskBase.PSObject.Properties['SharedClaudePaths']){
            foreach($name in @('ClaudeCommand','ClaudeProfile')){$options[$name]=[string]$taskBase.SharedClaudePaths.$name}
        }elseif($agent -ceq 'agy'){
            $options.AGYCommand=[string]$selection.AGYCommand
            if(!$options.AGYCommand){$options.AGYCommand=[string](Get-SetupAGYCommand $taskSnapshot.Setup)}
            Assert-BotAgentSettings ([pscustomobject]@{Engine='agy';Model='';Effort='';Prompt='';AGYCommand=$options.AGYCommand})
        }
        $catalog = & {
            # Windows PowerShell treats the app-server's stderr logs as errors.
            $ErrorActionPreference='Continue'
            $options|ConvertTo-Json -Compress|& $taskBinary -wecom-chat-models 2>$null
            if($LASTEXITCODE -ne 0){throw '接话模型列表暂不可用。'}
        }
        $catalog
        return
    }
    if($Action -eq 'read') {
        $taskEffective=Merge-OperatorPaths $taskBase $taskSnapshot.Setup
        $taskPaths=[ordered]@{};foreach($taskKey in $script:OperatorPathKeys){$taskPaths[$taskKey]=$taskEffective.$taskKey}
        $taskOwner=$taskEffective.Owner
        $taskHasSecret=$false;$taskBot='未配置'
        if($null -ne $taskSnapshot.Setup){$taskHasSecret=[bool]$taskSnapshot.Setup.ProtectedSecret;$taskID=[string]$taskSnapshot.Setup.BotID;$taskBot=if($taskID.Length -gt 4){'••••'+$taskID.Substring($taskID.Length-4)}else{'••••'}}
        $taskQQ=[pscustomobject]@{Enabled=$false;AppID='';Discovery=$false}
        if($taskContext.Platform -ceq 'qq' -and $null -ne $taskSnapshot.Setup -and $null -ne $taskSnapshot.Setup.PSObject.Properties['QQ'] -and $null -ne $taskSnapshot.Setup.QQ){$taskSavedQQ=$taskSnapshot.Setup.QQ;$taskQQ=[pscustomobject]@{Enabled=$taskSavedQQ.Enabled;AppID=$taskSavedQQ.AppID;Discovery=$taskSavedQQ.Discovery}}
        if($taskContext.Platform -cne 'wecom'){if($null -eq $taskSnapshot.Setup){$taskOwner=''}}
        $taskApplication=[pscustomobject]@{AppID='';RobotCode=''}
        if($taskContext.Platform -cin @('feishu','dingtalk') -and $null -ne $taskSnapshot.Setup){$taskApplication.AppID=$taskSnapshot.Setup.BotID;if($null -ne $taskSnapshot.Setup.PSObject.Properties['RobotCode']){$taskApplication.RobotCode=$taskSnapshot.Setup.RobotCode}}
        $taskAgent=[pscustomobject]@{Model='';Effort='';Prompt=''}
        if($null -ne $taskSnapshot.Setup -and $null -ne $taskSnapshot.Setup.PSObject.Properties['AgentSettings']){$taskAgent=$taskSnapshot.Setup.AgentSettings}
        $agent=Get-SetupAgent $taskSnapshot.Setup
        $agentCommand=if($agent -ceq 'agy'){Get-SetupAGYCommand $taskSnapshot.Setup}elseif($agent -ceq 'claude' -and $null -ne $taskBase.PSObject.Properties['SharedClaudePaths']){$taskBase.SharedClaudePaths.ClaudeCommand}else{$taskEffective.CodexCommand}
        $taskChat=if($taskContext.Platform -ceq 'wecom'){Get-DesktopWeComChat $taskContext $taskSnapshot.Setup}else{$null}
        $taskChatGroups=if($taskChat -and $taskSnapshot.Setup){@($taskSnapshot.Setup.Groups | Where-Object {$_.ID -notmatch ':'} | ForEach-Object ID)}
        [pscustomobject]@{Success=$true;ID=$InstanceID;Name=$taskContext.Name;Platform=$taskContext.Platform;Agent=$agent;Version=$taskSnapshot.Version;PendingRestart=$taskSnapshot.Pending;Owner=$taskOwner;BotIDMasked=$taskBot;HasCredentials=$taskHasSecret;QQ=$taskQQ;Application=$taskApplication;AgentSettings=$taskAgent;Paths=$taskPaths;WeComChat=$taskChat;WeComChatGroups=@($taskChatGroups);AgentFileExists=([bool]$agentCommand -and (Test-Path -LiteralPath $agentCommand -PathType Leaf))}|ConvertTo-Json -Depth 8 -Compress
        return
    }
    if($Action -eq 'save') {
        $taskInput=[Console]::In.ReadToEnd().TrimStart([char]0xfeff)
        if([Text.Encoding]::UTF8.GetByteCount($taskInput) -gt 65536){throw '请求过大。'}
        $taskRequest=$taskInput|ConvertFrom-Json
        foreach($taskProperty in $taskRequest.PSObject.Properties){if($taskProperty.Name -notin @('Version','BotID','Secret','RobotCode','QQ','Paths','Owner','FirstGroup','InitialWeComGroups','AgentSettings','WeComChat')){throw '不支持的设置字段。'}}
        if($null -ne $taskRequest.PSObject.Properties['InitialWeComGroups'] -and ($taskContext.Platform -cne 'wecom' -or $null -ne $taskSnapshot.Setup)){throw '其他企微群只能在首次连接时一并登记。'}
        if($taskContext.Platform -cne 'qq' -and $null -ne $taskRequest.PSObject.Properties['QQ']){throw '请新增独立 QQ 机器人。'}
        if($taskContext.Platform -cne 'dingtalk' -and $null -ne $taskRequest.PSObject.Properties['RobotCode']){throw '当前平台不使用 RobotCode。'}
        if($null -eq $taskRequest.PSObject.Properties['Version'] -or $taskRequest.Version -cne $taskSnapshot.Version){throw '配置版本冲突，请刷新后重新核对。'}
        $taskDraft=$taskSnapshot.Setup
        if($null -eq $taskDraft){
            if($taskContext.Platform -cne 'wecom' -and ($null -eq $taskRequest.PSObject.Properties['Owner'] -or [string]::IsNullOrWhiteSpace([string]$taskRequest.Owner))){throw '请填写 /whoami 返回的管理员稳定 ID。'}
            $taskInitialOwner=if($taskRequest.Owner){[string]$taskRequest.Owner}else{[string]$taskBase.Owner}
            $taskInitialGroups=@()
            if($taskContext.Platform -ceq 'qq'){
                if($null -eq $taskRequest.PSObject.Properties['QQ']){throw '请先填写 QQ 连接配置。'}
                $taskInitialOwner=ConvertTo-QQScope $taskRequest.QQ.AppID $taskInitialOwner
                if($taskRequest.FirstGroup){$taskInitialGroups=@([pscustomobject]@{ID=(ConvertTo-QQScope $taskRequest.QQ.AppID $taskRequest.FirstGroup);Enabled=$true;Members=@()})}
            }elseif($taskContext.Platform -cin @('feishu','dingtalk')){
                $taskInitialOwner=ConvertTo-AppScope $taskContext.Platform $taskRequest.BotID $taskInitialOwner
                $taskInitialGroup=ConvertTo-AppScope $taskContext.Platform $taskRequest.BotID $taskRequest.FirstGroup
                $taskInitialGroups=@([pscustomobject]@{ID=$taskInitialGroup;Enabled=$true;Members=@()})
            }else{
                Assert-SetupID $taskRequest.FirstGroup
                $taskInitialGroups=@([pscustomobject]@{ID=$taskRequest.FirstGroup;Enabled=$true;Members=@()})
                if($null -ne $taskRequest.PSObject.Properties['InitialWeComGroups']){
                    if($taskRequest.InitialWeComGroups -isnot [array] -or $taskRequest.InitialWeComGroups.Count -gt 15){throw '首次企微群设置无效。'}
                    foreach($id in $taskRequest.InitialWeComGroups){
                        if($id -isnot [string] -or $id -match ':' -or $taskInitialGroups.ID -ccontains $id){throw '首次企微群 ID 无效或重复。'}
                        Assert-SetupID $id
                        $taskInitialGroups += [pscustomobject]@{ID=$id;Enabled=$true;Members=@()}
                    }
                }
            }
            Assert-SetupID $taskInitialOwner
            $taskInitialPaths=[ordered]@{};foreach($taskKey in $script:OperatorPathKeys){if($InstanceID -cne 'legacy' -and $taskKey -in @('CodexHome','CodexCommand')){continue};$taskInitialPaths[$taskKey]=$taskBase.$taskKey}
            $taskDraft=[pscustomobject]@{Version=1;Platform=$taskContext.Platform;Owner=$taskInitialOwner;OwnerInitialized=$true;BotID='';ProtectedSecret='';Groups=$taskInitialGroups;Paths=[pscustomobject]$taskInitialPaths}
            if($InstanceID -cne 'legacy'){$taskDraft|Add-Member -NotePropertyName InstanceID -NotePropertyValue $InstanceID}
        }
        if($taskContext.Platform -ceq 'qq' -and $null -ne $taskRequest.PSObject.Properties['QQ']){
            if($null -ne $taskDraft.PSObject.Properties['QQ'] -and $null -ne $taskDraft.QQ -and $taskDraft.QQ.AppID -cne $taskRequest.QQ.AppID){throw 'QQ 账号不能更换；请新增机器人。'}
            Set-QQSetup $taskDraft $taskRequest.QQ
            $taskDraft.BotID=$taskDraft.QQ.AppID
        }
        if($null -ne $taskRequest.PSObject.Properties['BotID'] -and $taskRequest.BotID){
            if($taskContext.Platform -ceq 'qq' -and $taskRequest.BotID -cne $taskDraft.QQ.AppID){throw 'QQ AppID 不一致。'}
            if($taskContext.Platform -cin @('feishu','dingtalk') -and $taskDraft.BotID -and $taskDraft.BotID -cne $taskRequest.BotID){throw '应用账号不能更换；请新增机器人。'}
            $taskDraft.BotID=[string]$taskRequest.BotID
        }
        if($null -ne $taskRequest.PSObject.Properties['RobotCode']){$taskDraft|Add-Member -NotePropertyName RobotCode -NotePropertyValue $taskRequest.RobotCode -Force}
        if($null -ne $taskRequest.PSObject.Properties['Secret'] -and $taskRequest.Secret){
            $taskSecret=ConvertTo-SecureString -String ([string]$taskRequest.Secret) -AsPlainText -Force
            try{$taskDraft.ProtectedSecret=ConvertFrom-SecureString -SecureString $taskSecret}finally{$taskSecret.Dispose()}
        }
        if($null -ne $taskRequest.PSObject.Properties['Paths'] -and $null -ne $taskRequest.Paths){
            if($null -eq $taskDraft.PSObject.Properties['Paths']){$taskDraft|Add-Member -NotePropertyName Paths -NotePropertyValue ([pscustomobject]@{})}
            foreach($taskPath in $taskRequest.Paths.PSObject.Properties){
                if(($InstanceID -cne 'legacy' -or $null -ne $taskBase.PSObject.Properties['SharedCodexPaths']) -and $taskPath.Name -in @('CodexHome','CodexCommand')){throw '请在共享 Codex 设置中修改程序和账号目录。'}
                if($taskPath.Name -notin $script:OperatorPathKeys -or $taskPath.Value -isnot [string] -or -not $taskPath.Value){throw '不支持的路径字段。'}
                $taskDraft.Paths|Add-Member -NotePropertyName $taskPath.Name -NotePropertyValue $taskPath.Value -Force
            }
        }
        if($null -ne $taskRequest.PSObject.Properties['AgentSettings']){$taskDraft|Add-Member -NotePropertyName AgentSettings -NotePropertyValue $taskRequest.AgentSettings -Force}
        if ($null -ne $taskRequest.PSObject.Properties['WeComChat']) {
            if ($taskContext.Platform -cne 'wecom' -or $null -eq $taskRequest.WeComChat) { throw '读群设置仅用于企业微信。' }
            Set-DesktopWeComChat $taskDraft $taskRequest.WeComChat
        }
        # GUI already presents an explicit save confirmation. Reuse all existing
        # version locks, DPAPI, validation and atomic-write rules without a console.
        function Show-OperatorSetup { }
        function Read-SetupText([string]$Prompt,[string]$Default=''){if($Prompt.StartsWith('确认保存')){return 'SAVE'};throw '需要交互配置，请返回桌面设置。'}
        $taskRegistryLock=Open-OperatorLock (Get-BotDataRoot $ProjectRoot) 'bots.lock'
        $taskSharedLocks=[Collections.Generic.List[IDisposable]]::new()
        $taskPendingLock=$null
        $taskBindingLock=$null
        try {
            $taskPendingLock=Open-OperatorLock $taskRuntime 'pending.lock'
            $taskContext=Get-BotContext $ProjectRoot $InstanceID
            $taskBase=$taskContext.Base
            if($null -ne $taskBase.PSObject.Properties['SharedCodexPaths'] -and $null -ne $taskRequest.PSObject.Properties['Paths'] -and @($taskRequest.Paths.PSObject.Properties|Where-Object {$_.Name -in @('CodexHome','CodexCommand')}).Count -gt 0){throw '请在共享 Codex 设置中修改程序和账号目录。'}
            $taskLatest=Get-DesktopSnapshot
            if($taskLatest.Version -cne $taskRequest.Version){throw '配置版本冲突，请刷新。'}
            $taskBindingLock=Open-BotBindingLock (Get-BotDataRoot $ProjectRoot) $taskContext.Platform $taskDraft.BotID
            if($InstanceID -ceq 'legacy' -and $null -ne $taskRequest.PSObject.Properties['Paths'] -and $null -ne $taskRequest.Paths -and @($taskRequest.Paths.PSObject.Properties | Where-Object {$_.Name -in @('CodexHome','CodexCommand')}).Count -gt 0){
                foreach($taskOther in (Get-BotRegistry $ProjectRoot).Bots){
                    if($taskOther.ID -ceq 'legacy'){continue}
                    $taskOtherContext=Get-BotContext $ProjectRoot $taskOther.ID
                    if(Test-Path -LiteralPath $taskOtherContext.Runtime){$taskSharedLocks.Add((Open-OperatorLock $taskOtherContext.Runtime 'service.lock'))}
                }
            }
            Assert-BotIsolation $ProjectRoot $taskContext $taskDraft
            $taskServiceOutput='{"Action":"status"}' | & $taskBinary -manage-local -operator-settings $taskSettings 2>$null
            if($LASTEXITCODE -ne 0){throw '服务状态暂不可确认；未保存。'}
            $taskService=$taskServiceOutput|ConvertFrom-Json
            if(-not $taskService.Success){throw '服务状态暂不可确认；未保存。'}
            if($taskService.Online){
                if($InstanceID -ceq 'legacy' -and $null -ne $taskRequest.PSObject.Properties['Paths']){throw '共享 Codex 路径修改前请先停止全部机器人。'}
                Test-EffectiveConfig $taskBinary $taskBase $taskDraft $taskRuntime
                Write-BotPendingSettings $taskContext $taskDraft
                [pscustomobject]@{Success=$true;PendingRestart=$true;Message='配置已保存，重启当前机器人后生效；当前任务和其他机器人继续运行。'}|ConvertTo-Json -Compress
                return
            }
            $taskSaved=Save-OperatorSetup $taskSettings $taskDraft $taskBase $taskBinary $taskSnapshot.DiskVersion 6>$null
            if($taskSaved){Complete-BotPendingSettings $taskContext}
        } finally {if($null -ne $taskBindingLock){$taskBindingLock.Dispose()};if($null -ne $taskPendingLock){$taskPendingLock.Dispose()};foreach($taskSharedLock in $taskSharedLocks){$taskSharedLock.Dispose()};$taskRegistryLock.Dispose()}
        if(-not $taskSaved){throw '设置未保存。'}
        [pscustomobject]@{Success=$true;Message='已保存，下次启动服务生效；未搬迁或删除旧资料。'}|ConvertTo-Json -Compress
        return
    }
    if($null -eq $taskSnapshot.Setup){throw '请先在桌面连接配置中保存设置。'}
    if($Action -eq 'launch'){
        function Read-SetupText([string]$Prompt,[string]$Default=''){throw '需要选择有效的 Codex 程序，请先在设置中完成配置。'}
        $taskLauncher=Open-OperatorLock $taskRuntime 'launcher.lock'
        try{
            $taskContext=Get-BotContext $ProjectRoot $InstanceID
            $taskBase=$taskContext.Base
            Apply-BotPendingSettings $ProjectRoot $taskContext $taskBinary 1>$null 6>$null
            $taskSnapshot=Get-DesktopSnapshot
            Assert-BotIsolation $ProjectRoot $taskContext $taskSnapshot.Setup
            Start-OperatorService $taskBinary $taskBase $taskSnapshot.Setup $taskRuntime -Mode Formal -SettingsPath $taskSettings -WeComOnly -LogDirectory $taskContext.Logs 1>$null 6>$null
        }finally{$taskLauncher.Dispose()}
        [pscustomobject]@{Success=$true;Message='服务进程已退出；如有清理失败，请重新核验临时区。'}|ConvertTo-Json -Compress
        return
    }
    if($Action -eq 'login'){& (Join-Path $ProjectRoot 'Login-Codex.ps1') -ProjectRoot $ProjectRoot -InstanceID $InstanceID;return}
} catch {
    if ($_.Exception.Message -match 'Claude') {
        $claudeMessage=if($_.Exception.Message -match 'Windows 隔离'){'Claude 启动检查未通过。请确认当前 Windows 用户已在 Claude Code 登录或配置模型，并检查本机程序。'}else{'Claude 配置无效。请核对共享程序和所选配置。'}
        [pscustomobject]@{Success=$false;Message=$claudeMessage}|ConvertTo-Json -Compress
        return
    }
    # Never return raw OS/native stderr or a credential-bearing request.
    $taskMessage=switch -Regex ($_.Exception.Message){'清单过大|列表或删除' {'删除清单或机器人列表过大，操作未完成，请先人工核查。';break};'已开始彻底删除' {'已开始彻底删除，不能恢复；请重试清理。';break};'删除名称' {'名称或删除预览已变化，请重新核对后确认。';break};'不存在|先移除' {'机器人不存在或状态已变化，请刷新列表。';break};'版本|冲突|更新' {'配置版本已变化，请刷新后重新操作。';break};'锁|正在|busy' {'服务或配置正在使用中，请先停止服务后重试。';break};'Secret|凭据|解密' {'凭据校验或解密失败，请重新输入机器人凭据；未连接。';break};'Codex|原生|握手' {'Codex 程序或启动检查未通过，自动识别未能完成；请在共享 Codex 设置中核对程序路径及专用登录。';break};'路径|目录|磁盘|重叠|工作|认证' {'目录校验未通过。请使用有效的本地专用目录，避免相互重叠或指向源码、工具及个人认证目录。';break};'管理员|ID|群|成员|设置|配置' {'设置校验未通过，请核对稳定 ID、群和成员。已有管理员不能转交。';break};default {'操作失败，请检查配置、服务状态及目录访问权限。'}}
    $taskTarget=if($_.FullyQualifiedErrorId -eq 'CommandNotFoundException'){$_.CategoryInfo.TargetName}else{''}
    [pscustomobject]@{Success=$false;Message=$taskMessage;Code=$_.FullyQualifiedErrorId;Line=$_.InvocationInfo.ScriptLineNumber;Target=$taskTarget}|ConvertTo-Json -Compress
    exit 1
}
