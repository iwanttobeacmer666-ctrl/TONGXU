param([string]$ProjectRoot=(Split-Path $PSScriptRoot -Parent))
$ErrorActionPreference='Stop'
. (Join-Path $ProjectRoot 'Bot-Registry.ps1')
function Assert-Life([bool]$Value,[string]$Message){if(-not $Value){throw $Message}}
function Reject-Life([scriptblock]$Operation){$rejected=$false;try{& $Operation|Out-Null}catch{$rejected=$true};Assert-Life $rejected 'Expected operation to be rejected.'}
$fixture=Join-Path $PSScriptRoot ('bot-lifecycle\fixture-'+[guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path (Join-Path $fixture 'runtime'),(Join-Path $fixture 'bin') -Force|Out-Null
$base=Get-OperatorBase $ProjectRoot
$base.Owner='fixture-owner';$base.Groups=@('fixture-group')
$base.CodexHome=Join-Path $fixture 'runtime\codex-home'
$base.CodexCommand=Join-Path $fixture 'bin\codex.exe'
Copy-Item -LiteralPath (Join-Path $ProjectRoot 'bin\group-assistant.exe') -Destination $base.CodexCommand
foreach($pair in @(@('DataDir','files'),@('WorkDir','work'),@('SoftwareDir','software'),@('StateDir','state'))){$base.($pair[0])=Join-Path (Join-Path $fixture 'legacy-data') $pair[1]}
Write-PrivateJson (Join-Path $fixture 'config.group-assistant.json') $base
$legacy=[pscustomobject]@{Version=1;Owner=$base.Owner;BotID='synthetic-platform';ProtectedSecret='synthetic-not-a-real-credential';Groups=@([pscustomobject]@{ID='fixture-group';Enabled=$true;Members=@()})}
Write-PrivateJson (Join-Path $fixture 'runtime\operator-setup.json') $legacy
$a=Update-BotRegistry $fixture '' '机器人甲' -Create
$b=Update-BotRegistry $fixture '' '机器人乙' -Create
$aFiles=Join-Path $a.Runtime 'files';New-Item -ItemType Directory -Path $aFiles -Force|Out-Null
[IO.File]::WriteAllText((Join-Path $aFiles 'keep-until-confirmed.txt'),'synthetic')
$registryBefore=[IO.File]::ReadAllText((Join-Path $fixture 'bots.json'))
Set-BotRemoved $fixture $a.ID -CheckOnly
foreach($lockName in @('launcher.lock','service.lock')){
    $lock=Open-OperatorLock $a.Runtime $lockName
    try{
        Reject-Life {Set-BotRemoved $fixture $a.ID -CheckOnly}
        Reject-Life {Set-BotRemoved $fixture $a.ID}
    }finally{$lock.Dispose()}
}
Assert-Life ([IO.File]::ReadAllText((Join-Path $fixture 'bots.json')) -ceq $registryBefore) 'Preflight or blocked removal changed the registry.'
Set-BotRemoved $fixture $a.ID
Assert-Life (Test-Path -LiteralPath (Join-Path $aFiles 'keep-until-confirmed.txt')) 'Removal erased data.'
Reject-Life {Get-BotContext $fixture $a.ID}
Set-BotRemoved $fixture $a.ID -Restore
Assert-Life ((Get-BotContext $fixture $a.ID).ID -ceq $a.ID) 'Restore failed.'
Set-BotRemoved $fixture $a.ID
$preview=Get-BotDeletionPlan $fixture $a.ID
Reject-Life {Remove-BotPermanently $fixture $a.ID ([pscustomobject]@{Name='wrong';Version=$preview.Version})}
Reject-Life {Remove-BotPermanently $fixture $a.ID ([pscustomobject]@{Name=$a.Name;Version='stale'})}
Assert-Life (Test-Path -LiteralPath $aFiles) 'Rejected deletion erased data.'
$result=Remove-BotPermanently $fixture $a.ID ([pscustomobject]@{Name=$a.Name;Version=$preview.Version})
Assert-Life ($result.Success -and -not(Test-Path -LiteralPath $aFiles)) 'Confirmed deletion failed.'
Assert-Life ((Get-BotContext $fixture $b.ID).ID -ceq $b.ID) 'Deleting A affected B.'
Set-BotRemoved $fixture $b.ID
Set-BotRemoved $fixture 'legacy'
Assert-Life (@((Get-BotRegistry $fixture).Bots).Count -eq 0) 'Last bot could not be removed.'
Assert-Life (@((Get-BotRegistry $fixture).RemovedBots).Count -eq 2) 'Removed bots missing.'
$c=Update-BotRegistry $fixture '' '空列表新增' -Create
Assert-Life (@((Get-BotRegistry $fixture).Bots).Count -eq 1) 'Create from empty list failed.'
Set-BotRemoved $fixture 'legacy' -Restore
Assert-Life ((Get-BotContext $fixture 'legacy').ID -ceq 'legacy') 'Legacy restoration failed.'

# A custom path inside the managed runtime and shared login must be retained.
$custom=Join-Path $c.Runtime 'my-custom-files'
New-Item -ItemType Directory -Path $custom,(Join-Path $base.CodexHome 'sessions') -Force|Out-Null
[IO.File]::WriteAllText((Join-Path $custom 'user.txt'),'synthetic')
[IO.File]::WriteAllText((Join-Path $base.CodexHome 'sessions\shared.txt'),'synthetic')
$setup=$legacy|ConvertTo-Json -Depth 10|ConvertFrom-Json
$setup|Add-Member -NotePropertyName InstanceID -NotePropertyValue $c.ID
$setup|Add-Member -NotePropertyName Paths -NotePropertyValue ([pscustomobject]@{DataDir=$custom})
Write-PrivateJson $c.Settings $setup
Set-BotRemoved $fixture $c.ID
$preview=Get-BotDeletionPlan $fixture $c.ID
Assert-Life ($preview.DeletePaths -notcontains $custom) 'Custom directory would be deleted.'
$result=Remove-BotPermanently $fixture $c.ID ([pscustomobject]@{Name=$c.Name;Version=$preview.Version})
Assert-Life ($result.Success -and (Test-Path -LiteralPath (Join-Path $custom 'user.txt')) -and (Test-Path -LiteralPath (Join-Path $base.CodexHome 'sessions\shared.txt'))) 'Protected data lost.'

# Partial failures keep durable receipts and block misleading restoration.
$bFiles=Join-Path $b.Runtime 'files';New-Item -ItemType Directory -Path $bFiles -Force|Out-Null
$bCustom=Join-Path $b.Runtime 'retained-custom'
New-Item -ItemType Directory -Path $bCustom -Force|Out-Null
[IO.File]::WriteAllText((Join-Path $bCustom 'user.txt'),'synthetic')
$bSetup=$legacy|ConvertTo-Json -Depth 10|ConvertFrom-Json
$bSetup|Add-Member -NotePropertyName InstanceID -NotePropertyValue $b.ID
$bSetup|Add-Member -NotePropertyName Paths -NotePropertyValue ([pscustomobject]@{SoftwareDir=$bCustom})
Write-PrivateJson $b.Settings $bSetup
$busy=Join-Path $bFiles 'busy.txt';[IO.File]::WriteAllText($busy,'synthetic')
$preview=Get-BotDeletionPlan $fixture $b.ID
$busyHandle=[IO.File]::Open($busy,'Open','ReadWrite','None')
try{$result=Remove-BotPermanently $fixture $b.ID ([pscustomobject]@{Name=$b.Name;Version=$preview.Version});Assert-Life (-not $result.Success -and $result.FailedPaths -contains $bFiles) 'Partial failure reported success.'}finally{$busyHandle.Dispose()}
Reject-Life {Set-BotRemoved $fixture $b.ID -Restore}
$preview=Get-BotDeletionPlan $fixture $b.ID
Assert-Life (@($preview.FailedPaths).Count -eq 1) 'Failure receipt lost.'
Assert-Life ($preview.DeletePaths -notcontains $bCustom) 'Retry forgot retained ownership after deleting configuration.'
$result=Remove-BotPermanently $fixture $b.ID ([pscustomobject]@{Name=$b.Name;Version=$preview.Version})
Assert-Life ($result.Success -and (Test-Path -LiteralPath (Join-Path $bCustom 'user.txt'))) 'Deletion retry failed or erased custom data.'

# Legacy runtime and shared app files are never removed recursively.
Set-BotRemoved $fixture 'legacy'
$preview=Get-BotDeletionPlan $fixture 'legacy'
$result=Remove-BotPermanently $fixture 'legacy' ([pscustomobject]@{Name='未命名';Version=$preview.Version})
Assert-Life ($result.Success -and (Test-Path -LiteralPath (Join-Path $base.CodexHome 'sessions\shared.txt'))) 'Legacy deletion affected shared login.'
Assert-Life (@((Get-BotRegistry $fixture).Bots).Count -eq 0 -and @((Get-BotRegistry $fixture).RemovedBots).Count -eq 0) 'Deleted legacy resurrected.'

# Oversized saves must not replace the valid registry.
$registryBefore=[IO.File]::ReadAllText((Join-Path $fixture 'bots.json'))
$oversized=Get-BotRegistry $fixture
$oversized|Add-Member -NotePropertyName SyntheticPadding -NotePropertyValue ('x'*65536)
Reject-Life {Save-BotRegistry $fixture $oversized}
Assert-Life ([IO.File]::ReadAllText((Join-Path $fixture 'bots.json')) -ceq $registryBefore) 'Oversized registry replaced valid data.'

# A junction within an owned directory never authorizes deleting its target.
$d=Update-BotRegistry $fixture '' '链接测试' -Create
$target=Join-Path $fixture 'junction-target';New-Item -ItemType Directory -Path $target -Force|Out-Null
[IO.File]::WriteAllText((Join-Path $target 'user.txt'),'synthetic')
$junction=Join-Path $d.Runtime 'linked-files'
$linked=$false
try{New-Item -ItemType Junction -Path $junction -Target $target -ErrorAction Stop|Out-Null;$linked=$true}catch{Write-Output 'SKIP: junction creation unavailable.'}
if($linked){
    Set-BotRemoved $fixture $d.ID
    $preview=Get-BotDeletionPlan $fixture $d.ID
    Assert-Life ($preview.DeletePaths -notcontains $junction) 'Junction entered deletion scope.'
    $result=Remove-BotPermanently $fixture $d.ID ([pscustomobject]@{Name=$d.Name;Version=$preview.Version})
    Assert-Life ($result.Success -and (Test-Path -LiteralPath (Join-Path $target 'user.txt'))) 'Junction target deleted.'
}

# Discovery decisions are deterministic and never execute installers.
$desktopRoot=Join-Path $fixture 'OpenAI\Codex\bin'
$old=Join-Path $desktopRoot 'old-hash\codex.exe'
$new=Join-Path $desktopRoot 'new-hash\codex.exe'
New-Item -ItemType Directory -Path (Split-Path $new -Parent) -Force|Out-Null
Copy-Item -LiteralPath $base.CodexCommand -Destination $new
Write-PrivateJson (Join-Path $fixture 'codex-settings.json') ([pscustomobject]@{Version=1;Paths=[pscustomobject]@{CodexCommand=$old;CodexHome=$base.CodexHome}})
$script:lifeCandidates=@($new)
function Find-NativeCodex { $script:lifeCandidates }
# Replace only the native probe boundary; test the actual discovery logic.
$script:lifeSaved=$null
function Save-SharedCodexSettings($ProjectRoot,$Request,$Binary,[switch]$NativeCheck){Assert-Life $NativeCheck 'Compatibility check omitted.';$script:lifeSaved=$Request}
$repair=Repair-SharedCodexPath $fixture ''
Assert-Life ($repair.State -ceq 'repaired' -and $script:lifeSaved.Paths.CodexCommand -ceq $new -and $script:lifeSaved.Paths.CodexHome -ceq $base.CodexHome) 'Recovery lost source or login directory.'
$script:lifeCandidates=@($new,(Join-Path $desktopRoot 'another\codex.exe'))
Assert-Life ((Repair-SharedCodexPath $fixture '').State -ceq 'manual') 'Ambiguous candidate auto-selected.'
$script:lifeCandidates=@($base.CodexCommand)
Assert-Life ((Repair-SharedCodexPath $fixture '').State -ceq 'manual') 'Unrelated installation auto-selected.'
$script:lifeCandidates=@($new)
function Save-SharedCodexSettings {throw '服务正在使用中'}
Assert-Life ((Repair-SharedCodexPath $fixture '').State -ceq 'waiting') 'Busy service was not deferred.'
function Save-SharedCodexSettings {throw 'Codex 原生兼容检查失败'}
Assert-Life ((Repair-SharedCodexPath $fixture '').State -ceq 'incompatible') 'Incompatible CLI accepted.'
Write-Output ('PASS: removal/restore/empty registry, confirmed deletion, custom/shared preservation, partial failure/retry, bounded CLI recovery. Fixture: '+$fixture)
