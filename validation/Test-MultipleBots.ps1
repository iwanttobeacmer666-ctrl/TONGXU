param([string]$ProjectRoot=(Split-Path $PSScriptRoot -Parent), [string]$Binary=(Join-Path $ProjectRoot 'bin\group-assistant.exe'))
$ErrorActionPreference='Stop'
. (Join-Path $ProjectRoot 'Bot-Registry.ps1')
function Assert-BotTest([bool]$Value,[string]$Message){if(-not $Value){throw $Message}}
function Assert-BotRejected([scriptblock]$Operation){$rejected=$false;try{& $Operation|Out-Null}catch{$rejected=$true};Assert-BotTest $rejected 'Expected rejection.'}
$fixture=Join-Path $PSScriptRoot ('multi-bot\fixture-'+[guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path (Join-Path $fixture 'runtime'),(Join-Path $fixture 'bin') -Force | Out-Null
foreach($name in @('Desktop-Operator.ps1','Bot-Registry.ps1','Operator-Setup.ps1','Operator-Paths.ps1','Runtime-Paths.ps1')){Copy-Item -LiteralPath (Join-Path $ProjectRoot $name) -Destination (Join-Path $fixture $name)}
Copy-Item -LiteralPath $Binary -Destination (Join-Path $fixture 'bin\group-assistant.exe')
$base=Get-OperatorBase $ProjectRoot
$base.Owner='fixture-owner';$base.Groups=@('fixture-group')
$base.CodexCommand=Join-Path $fixture 'bin\group-assistant.exe'
foreach($entry in @(@('DataDir','files'),@('WorkDir','work'),@('SoftwareDir','software'),@('StateDir','state'))){$base.($entry[0])=Join-Path (Join-Path $fixture 'old-data') $entry[1]}
$base.CodexHome=Join-Path $fixture 'runtime\codex-home'
Write-PrivateJson (Join-Path $fixture 'config.group-assistant.json') $base
$fixtureSecret=ConvertTo-SecureString 'synthetic-fixture-no-real-credential' -AsPlainText -Force
try{$encrypted=ConvertFrom-SecureString $fixtureSecret}finally{$fixtureSecret.Dispose()}
$legacy=[pscustomobject]@{Version=1;Owner=$base.Owner;BotID='legacy-fixture';ProtectedSecret=$encrypted;Groups=@([pscustomobject]@{ID='same-group';Enabled=$true;Members=@()})}
Write-PrivateJson (Join-Path $fixture 'runtime\operator-setup.json') $legacy
$legacyHash=(Get-FileHash -LiteralPath (Join-Path $fixture 'runtime\operator-setup.json')).Hash
function Invoke-BotDesktop([string]$Action,[string]$ID='legacy',$Request=$null){
    $start=[Diagnostics.ProcessStartInfo]::new()
    $start.FileName=Join-Path ([Environment]::GetFolderPath('System')) 'WindowsPowerShell\v1.0\powershell.exe'
    $start.Arguments='-NoProfile -NonInteractive -File "'+(Join-Path $fixture 'Desktop-Operator.ps1')+'" -ProjectRoot "'+$fixture+'" -Action '+$Action+' -InstanceID '+$ID
    $start.UseShellExecute=$false;$start.CreateNoWindow=$true;$start.RedirectStandardInput=$true;$start.RedirectStandardOutput=$true;$start.RedirectStandardError=$true
    $start.StandardOutputEncoding=[Text.UTF8Encoding]::new($false)
    $process=[Diagnostics.Process]::Start($start)
    try{
        if($null -ne $Request){$bytes=[Text.Encoding]::UTF8.GetBytes(($Request|ConvertTo-Json -Depth 12 -Compress));$process.StandardInput.BaseStream.Write($bytes,0,$bytes.Length)}
        $process.StandardInput.Close();$output=$process.StandardOutput.ReadToEndAsync();$errors=$process.StandardError.ReadToEndAsync()
        if(-not $process.WaitForExit(20000)){$process.Kill();throw 'Fixture timed out.'}
        $text=$output.GetAwaiter().GetResult();$null=$errors.GetAwaiter().GetResult()
        return $text|ConvertFrom-Json
    }finally{$process.Dispose()}
}
$list=Invoke-BotDesktop 'bots'
Assert-BotTest ($list.Success -and @($list.Bots).Count -eq 1) 'Legacy bot was not recognized.'
Assert-BotTest ($list.Bots[0].Name -ceq '未命名') 'Discovery should not invent a customer bot name.'
$a=Invoke-BotDesktop 'create' 'legacy' @{Name='企业微信甲'}
$b=Invoke-BotDesktop 'create' 'legacy' @{Name='企业微信乙'}
Assert-BotTest ($a.Success -and $b.Success -and $a.ID -cne $b.ID) 'Multiple bot registration failed.'
$aRead=Invoke-BotDesktop 'read' $a.ID
$bRead=Invoke-BotDesktop 'read' $b.ID
Assert-BotTest ($aRead.Success -and $bRead.Success) 'Per-bot defaults unavailable.'
foreach($key in @('DataDir','WorkDir','SoftwareDir','StateDir')){Assert-BotTest ($aRead.Paths.$key -cne $bRead.Paths.$key) ('Shared data directory: '+$key)}
Assert-BotTest ($aRead.Paths.CodexHome -ceq $bRead.Paths.CodexHome -and $aRead.Paths.CodexCommand -ceq $bRead.Paths.CodexCommand) 'Executable/account should be shared.'
foreach($id in @($a.ID,$b.ID)){
    $request=@{Version='';BotID=('platform-'+$id);Secret='synthetic-fixture-no-real-credential';Owner=('owner-'+$id);FirstGroup='same-group';AgentSettings=@{Model='fixture-model';Effort='high';Prompt='fixture instructions'}}
    $saved=Invoke-BotDesktop 'save' $id $request
    if (-not $saved.Success) { throw ('Saving bot failed: '+$saved.Message+' Code='+$saved.Code+' Line='+$saved.Line) }
}
$contextA=Get-BotContext $fixture $a.ID
$contextB=Get-BotContext $fixture $b.ID
$savedA=Read-OperatorSetup $contextA.Settings $contextA.Base
Assert-BotTest ($savedA.Owner -cne $base.Owner -and $savedA.InstanceID -ceq $a.ID) 'Independent administrator or identity lost.'
$effective=New-EffectiveConfig $contextA.Base $savedA -Formal -WeComOnly
Assert-BotTest ($effective.Model -ceq 'fixture-model' -and $effective.CodexStateDir -ceq (Join-Path $effective.StateDir 'codex')) 'Per-bot model/index not applied.'
$current=Invoke-BotDesktop 'read' $a.ID
$stale=Invoke-BotDesktop 'save' $a.ID @{Version='stale';BotID='overwrite-attempt'}
Assert-BotTest (-not $stale.Success) 'Stale save was accepted.'
$duplicate=Invoke-BotDesktop 'save' $a.ID @{Version=$current.Version;BotID=('platform-'+$b.ID)}
Assert-BotTest (-not $duplicate.Success) 'Duplicate platform identity was accepted.'
$overlap=Invoke-BotDesktop 'save' $a.ID @{Version=$current.Version;Paths=@{DataDir=$bRead.Paths.DataDir}}
Assert-BotTest (-not $overlap.Success) 'Shared persistent data directory was accepted.'
$lock=Open-OperatorLock $contextA.Runtime 'service.lock'
try{
    $blocked=Invoke-BotDesktop 'save' $a.ID @{Version=$current.Version;BotID='locked-change'}
    Assert-BotTest (-not $blocked.Success) 'A running target could be reconfigured.'
    $other=Invoke-BotDesktop 'read' $b.ID
    $saved=Invoke-BotDesktop 'save' $b.ID @{Version=$other.Version;AgentSettings=@{Model='other-model';Effort='low';Prompt='other instructions'}}
    Assert-BotTest $saved.Success 'A busy bot prevented managing another bot.'
}finally{$lock.Dispose()}
$renamed=Invoke-BotDesktop 'rename' $a.ID @{Name='重命名后'}
Assert-BotTest ($renamed.Success -and (Get-BotContext $fixture $a.ID).Settings -ceq $contextA.Settings) 'Rename changed directory identity.'
$draft=Read-OperatorSetup $contextB.Settings $contextB.Base
$draft.AgentSettings.Model='next-model'
Write-BotPendingSettings $contextB $draft
$captured=[IO.File]::ReadAllBytes((Join-Path $contextB.Runtime 'next-config.json'))
$draft.AgentSettings.Model='newer-model'
Write-BotPendingSettings $contextB $draft
Assert-BotTest ((Merge-BotPendingSettings $contextB $draft $captured).AgentSettings.Model -ceq 'next-model') 'Snapshot did not use the exact captured pending bytes.'
$live=Read-OperatorSetup $contextB.Settings $contextB.Base
$live.Groups[0].Members=@([pscustomobject]@{ID='added-after-draft';Enabled=$true})
Write-PrivateJson $contextB.Settings $live
function Show-OperatorSetup { }
Apply-BotPendingSettings $fixture $contextB (Join-Path $fixture 'bin\group-assistant.exe') 6>$null
$applied=Read-OperatorSetup $contextB.Settings $contextB.Base
Assert-BotTest ($applied.AgentSettings.Model -ceq 'newer-model' -and $applied.Groups[0].Members[0].ID -ceq 'added-after-draft') 'Restart config overwrote newer roster changes.'
Assert-BotTest (-not(Test-Path -LiteralPath (Join-Path $contextB.Runtime 'next-config.json'))) 'Applied restart config remained pending.'
Assert-BotTest ((Get-FileHash -LiteralPath (Join-Path $fixture 'runtime\operator-setup.json')).Hash -ceq $legacyHash) 'Legacy settings were rewritten.'
Assert-BotTest (@(Get-ChildItem -LiteralPath (Join-Path $fixture 'runtime') -Filter 'operator-setup.json.backup-*').Count -eq 1) 'First registration did not back up legacy settings.'
foreach($bad in @('../escape','LEGACY','abc')){Assert-BotRejected {Get-BotContext $fixture $bad}}
Assert-BotRejected {Update-BotRegistry $fixture $a.ID "invalid`nname"}
$script:sharedPathAnswers=[Collections.Generic.Queue[string]]::new()
$script:sharedPathAnswers.Enqueue('');$script:sharedPathAnswers.Enqueue('N')
function Read-SetupText([string]$Prompt,[string]$Default='') {
    if($script:sharedPathAnswers.Count -eq 0){throw 'Unexpected extra prompt in shared Codex path flow.'}
    $answer=$script:sharedPathAnswers.Dequeue();if($answer -eq ''){return $Default};return $answer
}
$sharedPaths=Read-OperatorPaths $contextA.Base -SharedCodex 6>$null
Assert-BotTest ($script:sharedPathAnswers.Count -eq 0 -and $sharedPaths.CodexCommand -ceq $contextA.Base.CodexCommand) 'Additional bots should not choose another Codex executable.'

# Exercise the desktop operator and pending restart path with a native PE
# placeholder. This check never executes that placeholder or contacts a model.
$claudeExe=Join-Path $fixture 'bin\claude.exe'
$claudeProfile=Join-Path $fixture 'claude-external.json'
Copy-Item -LiteralPath $Binary -Destination $claudeExe
Write-PrivateJson $claudeProfile @{env=@{ANTHROPIC_BASE_URL='https://example.invalid';ANTHROPIC_AUTH_TOKEN='synthetic-fixture-no-real-credential'};model='fixture-model'}
$claudeSettings=Invoke-BotDesktop 'claude-read'
Assert-BotTest $claudeSettings.Success 'Claude settings could not be read.'
$savedClaude=Invoke-BotDesktop 'claude-save' $b.ID @{Version=$claudeSettings.Version;Paths=@{ClaudeCommand=$claudeExe;ClaudeProfile=$claudeProfile}}
Assert-BotTest $savedClaude.Success ('Claude paths could not be saved: '+$savedClaude.Message)
$contextB=Get-BotContext $fixture $b.ID
$draft=Read-OperatorSetup $contextB.Settings $contextB.Base
$draft.AgentSettings|Add-Member -NotePropertyName Engine -NotePropertyValue 'claude' -Force
Write-BotPendingSettings $contextB $draft
$pending=Invoke-BotDesktop 'read' $b.ID
Assert-BotTest ($pending.Success -and $pending.PendingRestart -and $pending.Agent -ceq 'claude') 'Pending Claude selection not reflected on desktop.'
Assert-BotTest ((Get-SetupAgent (Read-OperatorSetup $contextB.Settings $contextB.Base)) -ceq 'codex') 'Pending Claude selection replaced the live engine.'
Apply-BotPendingSettings $fixture $contextB (Join-Path $fixture 'bin\group-assistant.exe') 6>$null
$after=Invoke-BotDesktop 'bots'
Assert-BotTest ($after.Success -and (@($after.Bots|Where-Object ID -ceq $b.ID))[0].Agent -ceq 'claude' -and (@($after.Bots|Where-Object ID -ceq $a.ID))[0].Agent -ceq 'codex') 'Applying Claude changed another bot or failed to retain the selected engine.'
Assert-BotTest (-not ($savedClaude|ConvertTo-Json -Depth 8).Contains('synthetic-fixture-no-real-credential')) 'Gateway credential was returned to the desktop.'
$useLogin=Invoke-BotDesktop 'claude-save' $b.ID @{Version=$savedClaude.Version;Paths=@{ClaudeCommand=$claudeExe;ClaudeProfile=''}}
Assert-BotTest ($useLogin.Success -and $useLogin.Paths.ClaudeProfile -ceq '') 'Existing Claude login mode still required a separate file.'
$contextB=Get-BotContext $fixture $b.ID
$effective=New-EffectiveConfig $contextB.Base (Read-OperatorSetup $contextB.Settings $contextB.Base)
Assert-BotTest ($effective.Agent -ceq 'claude' -and $effective.ClaudeProfile -ceq '') 'Saved Claude bot lost the normal CLI connection mode.'
$agyExe=Join-Path $fixture 'bin\agy.exe'
Copy-Item -LiteralPath $Binary -Destination $agyExe
$draft=Read-OperatorSetup $contextB.Settings $contextB.Base
$draft.AgentSettings=[pscustomobject]@{Engine='agy';AGYCommand=$agyExe;Model='';Effort='extra';Prompt=''}
Write-BotPendingSettings $contextB $draft
$pending=Invoke-BotDesktop 'read' $b.ID
Assert-BotTest ($pending.Success -and $pending.PendingRestart -and $pending.Agent -ceq 'agy' -and $pending.AgentFileExists) 'Pending AGY executable selection not reflected on desktop.'
Apply-BotPendingSettings $fixture $contextB (Join-Path $fixture 'bin\group-assistant.exe') 6>$null
$contextB=Get-BotContext $fixture $b.ID
$agyBase=$contextB.Base | ConvertTo-Json -Depth 20 | ConvertFrom-Json
$agyBase.PSObject.Properties.Remove('SharedCodexPaths')
$agyBase.CodexCommand=''
$agyBase.CodexHome=''
$agySetup=Read-OperatorSetup $contextB.Settings $contextB.Base
$effective=New-EffectiveConfig $agyBase $agySetup
Assert-BotTest ($effective.Agent -ceq 'agy' -and $effective.WindowsSandbox -ceq 'appcontainer' -and $effective.AGYCommand -ceq $agyExe) 'AGY requires an unrelated executable or failed to build its own configuration.'
Write-Output ('PASS: legacy preservation, per-bot settings and isolation, restart drafts, and independent Agent choices. Fixture: '+$fixture)
