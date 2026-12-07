param([string]$ProjectRoot=(Split-Path $PSScriptRoot -Parent),[string]$Binary=(Join-Path (Split-Path $PSScriptRoot -Parent) 'bin\group-assistant.exe'),[string]$Go='go.exe')
$ErrorActionPreference='Stop'
. (Join-Path $ProjectRoot 'Bot-Registry.ps1')
function Assert-QQIndependent([bool]$Value,[string]$Message){if(-not $Value){throw $Message}}
$fixture=Join-Path $PSScriptRoot ('qq-official\fixture-'+[guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path (Join-Path $fixture 'runtime'),(Join-Path $fixture 'bin') -Force|Out-Null
foreach($name in @('Desktop-Operator.ps1','Bot-Registry.ps1','Operator-Setup.ps1','Operator-Paths.ps1','Runtime-Paths.ps1')){Copy-Item -LiteralPath (Join-Path $ProjectRoot $name) -Destination (Join-Path $fixture $name)}
Copy-Item -LiteralPath $Binary -Destination (Join-Path $fixture 'bin\group-assistant.exe')
$base=Get-OperatorBase $ProjectRoot
$base.Owner='fixture-owner';$base.Groups=@('fixture-group');$base.CodexCommand=Join-Path $fixture 'bin\group-assistant.exe';$base.CodexHome=Join-Path $fixture 'runtime\codex-home'
foreach($entry in @(@('DataDir','files'),@('WorkDir','work'),@('SoftwareDir','software'),@('StateDir','state'))){$base.($entry[0])=Join-Path (Join-Path $fixture 'defaults') $entry[1]}
Write-PrivateJson (Join-Path $fixture 'config.group-assistant.json') $base
# No legacy operator setup, WeCom bot ID, secret, or real account is present.
function Invoke-QQDesktop([string]$Action,[string]$ID='legacy',$Request=$null){
    $start=[Diagnostics.ProcessStartInfo]::new();$start.FileName=Join-Path ([Environment]::GetFolderPath('System')) 'WindowsPowerShell\v1.0\powershell.exe'
    $start.Arguments='-NoProfile -NonInteractive -File "'+(Join-Path $fixture 'Desktop-Operator.ps1')+'" -ProjectRoot "'+$fixture+'" -Action '+$Action+' -InstanceID '+$ID
    $start.UseShellExecute=$false;$start.CreateNoWindow=$true;$start.RedirectStandardInput=$true;$start.RedirectStandardOutput=$true;$start.RedirectStandardError=$true;$start.StandardOutputEncoding=[Text.UTF8Encoding]::new($false)
    $process=[Diagnostics.Process]::Start($start)
    try{
        if($null -ne $Request){$process.StandardInput.Write(($Request|ConvertTo-Json -Depth 12 -Compress))}
        $process.StandardInput.Close();$stdout=$process.StandardOutput.ReadToEndAsync();$stderr=$process.StandardError.ReadToEndAsync()
        if(-not $process.WaitForExit(20000)){$process.Kill();throw 'QQ settings fixture timed out.'}
        $reply=$stdout.GetAwaiter().GetResult();$null=$stderr.GetAwaiter().GetResult()
        if(-not $reply){throw 'No JSON fixture response.'};return $reply|ConvertFrom-Json
    }finally{$process.Dispose()}
}
$shared=Invoke-QQDesktop 'codex-read'
Assert-QQIndependent ($shared.Success -and $shared.Version -ceq 'legacy:') 'Fresh shared Codex settings required WeCom credentials.'
$common=Invoke-QQDesktop 'codex-save' 'legacy' @{Version=$shared.Version;Paths=$shared.Paths}
if(-not $common.Success){throw ('Shared bootstrap failed: '+$common.Message+' Code='+$common.Code+' Line='+$common.Line)}
$stale=Invoke-QQDesktop 'codex-save' 'legacy' @{Version=$shared.Version;Paths=$shared.Paths}
Assert-QQIndependent (-not $stale.Success) 'Stale shared settings overwrote a newer version.'
$a=Invoke-QQDesktop 'create' 'legacy' @{Name='用户命名 QQ 甲';Platform='qq'}
$b=Invoke-QQDesktop 'create' 'legacy' @{Name='用户命名 QQ 乙';Platform='qq'}
Assert-QQIndependent ($a.Success -and $b.Success) 'QQ platform registration failed.'
$missingOwner=Invoke-QQDesktop 'save' $a.ID @{Version='';Owner='';FirstGroup='';QQ=@{Enabled=$true;AppID='999';Discovery=$true};Secret='synthetic-qq-secret'}
Assert-QQIndependent (-not $missingOwner.Success) 'Missing QQ owner inherited a WeCom administrator.'
foreach($pair in @(@($a.ID,'999'),@($b.ID,'888'))){
    $saved=Invoke-QQDesktop 'save' $pair[0] @{Version='';Owner='42';FirstGroup='';QQ=@{Enabled=$true;AppID=$pair[1];Discovery=$true};Secret='synthetic-qq-secret'}
    if(-not $saved.Success){throw ('QQ-only save failed: '+$saved.Message+' Code='+$saved.Code+' Line='+$saved.Line)}
}
$aContext=Get-BotContext $fixture $a.ID;$bContext=Get-BotContext $fixture $b.ID
foreach($lockName in @('service.lock','launcher.lock')){
    $lease=Open-OperatorLock $aContext.Runtime $lockName
    try{$busy=Invoke-QQDesktop 'codex-save' 'legacy' @{Version=$common.Version;Paths=$common.Paths};Assert-QQIndependent (-not $busy.Success) ('Shared settings changed while a robot held '+$lockName)}finally{$lease.Dispose()}
}
$setup=Read-OperatorSetup $aContext.Settings $aContext.Base
Assert-QQIndependent ($setup.Owner -ceq 'qq:999:42' -and @($setup.Groups).Count -eq 0 -and $setup.ProtectedSecret -cne '') 'QQ setup depended on WeCom or lost qualified owner.'
Assert-QQIndependent ($setup.ProtectedSecret -cne 'synthetic-qq-secret') 'QQ gateway token was persisted in plaintext.'
$effective=New-EffectiveConfig $aContext.Base $setup -Formal -WeComOnly
Assert-QQIndependent ($effective.Platform -ceq 'qq' -and $effective.QQ.AppID -ceq '999') 'WeComOnly switch suppressed an independent QQ robot.'
Assert-QQIndependent ($null -eq $effective.PSObject.Properties['SharedCodexPaths'] -and $effective.CodexHome -ceq $common.Paths.CodexHome) 'Internal shared setting marker leaked into backend config.'
$read=Invoke-QQDesktop 'read' $a.ID
Assert-QQIndependent ($read.Success -and $read.Platform -ceq 'qq' -and $read.HasCredentials -and -not ($read|ConvertTo-Json -Depth 12).Contains('synthetic-qq-secret')) 'Desktop read exposed token or hid QQ readiness.'
$program=Join-Path $fixture 'bin\group-assistant.exe'
function Invoke-QQManage([string]$ID,$Request){
    $context=Get-BotContext $fixture $ID
    $output=($Request|ConvertTo-Json -Compress)|& $program -manage-local -operator-settings $context.Settings
    if($LASTEXITCODE -ne 0){throw 'Synthetic QQ management failed.'};return $output|ConvertFrom-Json
}
$roster=Invoke-QQManage $a.ID @{Action='list'}
$added=Invoke-QQManage $a.ID @{Action='group-add';Group='GROUP_aB';Version=$roster.Version}
Assert-QQIndependent ($added.Success -and $added.Groups[0].ID -ceq 'qq:999:GROUP_aB') 'Numeric group was not scoped to QQ account.'
$member=Invoke-QQManage $a.ID @{Action='add';Group='GROUP_aB';User='MEMBER_xY';Version=$added.Version}
Assert-QQIndependent ($member.Success -and $member.Groups[0].Members[0].ID -ceq 'qq:999:MEMBER_xY') 'Numeric member was not scoped to QQ account.'
$denied=Invoke-QQManage $a.ID @{Action='add';Group='GROUP_aB';User='qq:888:456';Version=$member.Version}
Assert-QQIndependent (-not $denied.Success) 'Another account namespace was authorized.'
$current=Invoke-QQDesktop 'read' $a.ID
$bad=Invoke-QQDesktop 'save' $a.ID @{Version=$current.Version;QQ=@{Enabled=$true;AppID='bad/app';Discovery=$true}}
Assert-QQIndependent (-not $bad.Success) 'Invalid official AppID was accepted.'
$changed=Invoke-QQDesktop 'save' $a.ID @{Version=$current.Version;QQ=@{Enabled=$true;AppID='888';Discovery=$true}}
Assert-QQIndependent (-not $changed.Success) 'Changing platform account reused another identity directory.'
$duplicate=Invoke-QQDesktop 'create' 'legacy' @{Name='重复账号';Platform='qq'}
$rejected=Invoke-QQDesktop 'save' $duplicate.ID @{Version='';Owner='42';FirstGroup='GROUP_aB';QQ=@{Enabled=$true;AppID='999';Discovery=$false};Secret='synthetic-qq-secret'}
Assert-QQIndependent (-not $rejected.Success) 'Same QQ account was connected by two instances.'
$wecom=Invoke-QQDesktop 'create' 'legacy' @{Name='同号企业微信';Platform='wecom'}
$different=Invoke-QQDesktop 'save' $wecom.ID @{Version='';Owner='owner';FirstGroup='group';BotID='999';Secret='synthetic-wecom-only'}
Assert-QQIndependent $different.Success 'Different platforms with the same textual bot ID conflicted.'
Assert-QQIndependent (-not(Test-Path -LiteralPath (Join-Path $fixture 'runtime\operator-setup.json'))) 'QQ configuration created fake legacy WeCom settings.'
$previous=@{}
$testEnvironment=@{GOPROXY='off';GOTOOLCHAIN='local';CGO_ENABLED='0';GOCACHE=(Join-Path $ProjectRoot 'build-cache\go-build');CC_GROUP_BOT_ID='stale-parent-id';CC_GROUP_BOT_SECRET='stale-parent-secret';CC_GROUP_QQ_TOKEN='stale-parent-token';CC_OPERATOR_FIXTURE_REPORT=(Join-Path $fixture 'launch-report.txt')}
try {
    foreach($key in $testEnvironment.Keys){$previous[$key]=[Environment]::GetEnvironmentVariable($key,'Process');[Environment]::SetEnvironmentVariable($key,$testEnvironment[$key],'Process')}
    $child=Join-Path $fixture 'operator-child.exe'
    & $Go build -o $child (Join-Path $ProjectRoot 'validation\operator-process-fixture.go')
    if($LASTEXITCODE -ne 0){throw 'Offline launcher fixture build failed.'}
    $saved=Read-OperatorSetup $aContext.Settings $aContext.Base
    Start-OperatorService $child $aContext.Base $saved $aContext.Runtime -Mode Formal -SettingsPath $aContext.Settings -WeComOnly -LogDirectory $aContext.Logs 6>$null
    Assert-QQIndependent ((Get-Content -LiteralPath (Join-Path $aContext.Logs 'delivery.log') -Raw) -ceq 'fixture delivery diagnostics') 'Launcher did not pass the per-bot delivery log path.'
    Assert-QQIndependent ((Get-Content -LiteralPath $testEnvironment.CC_OPERATOR_FIXTURE_REPORT -Raw).StartsWith('qq-only')) 'QQ launcher inherited or required WeCom credentials.'
    Assert-QQIndependent ($env:CC_GROUP_BOT_SECRET -ceq 'stale-parent-secret') 'Launcher changed parent credentials.'
} finally {foreach($key in $previous.Keys){[Environment]::SetEnvironmentVariable($key,$previous[$key],'Process')}}
Write-Output ('PASS: QQ registration, DPAPI AppSecret, OpenID enrollment, isolation and launch credentials. Fixture: '+$fixture)
