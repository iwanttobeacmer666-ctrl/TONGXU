# Dot-source from Start-GroupAssistant.ps1. No connection or credential read on load.
Set-StrictMode -Version Latest
. (Join-Path $PSScriptRoot 'Operator-Paths.ps1')

function ConvertTo-AppScope([string]$Platform,[string]$Account,[string]$Value) {
    if($Platform -cnotin @('feishu','dingtalk') -or $Account -cnotmatch '^[A-Za-z0-9_-]{1,80}$'){throw '应用 AppID / Client ID 无效。'}
    if($Value -cmatch '^[A-Za-z0-9_./+=@$-]{1,128}$'){return $Platform+':'+$Account+':'+$Value}
    $parts=$Value.Split(':')
    if($parts.Count -ne 3 -or $parts[0] -cne $Platform -or $parts[1] -cne $Account -or $parts[2] -cnotmatch '^[A-Za-z0-9_./+=@$-]{1,128}$'){throw '稳定 ID 不属于当前平台应用。'}
    return $Value
}

function Read-SetupText([string]$Prompt, [string]$Default = '') {
    $answer = Read-Host "$Prompt $(if ($Default) { "[$Default]" }) (/cancel 取消)"
    if ($answer -eq '/cancel') { throw [OperationCanceledException]::new('已取消，原设置未改变。') }
    if ($answer -eq '' -and $Default -ne '') { return $Default }
    return $answer.Trim()
}

function Assert-SetupID([string]$Value) {
    if (-not $Value -or $Value.Length -gt 250 -or $Value -ne $Value.Trim() -or
        $Value -match '[\x00-\x20\x7f]' -or $Value.StartsWith('YOUR_') -or $Value.StartsWith('wecom:')) {
        throw 'ID 无效：请原样输入平台稳定 ID，不要使用昵称、空格或 wecom: 前缀。'
    }
}

function Read-SetupCount([string]$Prompt, [int]$Minimum, [int]$Maximum) {
    $value = 0
    $text = Read-SetupText $Prompt
    if (-not [int]::TryParse($text, [ref]$value) -or $value -lt $Minimum -or $value -gt $Maximum) {
        throw "请输入 $Minimum 至 $Maximum 之间的整数。"
    }
    return $value
}

function Read-SetupSecret {
    $secret = Read-Host '机器人 Secret（隐藏输入；取消请按 Ctrl+C）' -AsSecureString
    try {
        if ($secret.Length -eq 0) { throw 'Secret 不能为空。' }
        return ConvertFrom-SecureString -SecureString $secret
    } finally { $secret.Dispose() }
}

function Assert-QQSetup($Setup) {
    if ($null -eq $Setup.PSObject.Properties['QQ'] -or $null -eq $Setup.QQ) { return }
    $qq = $Setup.QQ
    foreach ($name in @('Enabled','AppID','Discovery')) {
        if ($null -eq $qq.PSObject.Properties[$name]) { throw '请重新配置 QQ AppID 和 AppSecret；不再使用 NapCat。' }
    }
    foreach ($field in $qq.PSObject.Properties) {
        if ($field.Name -notin @('Enabled','AppID','Discovery')) { throw 'QQ不接受网关或 NapCat 配置。' }
    }
    if ($qq.Enabled -isnot [bool] -or $qq.Discovery -isnot [bool] -or $qq.AppID -isnot [string] -or $qq.AppID -cnotmatch '^[1-9][0-9]{0,17}$') { throw 'QQ配置无效。' }
}

function Set-QQSetup($Setup, $Request) {
    $Setup | Add-Member -NotePropertyName QQ -NotePropertyValue ($Request | ConvertTo-Json | ConvertFrom-Json) -Force
    Assert-QQSetup $Setup
}

function Get-SetupPlatform($Setup) {
    if($null -ne $Setup -and $null -ne $Setup.PSObject.Properties['Platform']) {
        if($Setup.Platform -cnotin @('wecom','qq','feishu','dingtalk')){throw '不支持的消息平台。'}
        return $Setup.Platform
    }
    return 'wecom'
}
function ConvertTo-QQScope([string]$Account,[string]$Value) {
    if($Account -cnotmatch '^[1-9][0-9]{0,17}$'){throw 'QQ AppID 无效。'}
    if($Value -cmatch '^[A-Za-z0-9_-]{1,128}$'){return 'qq:'+$Account+':'+$Value}
    $parts=$Value.Split(':')
    if($parts.Count -ne 3 -or $parts[0] -cne 'qq' -or $parts[1] -cne $Account -or $parts[2] -cnotmatch '^[A-Za-z0-9_-]{1,128}$'){throw 'QQ OpenID 不属于当前机器人 AppID。'}
    return $Value
}
function Assert-OperatorSetup($Setup, $Base) {
    $platform=Get-SetupPlatform $Setup
    if($platform -ceq 'qq'){Assert-QQSetup $Setup}
    if ($null -ne $Setup.PSObject.Properties['AgentSettings']) { Assert-BotAgentSettings $Setup.AgentSettings }
    if ($null -ne $Setup.PSObject.Properties['WeComChat']) {
        if ($platform -cne 'wecom') { throw '随机接话仅支持企业微信。' }
        Assert-WeComChatSetup $Setup.WeComChat $Base $Setup
    }
    $initialOwner = $null -ne $Setup.PSObject.Properties['OwnerInitialized'] -and $Setup.OwnerInitialized -eq $true
    if ($Setup.Version -ne 1 -or (-not $initialOwner -and $Setup.Owner -cne $Base.Owner)) { throw '设置版本或管理员不匹配；不自动转交管理员。' }
    Assert-SetupID $Setup.Owner
    Assert-SetupID $Setup.BotID
    if($platform -cin @('feishu','dingtalk')) {
        if((ConvertTo-AppScope $platform $Setup.BotID $Setup.Owner) -cne $Setup.Owner){throw '管理员 ID 需要当前应用范围。'}
        if($null -ne $Setup.PSObject.Properties['QQ'] -and $null -ne $Setup.QQ){throw '当前应用不能附加 QQ 连接。'}
        if($null -ne $Setup.PSObject.Properties['RobotCode'] -and ($platform -cne 'dingtalk' -or $Setup.RobotCode -isnot [string] -or $Setup.RobotCode.Length -gt 128 -or $Setup.RobotCode -match '[\x00-\x20\x7f]')){throw 'RobotCode 设置无效。'}
    }
    if($platform -ceq 'qq') {
        if($null -eq $Setup.PSObject.Properties['QQ'] -or $null -eq $Setup.QQ -or -not $Setup.QQ.Enabled -or $Setup.BotID -cne $Setup.QQ.AppID){throw 'QQ 连接设置无效。'}
        if((ConvertTo-QQScope $Setup.QQ.AppID $Setup.Owner) -cne $Setup.Owner -or $Setup.Owner -ceq ('qq:'+$Setup.QQ.AppID+':'+$Setup.QQ.AppID)){throw '请填写 /whoami 返回的管理员 OpenID，不能使用 AppID。'}
    }
    if (-not $Setup.ProtectedSecret -or $Setup.ProtectedSecret.Length -gt 32768) { throw '加密凭据缺失或过长。' }
    $minimum=if($platform -ceq 'qq' -and $Setup.QQ.Discovery){0}else{1}
    if (@($Setup.Groups).Count -lt $minimum -or @($Setup.Groups).Count -gt 16) { throw '请配置有效群；QQ 首次发现模式可暂不登记群。' }
    if ($null -ne $Setup.PSObject.Properties['Paths']) { $null = Merge-OperatorPaths $Base $Setup }
    $groups = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($group in $Setup.Groups) {
        Assert-SetupLifecycle $group
        Assert-SetupID $group.ID
        if($platform -cin @('feishu','dingtalk') -and (ConvertTo-AppScope $platform $Setup.BotID $group.ID) -cne $group.ID){throw '群 ID 需要当前应用范围。'}
        if($platform -ceq 'qq' -and (ConvertTo-QQScope $Setup.QQ.AppID $group.ID) -cne $group.ID){throw 'QQ 群 ID 需要当前账号范围。'}
        if ($group.Enabled -isnot [bool] -or -not $groups.Add($group.ID)) { throw '群 ID 重复或启用状态无效。' }
        $users = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
        foreach ($user in @($group.Members)) {
            Assert-SetupLifecycle $user
            Assert-SetupID $user.ID
            if($platform -cin @('feishu','dingtalk') -and (ConvertTo-AppScope $platform $Setup.BotID $user.ID) -cne $user.ID){throw '成员 ID 需要当前应用范围。'}
            if($platform -ceq 'qq' -and (ConvertTo-QQScope $Setup.QQ.AppID $user.ID) -cne $user.ID){throw 'QQ 成员 ID 需要当前账号范围。'}
            if ($user.ID -ceq $Setup.Owner -or $user.Enabled -isnot [bool] -or -not $users.Add($user.ID)) {
                throw '普通成员 ID 重复、包含管理员或启用状态无效。'
            }
        }
    }
}

function Assert-WeComChatSetup($Chat, $Base, $Setup) {
    if ($null -ne $Chat -and $null -ne $Chat.PSObject.Properties['Groups']) {
        $fields = @('CLIPath','CLIConfigDir','ReadTimeZone','Model','Effort','Agent','Groups')
        if (@($Chat.PSObject.Properties).Count -ne $fields.Count -or $Chat.Groups -isnot [array] -or $Chat.Groups.Count -gt 16) { throw '读群设置无效。' }
        foreach ($key in ($fields | Where-Object { $_ -cne 'Groups' })) {
            if ($Chat.$key -isnot [string] -or $Chat.$key.Length -gt 2048 -or $Chat.$key -match '[\x00\r\n]') { throw '读群设置无效。' }
        }
        if ($Chat.Model.Length -gt 200 -or $Chat.Effort.Length -gt 32 -or $Chat.Model -match '\s' -or $Chat.Effort -match '\s' -or
            $Chat.Agent -cnotin @('','codex','claude','agy') -or (!$Chat.Model -and ($Chat.Effort -or $Chat.Agent)) -or ($Chat.Model -and !$Chat.Agent)) { throw '接话模型设置无效。' }
        $targets = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
        $readers = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
        foreach ($group in $Chat.Groups) {
            if (@($group.PSObject.Properties).Count -ne 5 -or $group.Mode -cnotin @('off','observe','reply') -or $group.Preview -isnot [bool] -or
                $group.ReadChatID -isnot [string] -or $group.ReadChatID.Length -gt 1024 -or $group.ReadChatID -match '[\x00-\x1f]' -or
                $group.Label -isnot [string] -or $group.Label.Length -gt 240 -or $group.Label -match '[\x00-\x1f]' -or
                $group.Group -isnot [string] -or $group.Group -match ':' -or -not $targets.Add($group.Group) -or
                ($group.ReadChatID -and -not $readers.Add($group.ReadChatID))) { throw '读群配对设置无效。' }
            Assert-SetupID $group.Group
        }
        if ($Chat.CLIPath) { Assert-WeComReaderPaths $Chat $Base $Setup }
        elseif ($readers.Count -gt 0) { throw '需要已授权的企微 CLI。' }
        return
    }
    $fields = @('Mode','Group','ReadChatID','CLIPath','CLIConfigDir','ReadTimeZone','TextEndpoint','TextModel','ProtectedTextKey')
    if ($null -eq $Chat -or @($Chat.PSObject.Properties).Count -ne $fields.Count) { throw '随机接话设置无效。' }
    foreach ($key in $fields) {
        if ($null -eq $Chat.PSObject.Properties[$key] -or $Chat.$key -isnot [string] -or $Chat.$key -match '[\x00\r\n]') {
            throw '随机接话设置无效。'
        }
    }
    if ($Chat.Mode -cnotin @('off','observe','reply') -or $Chat.ProtectedTextKey.Length -gt 32768) { throw '随机接话设置无效。' }
    if ($Chat.Mode -ceq 'off') { return }
    Assert-SetupID $Chat.Group
    if ([string]::IsNullOrWhiteSpace($Chat.ReadChatID) -or $Chat.ReadChatID.Length -gt 1024) { throw '需要已授权的企微群 ID。' }
    Assert-WeComReaderPaths $Chat $Base $Setup
}

function Assert-WeComReaderPaths($Chat, $Base, $Setup) {
    if ($Chat.CLIPath -notmatch '^[A-Za-z]:[\\/]' -or [IO.Path]::GetFileName($Chat.CLIPath) -ine 'wecom-cli.exe') { throw '需要已授权的企微 CLI。' }
    $null = Assert-LocalSetupPath (Split-Path $Chat.CLIPath -Parent) -AllowDriveRoot
    $null = Assert-LocalSetupPath $Chat.CLIConfigDir
    if ((Test-Path -LiteralPath $Chat.CLIPath) -and ((Get-Item -LiteralPath $Chat.CLIPath -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw '企微 CLI 程序不能是链接。'
    }
    $paths = Merge-OperatorPaths $Base $Setup
    foreach ($key in @('DataDir','WorkDir','SoftwareDir','StateDir','CodexHome')) {
        if ($paths.$key -and ((Test-SetupOverlap $Chat.CLIPath $paths.$key) -or (Test-SetupOverlap $Chat.CLIConfigDir $paths.$key))) {
            throw '企微 CLI 及授权目录必须与任务、资料和模型认证目录隔离。'
        }
    }
}

function Convert-WeComChatSetup($Chat) {
    if ($null -eq $Chat -or $null -ne $Chat.PSObject.Properties['Groups']) { return $Chat }
    $groups = @()
    if ($Chat.Group -and $Chat.Mode -cin @('observe','reply')) {
        $groups += [pscustomobject]@{Group=$Chat.Group;Mode=$Chat.Mode;ReadChatID=$Chat.ReadChatID;Label='';Preview=($Chat.Mode -ceq 'observe' -and [bool]$Chat.TextModel)}
    }
    return [pscustomobject]@{CLIPath=$Chat.CLIPath;CLIConfigDir=$Chat.CLIConfigDir;ReadTimeZone=$Chat.ReadTimeZone;Model='';Effort='';Agent='';Groups=$groups}
}

function Assert-BotAgentSettings($Settings) {
    if ($null -eq $Settings) { throw 'Agent 配置无效。' }
    foreach ($property in $Settings.PSObject.Properties) {
        if ($property.Name -notin @('Engine','Model','Effort','Prompt','AGYCommand') -or $property.Value -isnot [string]) { throw 'Agent 配置字段无效。' }
    }
    foreach ($name in @('Model','Effort','Prompt')) { if ($null -eq $Settings.PSObject.Properties[$name]) { throw 'Agent 配置字段缺失。' } }
    $engine = if ($null -ne $Settings.PSObject.Properties['Engine']) { $Settings.Engine } else { 'codex' }
    if ($engine -cnotin @('codex','claude','agy')) { throw 'Agent 类型无效。' }
    $efforts = @('','none','minimal','low','medium','high','xhigh')
    if ($engine -ceq 'agy') { $efforts += @('extra','max') }
    if ($Settings.Model.Length -gt 200 -or $Settings.Model -match '[\x00-\x20\x7f]' -or $Settings.Effort -cnotin $efforts -or $Settings.Prompt.Length -gt 8000 -or $Settings.Prompt.Contains([char]0)) { throw 'Agent 模型、推理强度或提示词无效。' }
    if ($null -ne $Settings.PSObject.Properties['AGYCommand'] -and ($engine -cne 'agy' -or ($Settings.AGYCommand -and ($Settings.AGYCommand -notmatch '^[A-Za-z]:[\\/]' -or [IO.Path]::GetExtension($Settings.AGYCommand) -ine '.exe')))) { throw 'AGY 程序需要本机 exe 的完整路径。' }
}

function Get-SetupAgent($Setup) {
    if ($null -ne $Setup -and $null -ne $Setup.PSObject.Properties['AgentSettings'] -and
        $null -ne $Setup.AgentSettings.PSObject.Properties['Engine']) { return $Setup.AgentSettings.Engine }
    return 'codex'
}

function Get-SetupAGYCommand($Setup) {
    $agentSettings = if ($null -ne $Setup -and $null -ne $Setup.PSObject.Properties['AgentSettings']) { $Setup.AgentSettings } else { $null }
    if ($null -ne $agentSettings -and $null -ne $agentSettings.PSObject.Properties['AGYCommand'] -and $agentSettings.AGYCommand) {
        return [IO.Path]::GetFullPath($agentSettings.AGYCommand)
    }
    $localData = [Environment]::GetFolderPath('LocalApplicationData')
    if ($localData) {
        $installed = Join-Path $localData 'agy\bin\agy.exe'
        if (Test-Path -LiteralPath $installed -PathType Leaf) { return $installed }
    }
    $command = Get-Command agy.exe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($command) { return $command.Source }
    return ''
}

function Assert-SetupLifecycle($Entry) {
    if ($null -eq $Entry.PSObject.Properties['State'] -or -not $Entry.State) { return }
    if (($Entry.Enabled -and $Entry.State -cne 'enabled') -or
        (-not $Entry.Enabled -and $Entry.State -cnotin @('disabled','disabling','cleanup_failed','deleting','delete_failed'))) {
        throw '启用状态与任务清理状态不一致。'
    }
}

function Switch-SetupEnabled($Entry) {
    if ($null -ne $Entry.PSObject.Properties['State'] -and $Entry.State -cnotin @('','enabled','disabled')) {
        throw '任务清理或删除尚未完成，请通过本地管理接口重新核验后再启用。'
    }
    $Entry.Enabled = -not $Entry.Enabled
    if ($null -ne $Entry.PSObject.Properties['State']) { $Entry.State = if ($Entry.Enabled) { 'enabled' } else { 'disabled' } }
}

function Read-OperatorSetup([string]$Path, $Base) {
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $null }
    if ((Get-Item -LiteralPath $Path).Length -gt 262144) { throw '设置文件过大；拒绝加载，不自动重置。' }
    try { $setup = Get-Content -LiteralPath $Path -Raw -Encoding UTF8 | ConvertFrom-Json }
    catch { throw '设置文件不能解析；原文件保留，不自动重置。' }
    Assert-OperatorSetup $setup $Base
    return $setup
}

function Open-OperatorLock([string]$Directory,[string]$Name='operator.lock') {
    try { return [IO.File]::Open((Join-Path $Directory $Name),'OpenOrCreate','ReadWrite','None') }
    catch { throw '配置或服务正在切换，请稍后刷新；未修改设置。' }
}

function Read-OperatorSnapshot([string]$Path,$Base) {
    $lock=Open-OperatorLock ([IO.Path]::GetDirectoryName($Path))
    try {
        $setup=Read-OperatorSetup $Path $Base
        $version=if(Test-Path -LiteralPath $Path -PathType Leaf){(Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()}else{''}
        return [pscustomobject]@{Setup=$setup;Version=$version}
    } finally { $lock.Dispose() }
}

function New-EffectiveConfig($Base, $Setup, [switch]$Formal, [switch]$WeComOnly) {
    Assert-OperatorSetup $Setup $Base
    Assert-OperatorPaths $Base $Setup
    $config = Merge-OperatorPaths $Base $Setup
    $active = @($Setup.Groups | Where-Object { $_.Enabled -and (-not $WeComOnly -or (Get-SetupPlatform $Setup) -ceq 'qq' -or -not $_.ID.StartsWith('qq:')) })
    # An empty active roster keeps local management available while denying
    # every incoming group request; groups can be enabled live afterwards.
    $members = [ordered]@{}
    foreach ($group in $active) {
        $members.Add($group.ID, @($group.Members | Where-Object { $_.Enabled } | ForEach-Object { $_.ID }))
    }
    $config.Groups = @($active | ForEach-Object { $_.ID })
    $config | Add-Member -NotePropertyName Members -NotePropertyValue $members -Force
    # Only an explicit formal launch opts in, for this process. Never persist
    # an acceptance claim in the base or saved operator settings.
    $config.BoundaryVerified = [bool]$Formal
    $config | Add-Member -NotePropertyName OwnerOnly -NotePropertyValue (-not [bool]$Formal) -Force
	$qq = $null
	if ((Get-SetupPlatform $Setup) -ceq 'qq' -and $null -ne $Setup.PSObject.Properties['QQ'] -and $null -ne $Setup.QQ -and $Setup.QQ.Enabled) {
		$qq = [pscustomobject]@{AppID=$Setup.QQ.AppID;Discovery=$Setup.QQ.Discovery}
	}
	$config | Add-Member -NotePropertyName QQ -NotePropertyValue $qq -Force
    $platform=Get-SetupPlatform $Setup
    $application=$null
    if($platform -cin @('feishu','dingtalk')){
        $code=if($null -ne $Setup.PSObject.Properties['RobotCode']){$Setup.RobotCode}else{''}
        $application=[pscustomobject]@{AppID=$Setup.BotID;RobotCode=$code}
    }
    $config|Add-Member -NotePropertyName Application -NotePropertyValue $application -Force
    if($platform -cin @('qq','feishu','dingtalk')){$config|Add-Member -NotePropertyName Platform -NotePropertyValue $platform -Force}
    elseif($WeComOnly -or $null -ne $Setup.PSObject.Properties['Platform']){$config.QQ=$null;$config|Add-Member -NotePropertyName Platform -NotePropertyValue 'wecom' -Force}
    else{$config|Add-Member -NotePropertyName Platform -NotePropertyValue '' -Force}
    $chat = $null
    if ($null -ne $Setup.PSObject.Properties['WeComChat']) { $chat = Convert-WeComChatSetup $Setup.WeComChat }
    elseif ($null -ne $config.PSObject.Properties['WeComChat'] -and $null -ne $config.WeComChat -and $config.WeComChat.BotID -ceq $Setup.BotID) {
        $chat = Convert-WeComChatSetup $config.WeComChat
    }
    $config.PSObject.Properties.Remove('WeComChat')
    if ($platform -ceq 'wecom' -and $null -ne $chat) {
        $chatGroups = @($chat.Groups | Where-Object { $_.Mode -cne 'off' -and $config.Groups -ccontains $_.Group } | Select-Object Group,ReadChatID,Mode,Preview)
        if ($chatGroups.Count -gt 0) {
            $options = [ordered]@{BotID=$Setup.BotID;Groups=$chatGroups}
            foreach ($key in @('CLIPath','CLIConfigDir','ReadTimeZone','Model','Effort','Agent')) { $options[$key] = $chat.$key }
            $config | Add-Member -NotePropertyName WeComChat -NotePropertyValue ([pscustomobject]$options)
        }
    }
    if ($null -ne $Setup.PSObject.Properties['AgentSettings']) {
        foreach ($key in @('Model','Effort','Prompt')) { $config | Add-Member -NotePropertyName $key -NotePropertyValue $Setup.AgentSettings.$key -Force }
    }
    if ((Get-SetupAgent $Setup) -ceq 'claude') {
        if ($null -eq $Base.PSObject.Properties['SharedClaudePaths'] -or -not $Base.SharedClaudePaths.ClaudeCommand) { throw '请先在共享 Claude 设置中选择程序。' }
        $config | Add-Member -NotePropertyName Agent -NotePropertyValue 'claude' -Force
        foreach ($key in @('ClaudeCommand','ClaudeProfile')) { $config | Add-Member -NotePropertyName $key -NotePropertyValue $Base.SharedClaudePaths.$key -Force }
    }
    if ((Get-SetupAgent $Setup) -ceq 'agy') {
        $agyCommand = Get-SetupAGYCommand $Setup
        if (-not $agyCommand -or -not (Test-Path -LiteralPath $agyCommand -PathType Leaf)) { throw '找不到 AGY 程序。请在连接配置选择 agy.exe。' }
        $config | Add-Member -NotePropertyName Agent -NotePropertyValue 'agy' -Force
        $config | Add-Member -NotePropertyName AGYCommand -NotePropertyValue $agyCommand -Force
        $config.WindowsSandbox = 'appcontainer'
    } elseif ($null -ne $Setup.PSObject.Properties['InstanceID']) {
        $config | Add-Member -NotePropertyName CodexStateDir -NotePropertyValue (Join-Path $config.StateDir 'codex') -Force
    }
    return $config
}

function Write-PrivateJson([string]$Path, $Value) {
    $json = $Value | ConvertTo-Json -Depth 20
    [IO.File]::WriteAllText($Path, $json, [Text.UTF8Encoding]::new($false))
}

function Test-EffectiveConfig([string]$Binary, $Base, $Setup, [string]$Directory) {
    # Allow storing an entirely disabled roster; validate its paths and members
    # with a temporary all-enabled copy. Startup still rejects zero active groups.
    $validation = $Setup | ConvertTo-Json -Depth 20 | ConvertFrom-Json
    foreach ($group in $validation.Groups) { $group.Enabled = $true }
    $path = Join-Path $Directory ('.operator-check-' + [guid]::NewGuid().ToString('N') + '.json')
    try {
        Write-PrivateJson $path (New-EffectiveConfig $Base $validation)
        if ((Get-Item -LiteralPath $path).Length -gt 65536) { throw '有效配置超过程序支持的 64 KiB；请缩减名单。' }
        $checkOutput = & $Binary -config $path -check
        if ($LASTEXITCODE -ne 0) { throw '配置检查失败，原设置未改变。' }
    } finally { if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path } }
}

function Show-OperatorSetup($Setup, $Base = $null) {
    Write-Host "管理员：$($Setup.Owner)；机器人账号/ID：$($Setup.BotID)；凭据：已加密保存（不显示）"
    $i = 0
    foreach ($group in $Setup.Groups) {
        $i++
        $enabled = @($group.Members | Where-Object { $_.Enabled }).Count
        Write-Host "$i. 群 $($group.ID)；启用=$($group.Enabled)；启用普通成员=$enabled；连同管理员=$($enabled + 1)"
        $j = 0
        foreach ($user in @($group.Members)) { $j++; Write-Host "   $j. $($user.ID)；普通成员；启用=$($user.Enabled)" }
    }
    if ($null -ne $Base) {
        $config = Merge-OperatorPaths $Base $Setup
        foreach ($key in @('CodexCommand','DataDir','WorkDir','SoftwareDir','StateDir','CodexHome')) { Write-Host "$key : $($config.$key)" }
    }
}

function Save-OperatorSetup([string]$Path, $Setup, $Base, [string]$Binary, [string]$ExpectedVersion) {
    $saveLock=Open-OperatorLock ([IO.Path]::GetDirectoryName($Path))
    $serviceLock=$null
    try {
    $serviceLock=Open-OperatorLock ([IO.Path]::GetDirectoryName($Path)) 'service.lock'
    $currentVersion=if(Test-Path -LiteralPath $Path -PathType Leaf){(Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()}else{''}
    if($PSBoundParameters.ContainsKey('ExpectedVersion') -and $ExpectedVersion -cne $currentVersion){throw '配置已由其他窗口更新，请刷新后重新修改，原设置未覆盖。'}
    if (Test-Path -LiteralPath $Path -PathType Leaf) {
        $existing = Read-OperatorSetup $Path $Base
        if ($existing.Owner -cne $Setup.Owner) { throw '已有部署不支持管理员转交，原设置保留。' }
    }
    Assert-OperatorSetup $Setup $Base
    Test-EffectiveConfig $Binary $Base $Setup ([IO.Path]::GetDirectoryName($Path))
    Show-OperatorSetup $Setup $Base
    if ((Read-SetupText '确认保存以上设置？输入 SAVE') -cne 'SAVE') { return $false }
    $temp = $Path + '.' + [guid]::NewGuid().ToString('N') + '.tmp'
    try {
        Write-PrivateJson $temp $Setup
        if ((Get-Item -LiteralPath $temp).Length -gt 262144) { throw '设置文件过大，未保存。' }
        if (Test-Path -LiteralPath $Path) { [IO.File]::Replace($temp, $Path, [NullString]::Value) }
        else { [IO.File]::Move($temp, $Path) }
    } finally { if (Test-Path -LiteralPath $temp) { Remove-Item -LiteralPath $temp } }
    Write-Host '已保存；独立配置入口不会连接群，正常启动入口将继续启动。'
    return $true
    } finally { if($null -ne $serviceLock){$serviceLock.Dispose()};$saveLock.Dispose() }
}

function Read-SetupMembers([string]$Owner) {
    $count = Read-SetupCount '普通成员有几位？（不含管理员，允许 0）' 0 ([int]::MaxValue)
    $members = @()
    $seen = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    for ($i = 1; $i -le $count; $i++) {
        $id = Read-SetupText "第 $i 位普通成员的稳定用户 ID"
        if($Owner.StartsWith('qq:')){$id=ConvertTo-QQScope $Owner.Split(':')[1] $id}
        elseif($Owner.StartsWith('feishu:') -or $Owner.StartsWith('dingtalk:')){$parts=$Owner.Split(':');$id=ConvertTo-AppScope $parts[0] $parts[1] $id}
        Assert-SetupID $id
        if ($id -ceq $Owner -or -not $seen.Add($id)) { throw '成员重复或与管理员相同，未保存。' }
        $members += [pscustomobject]@{ ID = $id; Enabled = $true }
    }
    return $members
}

function New-OperatorSetup($Base, [switch]$SharedCodex) {
    Write-Host "现有管理员：$($Base.Owner)；现有群：$($Base.Groups -join ', ')。文件和会话将保留。"
    $bot = Read-SetupText '请输入机器人 Bot ID'
    Assert-SetupID $bot
    $protected = Read-SetupSecret
    $owner = Read-SetupText '首次部署管理员稳定用户 ID（回车沿用）' $Base.Owner
    Assert-SetupID $owner
    $count = Read-SetupCount '请输入群数量' 1 16
    $groups = @()
    for ($i = 0; $i -lt $count; $i++) {
        $default = if ($i -lt @($Base.Groups).Count) { $Base.Groups[$i] } else { '' }
        $id = Read-SetupText "第 $($i + 1) 个群 ID" $default
        Assert-SetupID $id
        $groups += [pscustomobject]@{ ID = $id; Enabled = $true; Members = @(Read-SetupMembers $owner) }
    }
    $paths = Read-OperatorPaths $Base -ChooseCodex:(-not $SharedCodex) -SharedCodex:$SharedCodex
    if ($SharedCodex) { $paths.PSObject.Properties.Remove('CodexCommand'); $paths.PSObject.Properties.Remove('CodexHome') }
    return [pscustomobject]@{ Version = 1; Owner = $owner; OwnerInitialized = $true; BotID = $bot; ProtectedSecret = $protected; Groups = $groups; Paths = $paths }
}

function Edit-OperatorSetup($Current, $Base = $null, [switch]$SharedCodex) {
    $draft = $Current | ConvertTo-Json -Depth 20 | ConvertFrom-Json
    Show-OperatorSetup $draft $Base
    Write-Host '1 更换机器人凭据；2 添加群；3 修改群 ID；4 启用/停用群；5 添加成员；6 修改成员 ID；7 启用/停用成员；8 Codex 与工作目录；0 返回'
    $action = Read-SetupText '请选择'
    if ($action -eq '0') { return $null }
    if ($action -eq '8') {
        if ($null -eq $Base) { throw '路径管理需要基础配置。' }
        $paths = Read-OperatorPaths $Base $draft -ChooseCodex:(-not $SharedCodex) -SharedCodex:$SharedCodex
        if ($SharedCodex) { $paths.PSObject.Properties.Remove('CodexCommand'); $paths.PSObject.Properties.Remove('CodexHome') }
        $draft | Add-Member -NotePropertyName Paths -NotePropertyValue $paths -Force
        return $draft
    }
    if ($action -eq '1') {
        if((Get-SetupPlatform $draft) -cin @('qq','feishu','dingtalk')){
            $draft.ProtectedSecret = Read-SetupSecret
            return $draft
        }
        $draft.BotID = Read-SetupText 'Bot ID' $draft.BotID
        $draft.ProtectedSecret = Read-SetupSecret
        return $draft
    }
    if ($action -eq '2') {
        $id = Read-SetupText '新增群 ID'
        if((Get-SetupPlatform $draft) -ceq 'qq'){$id=ConvertTo-QQScope $draft.QQ.AppID $id}
        elseif((Get-SetupPlatform $draft) -cin @('feishu','dingtalk')){$id=ConvertTo-AppScope (Get-SetupPlatform $draft) $draft.BotID $id}
        Assert-SetupID $id
        $draft.Groups = @($draft.Groups) + [pscustomobject]@{ ID = $id; Enabled = $true; Members = @(Read-SetupMembers $draft.Owner) }
        return $draft
    }
    if ($action -notin @('3','4','5','6','7')) { throw '无效选项。' }
    $index = (Read-SetupCount '群编号' 1 @($draft.Groups).Count) - 1
    $group = $draft.Groups[$index]
    switch ($action) {
        '3' {
            Write-Host '群 ID 改变后视为另一个群，原群资料保留且不会迁移。请核对 ID。'
            $group.ID = Read-SetupText '新的群 ID' $group.ID
            if((Get-SetupPlatform $draft) -ceq 'qq'){$group.ID=ConvertTo-QQScope $draft.QQ.AppID $group.ID}
            elseif((Get-SetupPlatform $draft) -cin @('feishu','dingtalk')){$group.ID=ConvertTo-AppScope (Get-SetupPlatform $draft) $draft.BotID $group.ID}
        }
        '4' { Switch-SetupEnabled $group }
        '5' { $group.Members = @($group.Members) + @(Read-SetupMembers $draft.Owner) }
        { $_ -in @('6','7') } {
            if (@($group.Members).Count -eq 0) { throw '这个群还没有普通成员。' }
            $user = $group.Members[(Read-SetupCount '成员编号（按以上显示顺序）' 1 @($group.Members).Count) - 1]
            if ($action -eq '7') { Switch-SetupEnabled $user }
            else {
                Write-Host '用户 ID 改变后视为另一位用户，原资料保留且不会迁移。'
                $user.ID = Read-SetupText '新的稳定用户 ID' $user.ID
                if((Get-SetupPlatform $draft) -ceq 'qq'){$user.ID=ConvertTo-QQScope $draft.QQ.AppID $user.ID}
                elseif((Get-SetupPlatform $draft) -cin @('feishu','dingtalk')){$user.ID=ConvertTo-AppScope (Get-SetupPlatform $draft) $draft.BotID $user.ID}
            }
        }
    }
    return $draft
}

function Save-SelectedCodexUnderLock([string]$Path,$Base,[string]$Selected,[string]$ExpectedVersion) {
    # Caller owns operator.lock; also refuse writing while any service is live.
    $serviceLock=Open-OperatorLock ([IO.Path]::GetDirectoryName($Path)) 'service.lock'
    $temp=$Path+'.'+[guid]::NewGuid().ToString('N')+'.tmp'
    try {
        if (-not (Test-Path -LiteralPath $Path -PathType Leaf) -or (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() -cne $ExpectedVersion) {
            throw '设置已变更，未覆盖路径。请重新启动后选择。'
        }
        $current=Read-OperatorSetup $Path $Base
        if ($null -eq $current.PSObject.Properties['Paths']) { $current | Add-Member -NotePropertyName Paths -NotePropertyValue ([pscustomobject]@{}) }
        if ($null -ne $current.Paths.PSObject.Properties['CodexCommand']) { $current.Paths.CodexCommand=$Selected }
        else { $current.Paths | Add-Member -NotePropertyName CodexCommand -NotePropertyValue $Selected }
        Assert-OperatorSetup $current $Base
        Write-PrivateJson $temp $current
        if ((Get-Item -LiteralPath $temp).Length -gt 262144) { throw '设置文件过大，未保存路径。' }
        [IO.File]::Replace($temp,$Path,[NullString]::Value)
        Write-Host 'Codex 路径已保存；下次有效时直接启动，不再询问。'
    } finally {
        if(Test-Path -LiteralPath $temp){Remove-Item -LiteralPath $temp}
        $serviceLock.Dispose()
    }
}

function Start-OperatorService([string]$Binary, $Base, $Setup, [string]$Directory, [ValidateSet('Trial','Formal')][string]$Mode = 'Trial', [switch]$ChooseCodex, [string]$SettingsPath='', [switch]$WeComOnly, [string]$LogDirectory='') {
    $launchLock=Open-OperatorLock $Directory
    try {
    $latestPath=if($SettingsPath){$SettingsPath}else{Join-Path $Directory 'operator-setup.json'}
    if(Test-Path -LiteralPath $latestPath -PathType Leaf){$Setup=Read-OperatorSetup $latestPath $Base}
    $settingsVersion=if(Test-Path -LiteralPath $latestPath -PathType Leaf){(Get-FileHash -LiteralPath $latestPath -Algorithm SHA256).Hash.ToLowerInvariant()}else{''}
    $savedCodex=(Merge-OperatorPaths $Base $Setup).CodexCommand
    # Probe a deep copy; only a successful selection may update the saved path.
    $Setup = $Setup | ConvertTo-Json -Depth 20 | ConvertFrom-Json
    $launchAgent = Get-SetupAgent $Setup
    $selected = $null
    if ($launchAgent -cne 'agy') {
        if($null -ne $Base.PSObject.Properties['SharedCodexPaths'] -and ($ChooseCodex -or -not(Test-NativeCodexPath $savedCodex))){throw '请在共享 Codex 设置中选择有效程序。'}
        $selected = Select-NativeCodex (Merge-OperatorPaths $Base $Setup).CodexCommand -Choose:$ChooseCodex
        if ($null -eq $Setup.PSObject.Properties['Paths']) { $Setup | Add-Member -NotePropertyName Paths -NotePropertyValue ([pscustomobject]@{}) }
        $Setup.Paths | Add-Member -NotePropertyName CodexCommand -NotePropertyValue $selected -Force
    }
    $formal = $Mode -ceq 'Formal'
    $effective = New-EffectiveConfig $Base $Setup -Formal:$formal -WeComOnly:$WeComOnly
    $secure = $null
    $textSecure = $null
	$qqSecure = $null
    $startInfo = [Diagnostics.ProcessStartInfo]::new()
    $startInfo.FileName = $Binary
    $startInfo.UseShellExecute = $false
    $path = Join-Path $Directory ('.operator-run-' + [guid]::NewGuid().ToString('N') + '.json')
    try {
        Write-PrivateJson $path $effective
        $checkOutput = & $Binary -config $path -check
        if ($LASTEXITCODE -ne 0) { throw '启动检查失败；未连接。' }
        $nativeCheckOutput = & $Binary -config $path -check-native
        if ($LASTEXITCODE -ne 0) {
            if((Get-SetupAgent $Setup) -ceq 'claude'){throw 'Claude 登录、本机程序或 Windows 隔离启动检查未通过。'}
            if($launchAgent -ceq 'agy'){throw 'AGY 登录、本机程序或 Windows 隔离启动检查未通过。请先在 agy 登录。'}
            throw 'Codex 原生兼容/权限握手检查未通过；未连接群。请用 -ChooseCodex 或配置入口选择其他程序。'
        }
        try { $secure = ConvertTo-SecureString -String $Setup.ProtectedSecret -ErrorAction Stop }
        catch { throw 'Secret 无法由当前 Windows 用户解密。请在配置管理中重新输入；未连接。' }
        if ($launchAgent -cne 'agy' -and $settingsVersion -ne '' -and -not [string]::Equals([IO.Path]::GetFullPath($savedCodex),$selected,[StringComparison]::OrdinalIgnoreCase)) {
            Save-SelectedCodexUnderLock $latestPath $Base $selected $settingsVersion
        }
        # Credentials exist only in the new control process environment, never
        # parent/shell persistent variables. Native workers already filter them.
        $modeArgument = if ($formal) { '' } else { ' -acceptance-owner-only' }
        $startInfo.Arguments = '-config "' + $path + '"' + $modeArgument + ' -operator-settings "' + $latestPath + '"'
        if ($LogDirectory) {
            New-Item -ItemType Directory -Path $LogDirectory -Force | Out-Null
            $startInfo.Arguments += ' -delivery-log "' + (Join-Path $LogDirectory 'delivery.log') + '"'
        }
        $startInfo.EnvironmentVariables.Remove('CC_GROUP_BOT_ID')
        $startInfo.EnvironmentVariables.Remove('CC_GROUP_BOT_SECRET')
        if($null -ne $secure){
            $startInfo.EnvironmentVariables['CC_GROUP_BOT_ID'] = $Setup.BotID
            $startInfo.EnvironmentVariables['CC_GROUP_BOT_SECRET'] = [Net.NetworkCredential]::new('', $secure).Password
        }
        $startInfo.EnvironmentVariables.Remove('CC_GROUP_QQ_TOKEN')
        $startInfo.EnvironmentVariables.Remove('TONGXU_SMALLTALK_API_KEY')

        if ($formal) {
            Write-Host '即将启动正式多人服务：管理员及各群已登记、已启用成员可办公。Ctrl+C 停止。'
            Write-Host '本次选择启用多人运行，不代表真实群、附件及全部隔离项目已验收；请先用测试资料核验。'
        } else {
            if ($launchAgent -ceq 'agy') { Write-Host '即将连接 AGY 管理员试用。Ctrl+C 停止。正式多人运行仍关闭。' }
            else { Write-Host '即将连接管理员试用。请先完成专用 Codex 登录；Ctrl+C 停止。正式多人运行仍关闭。' }
        }
        $process = [Diagnostics.Process]::Start($startInfo)
        try {
            if ($LogDirectory) {
                Add-Content -LiteralPath (Join-Path $LogDirectory 'service.log') -Value ((Get-Date).ToUniversalTime().ToString('o') + ' started') -Encoding UTF8
            }
            $process.WaitForExit()
            if ($LogDirectory) { Add-Content -LiteralPath (Join-Path $LogDirectory 'service.log') -Value ((Get-Date).ToUniversalTime().ToString('o') + ' exited code=' + $process.ExitCode) -Encoding UTF8 }
            if ($process.ExitCode -ne 0) { throw '服务进程异常退出，请检查本机错误提示。' }
        } finally {
            if (-not $process.HasExited) { $process.WaitForExit() }
            $process.Dispose()
        }
    } finally {
        $startInfo.EnvironmentVariables.Remove('CC_GROUP_BOT_SECRET')
        $startInfo.EnvironmentVariables.Remove('TONGXU_SMALLTALK_API_KEY')
        if ($null -ne $textSecure) { $textSecure.Dispose() }
		$startInfo.EnvironmentVariables.Remove('CC_GROUP_QQ_TOKEN')
		if ($null -ne $qqSecure) { $qqSecure.Dispose() }
        if ($null -ne $secure) { $secure.Dispose() }
        if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path }
    }
    } finally { $launchLock.Dispose() }
}

function Start-OperatorTrial([string]$Binary, $Base, $Setup, [string]$Directory) {
    Start-OperatorService $Binary $Base $Setup $Directory -Mode Trial
}
