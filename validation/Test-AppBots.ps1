param([string]$ProjectRoot=(Split-Path $PSScriptRoot -Parent),[string]$Binary=(Join-Path (Split-Path $PSScriptRoot -Parent) 'bin\group-assistant.exe'))
$ErrorActionPreference='Stop'
. (Join-Path $ProjectRoot 'Bot-Registry.ps1')
function Assert-AppBot([bool]$Value,[string]$Message){if(-not $Value){throw $Message}}
$fixture=Join-Path $PSScriptRoot ('app-bots\fixture-'+[guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path (Join-Path $fixture 'runtime'),(Join-Path $fixture 'bin') -Force|Out-Null
foreach($name in @('Desktop-Operator.ps1','Bot-Registry.ps1','Operator-Setup.ps1','Operator-Paths.ps1','Runtime-Paths.ps1')){Copy-Item -LiteralPath (Join-Path $ProjectRoot $name) -Destination (Join-Path $fixture $name)}
Copy-Item -LiteralPath $Binary -Destination (Join-Path $fixture 'bin\group-assistant.exe')
$base=Get-OperatorBase $ProjectRoot
$base.Owner='fixture-owner';$base.Groups=@('fixture-group');$base.CodexCommand=Join-Path $fixture 'bin\group-assistant.exe';$base.CodexHome=Join-Path $fixture 'runtime\codex-home'
foreach($entry in @(@('DataDir','files'),@('WorkDir','work'),@('SoftwareDir','software'),@('StateDir','state'))){$base.($entry[0])=Join-Path (Join-Path $fixture 'defaults') $entry[1]}
Write-PrivateJson (Join-Path $fixture 'config.group-assistant.json') $base
function Invoke-AppDesktop([string]$Action,[string]$ID='legacy',$Request=$null){
    $start=[Diagnostics.ProcessStartInfo]::new();$start.FileName=Join-Path ([Environment]::GetFolderPath('System')) 'WindowsPowerShell\v1.0\powershell.exe'
    $start.Arguments='-NoProfile -NonInteractive -File "'+(Join-Path $fixture 'Desktop-Operator.ps1')+'" -ProjectRoot "'+$fixture+'" -Action '+$Action+' -InstanceID '+$ID
    $start.UseShellExecute=$false;$start.CreateNoWindow=$true;$start.RedirectStandardInput=$true;$start.RedirectStandardOutput=$true;$start.RedirectStandardError=$true;$start.StandardOutputEncoding=[Text.UTF8Encoding]::new($false)
    $process=[Diagnostics.Process]::Start($start)
    try{
        if($null -ne $Request){$bytes=[Text.Encoding]::UTF8.GetBytes(($Request|ConvertTo-Json -Depth 12 -Compress));$process.StandardInput.BaseStream.Write($bytes,0,$bytes.Length)}
        $process.StandardInput.Close();$stdout=$process.StandardOutput.ReadToEndAsync();$stderr=$process.StandardError.ReadToEndAsync()
        if(-not $process.WaitForExit(30000)){$process.Kill();throw 'App settings fixture timed out.'}
        $reply=$stdout.GetAwaiter().GetResult();$null=$stderr.GetAwaiter().GetResult()
        if(-not $reply){throw 'No JSON fixture response.'};return $reply|ConvertFrom-Json
    }finally{$process.Dispose()}
}
function Invoke-AppManage([string]$ID,$Request){
    $context=Get-BotContext $fixture $ID
    $output=($Request|ConvertTo-Json -Compress)|& (Join-Path $fixture 'bin\group-assistant.exe') -manage-local -operator-settings $context.Settings
    if($LASTEXITCODE -ne 0){throw 'Synthetic application management failed.'};return $output|ConvertFrom-Json
}
$shared=Invoke-AppDesktop 'codex-read'
$saved=Invoke-AppDesktop 'codex-save' 'legacy' @{Version=$shared.Version;Paths=$shared.Paths}
Assert-AppBot $saved.Success 'Shared Codex could not be saved without WeCom.'
foreach($platform in @('feishu','dingtalk')){
    $created=Invoke-AppDesktop 'create' 'legacy' @{Name=('Fixture '+$platform);Platform=$platform}
    Assert-AppBot $created.Success 'Platform registration failed.'
    $missing=Invoke-AppDesktop 'save' $created.ID @{Version='';BotID='app_fixture';Secret='synthetic-app-secret';Owner='';FirstGroup='group'}
    Assert-AppBot (-not $missing.Success) 'Application inherited legacy owner.'
    $request=@{Version='';BotID='app_fixture';Secret='synthetic-app-secret';Owner='owner';FirstGroup='group';AgentSettings=@{Model='fixture-model';Effort='high';Prompt='fixture-prompt'}}
    if($platform -eq 'dingtalk'){$request.RobotCode='robot_fixture'}
    $saved=Invoke-AppDesktop 'save' $created.ID $request
    Assert-AppBot $saved.Success ('Application save failed: '+$saved.Message)
    $context=Get-BotContext $fixture $created.ID
    $setup=Read-OperatorSetup $context.Settings $context.Base
    Assert-AppBot ($setup.Owner -ceq ($platform+':app_fixture:owner') -and $setup.Groups[0].ID -ceq ($platform+':app_fixture:group')) 'Stable identities lost application scope.'
    Assert-AppBot ($setup.ProtectedSecret -and $setup.ProtectedSecret -cne 'synthetic-app-secret') 'Secret stored in plaintext.'
    $effective=New-EffectiveConfig $context.Base $setup -Formal -WeComOnly
    Assert-AppBot ($effective.Platform -ceq $platform -and $effective.Application.AppID -ceq 'app_fixture' -and $null -eq $effective.QQ -and $effective.Model -ceq 'fixture-model') 'Effective configuration lost application or agent settings.'
    $read=Invoke-AppDesktop 'read' $created.ID
    Assert-AppBot ($read.Success -and $read.HasCredentials -and $read.Application.AppID -ceq 'app_fixture' -and -not ($read|ConvertTo-Json -Depth 12).Contains('synthetic-app-secret')) 'Desktop read exposed or lost credentials.'
    $roster=Invoke-AppManage $created.ID @{Action='list'}
    $member=Invoke-AppManage $created.ID @{Action='add';Group='group';User='alice';Version=$roster.Version}
    Assert-AppBot ($member.Success -and $member.Groups[0].Members[0].ID -ceq ($platform+':app_fixture:alice')) 'Member ID was not qualified.'
    $foreign=Invoke-AppManage $created.ID @{Action='add';Group='group';User=($platform+':other:alice');Version=$member.Version}
    Assert-AppBot (-not $foreign.Success) 'Foreign application identity enrolled.'
    $changed=Invoke-AppDesktop 'save' $created.ID @{Version=$read.Version;BotID='other-app'}
    Assert-AppBot (-not $changed.Success) 'Existing application account changed.'
    $duplicate=Invoke-AppDesktop 'create' 'legacy' @{Name='Duplicate';Platform=$platform}
    $rejected=Invoke-AppDesktop 'save' $duplicate.ID $request
    Assert-AppBot (-not $rejected.Success) 'Same platform application reused by another instance.'
    $pending=$setup|ConvertTo-Json -Depth 20|ConvertFrom-Json
    if($platform -eq 'dingtalk'){$pending.RobotCode='robot_next'}
    Write-BotPendingSettings $context $pending
    $merged=Merge-BotPendingSettings $context $setup
    Assert-AppBot ($merged.Owner -ceq $setup.Owner -and $merged.BotID -ceq 'app_fixture') 'Pending update changed application identity.'
    if($platform -eq 'dingtalk'){Assert-AppBot ($merged.RobotCode -ceq 'robot_next') 'RobotCode was lost in restart draft.'}
}
Assert-AppBot (-not(Test-Path -LiteralPath (Join-Path $fixture 'runtime\operator-setup.json'))) 'Application configuration created legacy WeCom settings.'
Write-Output ('PASS: Feishu/DingTalk registration, DPAPI credentials, scoped management, independent defaults and restart drafts. Fixture: '+$fixture)
