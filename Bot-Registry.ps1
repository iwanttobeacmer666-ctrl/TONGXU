# Local bot identities and paths. Loading this file never reads credentials,
# creates directories, migrates data or connects a platform.
. (Join-Path $PSScriptRoot 'Operator-Setup.ps1')

function Get-BotDataRoot([string]$ProjectRoot) {
    if (Test-InstalledLayout $ProjectRoot) { return Split-Path (Get-OperatorRuntime $ProjectRoot) -Parent }
    return [IO.Path]::GetFullPath($ProjectRoot)
}
function Assert-BotInstanceID([string]$InstanceID) {
    if ($InstanceID -cnotmatch '^(legacy|[a-f0-9]{32})$') { throw '机器人实例 ID 无效。' }
}
function Get-BotRegistry([string]$ProjectRoot) {
    $path = Join-Path (Get-BotDataRoot $ProjectRoot) 'bots.json'
    if (-not (Test-Path -LiteralPath $path)) {
        return [pscustomobject]@{Version=1;Bots=@([pscustomobject]@{ID='legacy';Name='未命名';Platform='wecom';Agent='codex'});RemovedBots=@()}
    }
    if ((Get-Item -LiteralPath $path).Length -gt 65536) { throw '机器人列表过大。' }
    $registry = Get-Content -LiteralPath $path -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($null -eq $registry.PSObject.Properties['RemovedBots']) { $registry | Add-Member -NotePropertyName RemovedBots -NotePropertyValue @() }
    if($registry.Bots -isnot [Array] -or $registry.RemovedBots -isnot [Array]){throw '机器人列表格式无效。'}
    if ($registry.Version -ne 1 -or (@($registry.Bots).Count + @($registry.RemovedBots).Count) -gt 64) { throw '机器人列表版本或数量无效。' }
    $seen = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
    foreach ($bot in (@($registry.Bots) + @($registry.RemovedBots))) {
        Assert-BotInstanceID $bot.ID
        Assert-BotName $bot.Name
        if (-not $seen.Add($bot.ID) -or $bot.Platform -cnotin @('wecom','qq','feishu','dingtalk') -or $bot.Agent -cne 'codex' -or ($bot.ID -ceq 'legacy' -and $bot.Platform -cne 'wecom')) { throw '机器人列表包含重复或未支持的配置。' }
    }
    return $registry
}
function Assert-BotName([string]$Name) {
    if (-not $Name -or $Name.Length -gt 80 -or $Name -ne $Name.Trim() -or $Name -match '[\x00-\x1f\x7f]') { throw '机器人名称应为 1 至 80 个可见字符。' }
}

function Read-SharedCodexSnapshot([string]$ProjectRoot) {
    $base=Get-OperatorBase $ProjectRoot
    $path=Join-Path (Get-BotDataRoot $ProjectRoot) 'codex-settings.json'
    $managed=Test-Path -LiteralPath $path -PathType Leaf
    $version=''
    $paths=[pscustomobject]@{CodexCommand=$base.CodexCommand;CodexHome=$base.CodexHome}
    $source=if($managed){$path}else{Join-Path (Get-OperatorRuntime $ProjectRoot) 'operator-setup.json'}
    if(Test-Path -LiteralPath $source -PathType Leaf){
        $bytes=[IO.File]::ReadAllBytes($source)
        if($bytes.Length -gt 262144 -or ($managed -and $bytes.Length -gt 16384)){throw '共享 Codex 设置过大。'}
        $value=[Text.Encoding]::UTF8.GetString($bytes).TrimStart([char]0xfeff)|ConvertFrom-Json
        $hasher=[Security.Cryptography.SHA256]::Create()
        try{$version=([BitConverter]::ToString($hasher.ComputeHash($bytes))).Replace('-','').ToLowerInvariant()}finally{$hasher.Dispose()}
        if($managed -and ($value.Version -ne 1 -or $null -eq $value.PSObject.Properties['Paths'])){throw '共享 Codex 设置版本无效。'}
        if($null -ne $value.PSObject.Properties['Paths']){
            foreach($key in @('CodexCommand','CodexHome')){
                if($null -ne $value.Paths.PSObject.Properties[$key]){
                    if($value.Paths.$key -isnot [string] -or -not $value.Paths.$key){throw '共享 Codex 路径无效。'}
                    $paths.$key=$value.Paths.$key
                }elseif($managed){throw '共享 Codex 路径缺失。'}
            }
            if($managed){foreach($field in $value.Paths.PSObject.Properties){if($field.Name -notin @('CodexCommand','CodexHome')){throw '共享 Codex 字段无效。'}}}
        }
    }
    $prefix=if($managed){'shared:'}else{'legacy:'}
    return [pscustomobject]@{Paths=$paths;Managed=$managed;Version=($prefix+$version)}
}

function Save-SharedCodexSettings([string]$ProjectRoot,$Request,[string]$Binary,[switch]$NativeCheck) {
    foreach($field in $Request.PSObject.Properties){if($field.Name -notin @('Version','Paths')){throw '共享 Codex 字段无效。'}}
    if($null -eq $Request.PSObject.Properties['Version'] -or $null -eq $Request.PSObject.Properties['Paths']){throw '共享 Codex 设置字段缺失。'}
    foreach($field in $Request.Paths.PSObject.Properties){if($field.Name -notin @('CodexCommand','CodexHome') -or $field.Value -isnot [string]){throw '共享 Codex 路径无效。'}}
    foreach($key in @('CodexCommand','CodexHome')){if($null -eq $Request.Paths.PSObject.Properties[$key] -or -not $Request.Paths.$key){throw '共享 Codex 路径缺失。'}}
    $root=Get-BotDataRoot $ProjectRoot
    $registryLock=Open-OperatorLock $root 'bots.lock'
    $leases=[Collections.Generic.List[IDisposable]]::new()
    $temp=Join-Path $root ('.codex-settings-'+[guid]::NewGuid().ToString('N')+'.tmp')
    try{
        if((Read-SharedCodexSnapshot $ProjectRoot).Version -cne $Request.Version){throw '共享设置版本冲突，请刷新。'}
        $registry=Get-BotRegistry $ProjectRoot
        $contexts=@((@($registry.Bots)+@($registry.RemovedBots))|ForEach-Object{Get-BotContext $ProjectRoot $_.ID $registry -IncludeRemoved})
        foreach($context in $contexts){
            New-Item -ItemType Directory -Path $context.Runtime -Force|Out-Null
            $leases.Add((Open-OperatorLock $context.Runtime 'launcher.lock'))
            $leases.Add((Open-OperatorLock $context.Runtime 'operator.lock'))
            $leases.Add((Open-OperatorLock $context.Runtime 'service.lock'))
        }
        if((Read-SharedCodexSnapshot $ProjectRoot).Version -cne $Request.Version){throw '共享设置版本冲突，请刷新。'}
        if(-not(Test-NativeCodexPath $Request.Paths.CodexCommand)){throw 'Codex 程序不可用，请选择已有原生 exe。'}
        $null=Assert-LocalSetupPath (Split-Path $Request.Paths.CodexCommand -Parent) -AllowDriveRoot
        $null=Assert-LocalSetupPath $Request.Paths.CodexHome
        if((Get-Item -LiteralPath $Request.Paths.CodexCommand -Force).Attributes -band [IO.FileAttributes]::ReparsePoint){throw 'Codex 程序不能通过链接指定。'}
        foreach($context in $contexts){
            $candidate=$context.Base|ConvertTo-Json -Depth 20|ConvertFrom-Json
            $candidate|Add-Member -NotePropertyName SharedCodexPaths -NotePropertyValue $Request.Paths -Force
            $setup=Read-OperatorSetup $context.Settings $context.Base
            foreach($state in @($setup,(Merge-BotPendingSettings $context $setup))){
                $effective=Merge-OperatorPaths $candidate $state
                foreach($key in @('DataDir','WorkDir','SoftwareDir','StateDir')){
                    if(Test-SetupOverlap $Request.Paths.CodexHome $effective.$key){throw '共享 Codex 目录不能与机器人数据目录重叠。'}
                }
            }
            if(Test-SetupOverlap $Request.Paths.CodexHome $context.Settings){throw '共享 Codex 目录不能包含机器人配置。'}
            if($null -ne $setup){
                Assert-OperatorPaths $candidate $setup
                $future=Merge-BotPendingSettings $context $setup
                Test-EffectiveConfig $Binary $candidate $future $context.Runtime
            }
        }
        # Validate paths even when the very first robot has no platform credentials.
        $probe=Get-OperatorBase $ProjectRoot
        $probe.Owner='local-codex-path-check';$probe.Groups=@()
        $probe|Add-Member -NotePropertyName Members -NotePropertyValue @{} -Force
        $probe.CodexCommand=$Request.Paths.CodexCommand;$probe.CodexHome=$Request.Paths.CodexHome
        Write-PrivateJson $temp $probe
        $null=& $Binary -config $temp -check
        if($LASTEXITCODE -ne 0){throw '共享 Codex 路径校验未通过。'}
        if($NativeCheck){
            $null=& $Binary -config $temp -check-native 2>$null
            if($LASTEXITCODE -ne 0){throw 'Codex 原生兼容检查未通过，原设置保留。'}
        }
        Write-PrivateJson $temp ([pscustomobject]@{Version=1;Paths=$Request.Paths})
        $path=Join-Path $root 'codex-settings.json'
        if(Test-Path -LiteralPath $path){[IO.File]::Replace($temp,$path,($path+'.backup-'+[guid]::NewGuid().ToString('N')))}else{[IO.File]::Move($temp,$path)}
    }finally{if(Test-Path -LiteralPath $temp){Remove-Item -LiteralPath $temp};foreach($lease in $leases){$lease.Dispose()};$registryLock.Dispose()}
}

function Get-CodexInstallSource([string]$Path) {
    $full=[IO.Path]::GetFullPath($Path)
    # Desktop folders are opaque hashes, not sortable version numbers.
    if($full -match '^(.*\\OpenAI\\Codex\\bin)\\[^\\]+\\codex\.exe$'){return $Matches[1].ToLowerInvariant()}
    if($full -match '^(.*\\node_modules\\@openai)\\codex(?:-win32-(?:x64|arm64))?\\(?:node_modules\\@openai\\codex-win32-(?:x64|arm64)\\)?vendor\\.+\\codex\.exe$'){return $Matches[1].ToLowerInvariant()}
    return ''
}

function Repair-SharedCodexPath([string]$ProjectRoot,[string]$Binary) {
    $snapshot=Read-SharedCodexSnapshot $ProjectRoot
    if(Test-NativeCodexPath $snapshot.Paths.CodexCommand){return [pscustomobject]@{Success=$true;State='ready';Message=''}}
    $source=Get-CodexInstallSource $snapshot.Paths.CodexCommand
    $candidates=@(Find-NativeCodex|Where-Object {$source -and (Get-CodexInstallSource $_) -ceq $source})
    if($candidates.Count -ne 1){return [pscustomobject]@{Success=$true;State='manual';Message='Codex 旧路径已失效；未找到唯一的同来源程序，请在共享 Codex 设置中选择。'}}
    try{
        Save-SharedCodexSettings $ProjectRoot ([pscustomobject]@{Version=$snapshot.Version;Paths=[pscustomobject]@{CodexCommand=$candidates[0];CodexHome=$snapshot.Paths.CodexHome}}) $Binary -NativeCheck
        return [pscustomobject]@{Success=$true;State='repaired';Message='已找到并验证更新后的 Codex 程序；原登录目录和机器人配置保留，未自动启动服务。'}
    }catch{
        if($_.Exception.Message -match '正在|锁|冲突'){return [pscustomobject]@{Success=$true;State='waiting';Message='Codex 路径待修复；请停止全部机器人，软件会再次自动检查。'}}
        return [pscustomobject]@{Success=$true;State='incompatible';Message='找到 Codex 程序，但兼容或目录检查未通过；原设置保留，请在共享 Codex 设置中核对。'}
    }
}
function Read-SharedClaudeSnapshot([string]$ProjectRoot) {
    $path=Join-Path (Get-BotDataRoot $ProjectRoot) 'claude-settings.json'
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
        $command=Get-Command claude.exe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
        $source=if($null -ne $command){$command.Source}else{''}
        return [pscustomobject]@{Version='';Paths=[pscustomobject]@{ClaudeCommand=$source;ClaudeProfile=''}}
    }
    $file=Get-Item -LiteralPath $path -Force
    if ($file.Length -gt 16384 -or ($file.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw '共享 Claude 设置无效。' }
    $bytes=[IO.File]::ReadAllBytes($path)
    $value=[Text.Encoding]::UTF8.GetString($bytes)|ConvertFrom-Json
    if ($value.Version -ne 1 -or $null -eq $value.Paths -or @($value.Paths.PSObject.Properties).Count -ne 2) { throw '共享 Claude 设置无效。' }
    foreach($key in @('ClaudeCommand','ClaudeProfile')) {
        if($null -eq $value.Paths.PSObject.Properties[$key] -or $value.Paths.$key -isnot [string] -or ($key -eq 'ClaudeCommand' -and -not $value.Paths.$key)){throw '共享 Claude 路径无效。'}
    }
    $hash=[Security.Cryptography.SHA256]::Create()
    try{$version=([BitConverter]::ToString($hash.ComputeHash($bytes))).Replace('-','').ToLowerInvariant()}finally{$hash.Dispose()}
    return [pscustomobject]@{Version=$version;Paths=$value.Paths}
}

function Save-SharedClaudeSettings([string]$ProjectRoot,$Request,[string]$Binary) {
    $root=Get-BotDataRoot $ProjectRoot
    $lock=Open-OperatorLock $root 'bots.lock'
    $temp=Join-Path $root ('.claude-settings-'+[guid]::NewGuid().ToString('N')+'.tmp')
    try {
        if((Read-SharedClaudeSnapshot $ProjectRoot).Version -cne $Request.Version){throw '共享设置版本冲突，请刷新。'}
        if(@($Request.PSObject.Properties).Count -ne 2 -or @($Request.Paths.PSObject.Properties).Count -ne 2){throw '共享 Claude 字段无效。'}
        foreach($key in @('ClaudeCommand','ClaudeProfile')){
            if($null -eq $Request.Paths.PSObject.Properties[$key] -or $Request.Paths.$key -isnot [string] -or ($key -eq 'ClaudeCommand' -and -not $Request.Paths.$key)){throw '共享 Claude 路径无效。'}
            if($Request.Paths.$key){$null=Assert-LocalSetupPath (Split-Path $Request.Paths.$key -Parent) -AllowDriveRoot}
        }
        $registry=Get-BotRegistry $ProjectRoot
        foreach($bot in @($registry.Bots)+@($registry.RemovedBots)){
            if(-not $Request.Paths.ClaudeProfile){break}
            $context=Get-BotContext $ProjectRoot $bot.ID $registry -IncludeRemoved
            $setup=Read-OperatorSetup $context.Settings $context.Base
            $effective=Merge-OperatorPaths $context.Base $setup
            foreach($protected in @($effective.DataDir,$effective.WorkDir,$effective.SoftwareDir,$effective.StateDir,$effective.CodexHome)+@($effective.ToolRoots)){
                if($protected -and (Test-SetupOverlap $Request.Paths.ClaudeProfile $protected)){throw 'Claude 外部配置应放在机器人资料、工作区及工具目录之外。'}
            }
        }
        $claudeArgs=@('-claude-command',$Request.Paths.ClaudeCommand)
        if($Request.Paths.ClaudeProfile){$claudeArgs+=@('-check-claude-profile',$Request.Paths.ClaudeProfile)}
        $null=& $Binary @claudeArgs 2>$null
        if($LASTEXITCODE -ne 0){throw 'Claude 程序或外部配置校验失败。'}
        Write-PrivateJson $temp ([pscustomobject]@{Version=1;Paths=$Request.Paths})
        $path=Join-Path $root 'claude-settings.json'
        if(Test-Path -LiteralPath $path){[IO.File]::Replace($temp,$path,[NullString]::Value)}else{[IO.File]::Move($temp,$path)}
    } finally {
        if(Test-Path -LiteralPath $temp){Remove-Item -LiteralPath $temp}
        $lock.Dispose()
    }
}

function Get-BotContext([string]$ProjectRoot, [string]$InstanceID='legacy', $Registry=$null, [switch]$IncludeRemoved) {
    Assert-BotInstanceID $InstanceID
    if ($null -eq $Registry) { $Registry = Get-BotRegistry $ProjectRoot }
    $records = @($Registry.Bots)
    if ($IncludeRemoved -and $null -ne $Registry.PSObject.Properties['RemovedBots']) { $records += @($Registry.RemovedBots) }
    $bot = @($records | Where-Object { $_.ID -ceq $InstanceID })
    if ($bot.Count -ne 1) { throw '机器人不存在，请刷新列表。' }
    $base = Get-OperatorBase $ProjectRoot
    # One managed executable/account; never import the personal desktop's auth.
    $shared = Read-SharedCodexSnapshot $ProjectRoot
    $base.CodexCommand = $shared.Paths.CodexCommand
    $base.CodexHome = $shared.Paths.CodexHome
    if($shared.Managed){$base|Add-Member -NotePropertyName SharedCodexPaths -NotePropertyValue $shared.Paths -Force}
    try{
        $claude=Read-SharedClaudeSnapshot $ProjectRoot
        $base|Add-Member -NotePropertyName SharedClaudePaths -NotePropertyValue $claude.Paths -Force
    }
    catch { Write-Verbose '共享 Claude 设置无法读取。' }
    if ($InstanceID -ceq 'legacy') {
        $runtime = Get-OperatorRuntime $ProjectRoot
        $settings = Join-Path $runtime 'operator-setup.json'
    } else {
        $runtime = Join-Path (Join-Path (Get-BotDataRoot $ProjectRoot) 'bots') $InstanceID
        $settings = Join-Path $runtime 'config.json'
        foreach ($entry in @(@('DataDir','files'),@('WorkDir','work'),@('SoftwareDir','software'),@('StateDir','state'))) {
            $base.($entry[0]) = Join-Path $runtime $entry[1]
        }
    }
    $null = Assert-LocalSetupPath $runtime
    return [pscustomobject]@{ID=$InstanceID;Name=$bot[0].Name;Platform=$bot[0].Platform;Runtime=$runtime;Settings=$settings;Base=$base;Logs=(Join-Path $runtime 'logs')}
}
function Save-BotRegistry([string]$ProjectRoot, $Registry) {
    $path = Join-Path (Get-BotDataRoot $ProjectRoot) 'bots.json'
    $temp = $path + '.' + [guid]::NewGuid().ToString('N') + '.tmp'
    try {
        Write-PrivateJson $temp $Registry
        if((Get-Item -LiteralPath $temp).Length -gt 65536){throw '机器人列表或删除清单过大；未保存，请先核查资料。'}
        if (Test-Path -LiteralPath $path) {
            $backup = $path + '.backup-' + [guid]::NewGuid().ToString('N')
            [IO.File]::Replace($temp, $path, $backup)
        } else {
            # Registration references the original settings in place. Keep a
            # backup before the first registry write, but never rewrite them.
            $legacy = Join-Path (Get-OperatorRuntime $ProjectRoot) 'operator-setup.json'
            if (Test-Path -LiteralPath $legacy) { [IO.File]::Copy($legacy, $legacy + '.backup-' + [guid]::NewGuid().ToString('N'), $false) }
            [IO.File]::Move($temp, $path)
        }
    } finally { if (Test-Path -LiteralPath $temp) { Remove-Item -LiteralPath $temp } }
}
function Update-BotRegistry([string]$ProjectRoot, [string]$InstanceID, [string]$Name, [switch]$Create, [ValidateSet('wecom','qq','feishu','dingtalk')][string]$Platform='wecom') {
    Assert-BotName $Name
    if($Platform -cnotin @('wecom','qq','feishu','dingtalk')){throw '不支持的消息平台。'}
    $root = Get-BotDataRoot $ProjectRoot
    $lock = Open-OperatorLock $root 'bots.lock'
    try {
        $registry = Get-BotRegistry $ProjectRoot
        if ($Create) {
            if ((@($registry.Bots).Count + @($registry.RemovedBots).Count) -ge 64) { throw '最多保存 64 个机器人配置（含已移除）。' }
            $InstanceID = [guid]::NewGuid().ToString('N')
            $registry.Bots = @($registry.Bots) + [pscustomobject]@{ID=$InstanceID;Name=$Name;Platform=$Platform;Agent='codex'}
        } else {
            $context = Get-BotContext $ProjectRoot $InstanceID $registry
            ($registry.Bots | Where-Object { $_.ID -ceq $context.ID }).Name = $Name
        }
        $context = Get-BotContext $ProjectRoot $InstanceID $registry
        New-Item -ItemType Directory -Path $context.Runtime -Force | Out-Null
        Save-BotRegistry $ProjectRoot $registry
        return $context
    } finally { $lock.Dispose() }
}

function Open-BotBindingLock([string]$Root,[string]$Platform,[string]$BotID) {
    $hasher=[Security.Cryptography.SHA256]::Create()
    try{$key=[BitConverter]::ToString($hasher.ComputeHash([Text.Encoding]::UTF8.GetBytes($Platform+':'+$BotID))).Replace('-','')}
    finally{$hasher.Dispose()}
    try{return [IO.FileStream]::new((Join-Path $Root ('bind-'+$key+'.lock')),[IO.FileMode]::OpenOrCreate,[IO.FileAccess]::ReadWrite,[IO.FileShare]::None,4096,[IO.FileOptions]::DeleteOnClose)}
    catch{throw '此机器人正在绑定或保存，请稍后重试。'}
}

function Assert-BotIsolation([string]$ProjectRoot, $Context, $Setup) {
    if ((Get-SetupPlatform $Setup) -cne $Context.Platform) { throw '机器人平台不能更换；请新增机器人。' }
    $config = Merge-OperatorPaths $Context.Base $Setup
    $dataPaths = @('DataDir','WorkDir','SoftwareDir','StateDir')
    $currentPaths = $dataPaths
    if($config.CodexHome){$currentPaths += 'CodexHome'}
    if ($Context.ID -cne 'legacy') {
        if ($null -eq $Setup -or $null -eq $Setup.PSObject.Properties['InstanceID'] -or $Setup.InstanceID -cne $Context.ID) { throw '机器人配置身份不匹配。' }
        foreach ($key in @('CodexCommand','CodexHome')) {
            if ((Get-SetupAgent $Setup) -ceq 'agy' -and -not $config.$key -and -not $Context.Base.$key) { continue }
            if ([IO.Path]::GetFullPath($config.$key) -ine [IO.Path]::GetFullPath($Context.Base.$key)) { throw 'Codex 程序和账号应使用共享设置。' }
        }
    }
    foreach ($key in $currentPaths) {
        if (Test-SetupOverlap $config.$key $Context.Settings) { throw '数据或认证目录不能包含机器人配置文件。' }
    }
    $isolationRegistry = Get-BotRegistry $ProjectRoot
    foreach ($bot in (@($isolationRegistry.Bots) + @($isolationRegistry.RemovedBots))) {
        if ($bot.ID -ceq $Context.ID) { continue }
        $other = Get-BotContext $ProjectRoot $bot.ID $isolationRegistry -IncludeRemoved
        $otherSetup = Read-OperatorSetup $other.Settings $other.Base
        $otherPending = Merge-BotPendingSettings $other $otherSetup
        $otherConfig = Merge-OperatorPaths $other.Base $otherPending
        $activeConfig = Merge-OperatorPaths $other.Base $otherSetup
        if ($other.Platform -ceq $Context.Platform -and $null -ne $otherSetup -and $null -ne $Setup -and $otherSetup.BotID -ceq $Setup.BotID) { throw '同一平台机器人 ID 已被另一实例使用。' }
        if ($other.Platform -ceq $Context.Platform -and $null -ne $otherPending -and $null -ne $Setup -and $otherPending.BotID -ceq $Setup.BotID) { throw '同一平台机器人 ID 已被另一实例的待重启配置使用。' }
        $otherPaths=$dataPaths
        if($otherConfig.CodexHome){$otherPaths += 'CodexHome'}
        foreach ($key in $currentPaths) {
            foreach ($otherKey in $otherPaths) {
                if ($key -ceq 'CodexHome' -and $otherKey -ceq 'CodexHome' -and [IO.Path]::GetFullPath($config.$key).TrimEnd('\') -ieq [IO.Path]::GetFullPath($otherConfig.$otherKey).TrimEnd('\')) { continue }
                if (Test-SetupOverlap $config.$key $otherConfig.$otherKey) { throw '机器人数据目录不能与其他机器人重叠；仅允许共享 Codex 账号目录。' }
            }
            if (Test-SetupOverlap $config.$key $other.Settings) { throw '机器人目录不能包含其他机器人配置。' }
            foreach ($activeKey in @('DataDir','WorkDir','SoftwareDir','StateDir')) {
                if (Test-SetupOverlap $config.$key $activeConfig.$activeKey) { throw '机器人目录不能与其他机器人的当前目录重叠。' }
            }
        }
    }
}

function Merge-BotPendingSettings($Context, $Setup, [byte[]]$PendingBytes=$null) {
    $path = Join-Path $Context.Runtime 'next-config.json'
    if ($null -eq $PendingBytes -and -not (Test-Path -LiteralPath $path)) { return $Setup }
    if ($null -eq $PendingBytes) { $PendingBytes=[IO.File]::ReadAllBytes($path) }
    if ($null -eq $Setup -or $PendingBytes.Length -gt 65536) { throw '待重启配置无效。' }
    $pending = [Text.Encoding]::UTF8.GetString($PendingBytes).TrimStart([char]0xfeff) | ConvertFrom-Json
    if ($pending.Version -ne 1) { throw '待重启配置版本无效。' }
    $merged = $Setup | ConvertTo-Json -Depth 20 | ConvertFrom-Json
    foreach ($field in $pending.Fields.PSObject.Properties) {
        if ($field.Name -notin @('BotID','ProtectedSecret','RobotCode','QQ','Paths','AgentSettings','WeComChat')) { throw '待重启配置字段无效。' }
        $merged | Add-Member -NotePropertyName $field.Name -NotePropertyValue $field.Value -Force
    }
    Assert-OperatorSetup $merged $Context.Base
    return $merged
}

function Write-BotPendingSettings($Context, $Setup) {
    $fields=[ordered]@{}
    foreach($key in @('BotID','ProtectedSecret','RobotCode','QQ','Paths','AgentSettings','WeComChat')) {
        if($null -ne $Setup.PSObject.Properties[$key]){$fields[$key]=$Setup.$key}
    }
    $path=Join-Path $Context.Runtime 'next-config.json'
    $temp=$path+'.'+[guid]::NewGuid().ToString('N')+'.tmp'
    try {
        Write-PrivateJson $temp ([pscustomobject]@{Version=1;Fields=[pscustomobject]$fields})
        if((Get-Item -LiteralPath $temp).Length -gt 65536){throw '待重启配置过大。'}
        if(Test-Path -LiteralPath $path){[IO.File]::Replace($temp,$path,[NullString]::Value)}else{[IO.File]::Move($temp,$path)}
    } finally {if(Test-Path -LiteralPath $temp){Remove-Item -LiteralPath $temp}}
}

function Complete-BotPendingSettings($Context) {
    $path=Join-Path $Context.Runtime 'next-config.json'
    if(Test-Path -LiteralPath $path){[IO.File]::Move($path,$path+'.applied-'+[guid]::NewGuid().ToString('N'))}
}

function Apply-BotPendingSettings([string]$ProjectRoot,$Context,[string]$Binary) {
    if(-not(Test-Path -LiteralPath (Join-Path $Context.Runtime 'next-config.json'))){return}
    $pendingLock=Open-OperatorLock $Context.Runtime 'pending.lock'
    $registryLock=$null
    try {
        function Read-SetupText([string]$Prompt,[string]$Default='') { if($Prompt.StartsWith('确认保存')){return 'SAVE'};throw '待重启配置需要重新核对。' }
        $registryLock=Open-OperatorLock (Get-BotDataRoot $ProjectRoot) 'bots.lock'
        $snapshot=Read-OperatorSnapshot $Context.Settings $Context.Base
        $merged=Merge-BotPendingSettings $Context $snapshot.Setup
        Assert-BotIsolation $ProjectRoot $Context $merged
        $saved=Save-OperatorSetup $Context.Settings $merged $Context.Base $Binary $snapshot.Version
        if(-not $saved){throw '待重启配置未应用，未启动。'}
        Complete-BotPendingSettings $Context
    } finally {if($null -ne $registryLock){$registryLock.Dispose()};$pendingLock.Dispose()}
}

# Lifecycle writes use the same registry -> launcher -> operator -> service
# lock order as shared settings. Only a stopped instance may leave the list.
function Set-BotRemoved([string]$ProjectRoot,[string]$InstanceID,[switch]$Restore,[switch]$CheckOnly) {
    $registryLock=Open-OperatorLock (Get-BotDataRoot $ProjectRoot) 'bots.lock'
    $leases=[Collections.Generic.List[IDisposable]]::new()
    try {
        $registry=Get-BotRegistry $ProjectRoot
        $source=if($Restore){@($registry.RemovedBots)}else{@($registry.Bots)}
        $record=@($source|Where-Object {$_.ID -ceq $InstanceID})
        if($record.Count -ne 1){throw '机器人不存在，请刷新列表。'}
        $record=$record[0]
        if($Restore -and $null -ne $record.PSObject.Properties['DeleteStarted'] -and $record.DeleteStarted){throw '已开始彻底删除，不能恢复；请重试清理。'}
        $context=Get-BotContext $ProjectRoot $InstanceID $registry -IncludeRemoved
        New-Item -ItemType Directory -Path $context.Runtime -Force|Out-Null
        foreach($name in @('launcher.lock','pending.lock','operator.lock','service.lock')){$leases.Add((Open-OperatorLock $context.Runtime $name))}
        if($CheckOnly){return}
        if($Restore){
            # Recheck identity/path collisions before making a retained bot active.
            $setup=Read-OperatorSetup $context.Settings $context.Base
            if($null -ne $setup){Assert-BotIsolation $ProjectRoot $context (Merge-BotPendingSettings $context $setup)}
            $registry.RemovedBots=@($registry.RemovedBots|Where-Object {$_.ID -cne $InstanceID})
            $registry.Bots=@($registry.Bots)+$record
        }else{
            $registry.Bots=@($registry.Bots|Where-Object {$_.ID -cne $InstanceID})
            $record|Add-Member -NotePropertyName RemovedAt -NotePropertyValue ([DateTime]::UtcNow.ToString('o')) -Force
            $registry.RemovedBots=@($registry.RemovedBots)+$record
        }
        Save-BotRegistry $ProjectRoot $registry
    }finally{foreach($lease in $leases){$lease.Dispose()};$registryLock.Dispose()}
}

function Get-BotDeletionPlan([string]$ProjectRoot,[string]$InstanceID,$Registry=$null) {
    if($null -eq $Registry){$Registry=Get-BotRegistry $ProjectRoot}
    $record=@($Registry.RemovedBots|Where-Object {$_.ID -ceq $InstanceID})
    if($record.Count -ne 1){throw '请先移除机器人，再彻底删除。'}
    $context=Get-BotContext $ProjectRoot $InstanceID $Registry -IncludeRemoved
    $protected=[Collections.Generic.List[string]]::new()
    $preserved=[Collections.Generic.List[object]]::new()
    $shared=Read-SharedCodexSnapshot $ProjectRoot
    $protected.Add($shared.Paths.CodexHome)
    $protected.Add($shared.Paths.CodexCommand)
    $preserved.Add([pscustomobject]@{Path=$shared.Paths.CodexHome;Reason='共享登录及原生会话，保留。'})
    $preserved.Add([pscustomobject]@{Path=$shared.Paths.CodexCommand;Reason='共享 Codex 程序，保留。'})
    $started=$null -ne $record[0].PSObject.Properties['DeleteStarted'] -and $record[0].DeleteStarted
    if($started){
        # A prior attempt may already have deleted config.json. Preserve its
        # original ownership decisions and never expand the approved scope.
        foreach($entry in $record[0].PreservedPaths){$protected.Add($entry.Path);$preserved.Add($entry)}
    }
    # Both active and pending paths, including removed bots, retain ownership.
    foreach($bot in (@($Registry.Bots)+@($Registry.RemovedBots))){
        $other=Get-BotContext $ProjectRoot $bot.ID $Registry -IncludeRemoved
        foreach($tool in $other.Base.ToolRoots){$protected.Add($tool)}
        $setup=Read-OperatorSetup $other.Settings $other.Base
        foreach($state in @($setup,(Merge-BotPendingSettings $other $setup))){
            $effective=Merge-OperatorPaths $other.Base $state
            foreach($key in @('DataDir','WorkDir','SoftwareDir','StateDir','CodexHome')){
                $path=$effective.$key
                if($bot.ID -cne $InstanceID){$protected.Add($path)}
                elseif($key -eq 'CodexHome' -or $context.ID -eq 'legacy' -or [IO.Path]::GetFullPath($path).TrimEnd('\') -ine [IO.Path]::GetFullPath($context.Base.$key).TrimEnd('\')){
                    $protected.Add($path)
                    $preserved.Add([pscustomobject]@{Path=$path;Reason='用户指定、共享或无法确认由软件独占的目录，保留。'})
                }
            }
        }
        if($bot.ID -cne $InstanceID){$protected.Add($other.Runtime)}
    }
    $deletions=[Collections.Generic.List[string]]::new()
    if(Test-Path -LiteralPath $context.Runtime){
        foreach($entry in @(Get-ChildItem -LiteralPath $context.Runtime -Force)){
            if($entry.Name -in @('launcher.lock','pending.lock','operator.lock','service.lock')){continue}
            if($started -and $record[0].DeletionScope -notcontains $entry.FullName){
                $preserved.Add([pscustomobject]@{Path=$entry.FullName;Reason='不在此前确认的删除范围内，保留。'})
                continue
            }
            # The legacy runtime also hosts app-wide data: allow only known bot files.
            if($context.ID -eq 'legacy' -and $entry.Name -notmatch '^(operator-setup\.json(\.backup-[a-f0-9]+)?|next-config\.json(\.applied-[a-f0-9]+)?|logs)$'){
                $preserved.Add([pscustomobject]@{Path=$entry.FullName;Reason='应用共享文件或无法确认归属，保留。'})
                continue
            }
            $reason=''
            foreach($path in $protected){if(Test-SetupOverlap $entry.FullName $path){$reason='与保留或其他机器人的目录重叠。';break}}
            if(-not $reason){try{Assert-BotDeletionTree $context.Runtime $entry.FullName}catch{$reason='路径包含链接或归属无法安全确认。'}}
            if($reason){$preserved.Add([pscustomobject]@{Path=$entry.FullName;Reason=$reason})}else{$deletions.Add($entry.FullName)}
        }
    }
    $deleted=@();$failed=@()
    if($null -ne $record[0].PSObject.Properties['DeletedPaths']){$deleted=@($record[0].DeletedPaths)}
    if($null -ne $record[0].PSObject.Properties['FailedPaths']){$failed=@($record[0].FailedPaths)}
    $plan=[pscustomobject]@{ID=$InstanceID;Name=$record[0].Name;DeletePaths=@($deletions|Sort-Object);KeepPaths=@($preserved|Sort-Object Path -Unique);DeletedPaths=$deleted;FailedPaths=$failed}
    $bytes=[Text.Encoding]::UTF8.GetBytes(($plan|ConvertTo-Json -Depth 8 -Compress))
    $hash=[Security.Cryptography.SHA256]::Create()
    try{$version=([BitConverter]::ToString($hash.ComputeHash($bytes))).Replace('-','').ToLowerInvariant()}finally{$hash.Dispose()}
    $plan|Add-Member -NotePropertyName Version -NotePropertyValue $version
    return $plan
}

function Assert-BotDeletionTree([string]$Root,[string]$Path) {
    $rootPath=Assert-LocalSetupPath $Root
    $full=[IO.Path]::GetFullPath($Path)
    if(-not $full.StartsWith($rootPath.TrimEnd('\')+'\',[StringComparison]::OrdinalIgnoreCase)){throw '删除路径不属于机器人目录。'}
    $null=Assert-LocalSetupPath (Split-Path $full -Parent)
    if(-not(Test-Path -LiteralPath $full)){return}
    $item=Get-Item -LiteralPath $full -Force
    if($item.Attributes -band [IO.FileAttributes]::ReparsePoint){throw '不能删除链接路径。'}
    if($item.PSIsContainer){foreach($child in @(Get-ChildItem -LiteralPath $full -Force)){Assert-BotDeletionTree $Root $child.FullName}}
}

function Remove-BotDeletionTree([string]$Root,[string]$Path) {
    # Never traverse a junction. Revalidate every entry immediately before use.
    Assert-BotDeletionTree $Root $Path
    if(-not(Test-Path -LiteralPath $Path)){return}
    $item=Get-Item -LiteralPath $Path -Force
    if($item.PSIsContainer){foreach($child in @(Get-ChildItem -LiteralPath $Path -Force)){Remove-BotDeletionTree $Root $child.FullName};[IO.Directory]::Delete($Path,$false)}
    else{[IO.File]::Delete($Path)}
}

function Remove-BotPermanently([string]$ProjectRoot,[string]$InstanceID,$Request) {
    foreach($field in $Request.PSObject.Properties){if($field.Name -notin @('Name','Version')){throw '删除请求字段无效。'}}
    $registryLock=Open-OperatorLock (Get-BotDataRoot $ProjectRoot) 'bots.lock'
    $leases=[Collections.Generic.List[IDisposable]]::new()
    try{
        $registry=Get-BotRegistry $ProjectRoot
        $context=Get-BotContext $ProjectRoot $InstanceID $registry -IncludeRemoved
        foreach($name in @('launcher.lock','pending.lock','operator.lock','service.lock')){$leases.Add((Open-OperatorLock $context.Runtime $name))}
        $plan=Get-BotDeletionPlan $ProjectRoot $InstanceID $registry
        if($Request.Name -cne $plan.Name -or $Request.Version -cne $plan.Version){throw '删除名称或预览版本不匹配，请刷新后确认。'}
        $record=@($registry.RemovedBots|Where-Object {$_.ID -ceq $InstanceID})[0]
        $record|Add-Member -NotePropertyName DeletionScope -NotePropertyValue @($plan.DeletePaths) -Force
        $record|Add-Member -NotePropertyName PreservedPaths -NotePropertyValue @($plan.KeepPaths) -Force
        $record|Add-Member -NotePropertyName DeleteStarted -NotePropertyValue $true -Force
        $record|Add-Member -NotePropertyName DeletedPaths -NotePropertyValue @($plan.DeletedPaths) -Force
        $record|Add-Member -NotePropertyName FailedPaths -NotePropertyValue @() -Force
        # Reserve room for the largest possible receipt before deleting files.
        $receiptProbe=$registry|ConvertTo-Json -Depth 20|ConvertFrom-Json
        $probeRecord=@($receiptProbe.RemovedBots|Where-Object {$_.ID -ceq $InstanceID})[0]
        $probeRecord.DeletedPaths=@($record.DeletedPaths)+@($plan.DeletePaths)
        $probeRecord.FailedPaths=@($plan.DeletePaths)
        if([Text.Encoding]::UTF8.GetByteCount(($receiptProbe|ConvertTo-Json -Depth 20)) -gt 65536){throw '删除清单过大；未删除，请先人工核查。'}
        Save-BotRegistry $ProjectRoot $registry
        foreach($path in $plan.DeletePaths){
            try{Remove-BotDeletionTree $context.Runtime $path;$record.DeletedPaths=@($record.DeletedPaths)+$path}
            catch{$record.FailedPaths=@($record.FailedPaths)+$path}
            Save-BotRegistry $ProjectRoot $registry
        }
        $success=@($record.FailedPaths).Count -eq 0
        $result=[pscustomobject]@{Success=$success;DeletedPaths=@($record.DeletedPaths);FailedPaths=@($record.FailedPaths);KeepPaths=$plan.KeepPaths;Message=$(if($success){'机器人记录已彻底删除；清单中保留的共享或自定义资料未删除。'}else{'部分文件删除失败，已保留记录；请查看清单并重试。'})}
        if($success){$registry.RemovedBots=@($registry.RemovedBots|Where-Object {$_.ID -cne $InstanceID});Save-BotRegistry $ProjectRoot $registry}
        return $result
    }finally{foreach($lease in $leases){$lease.Dispose()};$registryLock.Dispose()}
}
