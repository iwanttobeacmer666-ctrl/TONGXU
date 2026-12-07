param(
    [string]$ProjectRoot = (Split-Path $PSScriptRoot -Parent),
    [string]$Binary = (Join-Path $PSScriptRoot 'wecom-ready\bin\group-assistant.exe')
)
$ErrorActionPreference = 'Stop'
. (Join-Path $ProjectRoot 'Bot-Registry.ps1')

function Assert-ChatSettings([bool]$Condition, [string]$Message) {
    if (-not $Condition) { throw $Message }
}

$fixture = Join-Path $PSScriptRoot ('wecom-settings-fixture-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path (Join-Path $fixture 'runtime'), (Join-Path $fixture 'bin') | Out-Null
foreach ($name in @('Desktop-Operator.ps1','Bot-Registry.ps1','Operator-Setup.ps1','Operator-Paths.ps1','Runtime-Paths.ps1')) {
    Copy-Item -LiteralPath (Join-Path $ProjectRoot $name) -Destination (Join-Path $fixture $name)
}
Copy-Item -LiteralPath $Binary -Destination (Join-Path $fixture 'bin\group-assistant.exe')
$base = Get-Content -LiteralPath (Join-Path $ProjectRoot 'config.group-assistant.example.json') -Raw -Encoding UTF8 | ConvertFrom-Json
$base.Owner = 'fixture-owner'
$base.Groups = @('fixture-group')
$base.CodexHome = Join-Path $fixture 'runtime\codex-home'
$base.CodexCommand = Join-Path $fixture 'bin\group-assistant.exe'
foreach ($key in @('DataDir','WorkDir','SoftwareDir','StateDir')) { $base.$key = Join-Path $fixture ('data-' + $key) }
Write-PrivateJson (Join-Path $fixture 'config.group-assistant.json') $base

function Call-Desktop([string]$Action, $Request=$null, [string]$ID='legacy') {
    $shell = Join-Path ([Environment]::GetFolderPath('System')) 'WindowsPowerShell\v1.0\powershell.exe'
    $start = [Diagnostics.ProcessStartInfo]::new()
    $start.FileName = $shell
    $start.Arguments = '-NoProfile -NonInteractive -File "'+(Join-Path $fixture 'Desktop-Operator.ps1')+'" -ProjectRoot "'+$fixture+'" -Action '+$Action+' -InstanceID '+$ID
    $start.UseShellExecute=$false
    $start.CreateNoWindow=$true
    $start.RedirectStandardInput=$true
    $start.RedirectStandardOutput=$true
    $start.RedirectStandardError=$true
    $start.StandardOutputEncoding=[Text.UTF8Encoding]::new($false)
    $proc=[Diagnostics.Process]::Start($start)
    try {
        if ($null -ne $Request) {
            $inputBytes=[Text.Encoding]::UTF8.GetBytes(($Request | ConvertTo-Json -Depth 12 -Compress))
            $proc.StandardInput.BaseStream.Write($inputBytes,0,$inputBytes.Length)
        }
        $proc.StandardInput.Close()
        $out=$proc.StandardOutput.ReadToEndAsync()
        $err=$proc.StandardError.ReadToEndAsync()
        if (-not $proc.WaitForExit(30000)) { $proc.Kill(); throw 'Desktop settings fixture timed out.' }
        $null=$err.GetAwaiter().GetResult()
        $json=$out.GetAwaiter().GetResult()
        if ([string]::IsNullOrWhiteSpace($json)) { throw "Desktop PowerShell did not return JSON (exit $($proc.ExitCode))." }
        return $json | ConvertFrom-Json
    } finally { $proc.Dispose() }
}

$legacyChat = [pscustomobject]@{
    Mode='reply';Group='fixture-group';ReadChatID='authorized-old-group';CLIPath=(Join-Path $fixture 'tools\wecom-cli.exe')
    CLIConfigDir=(Join-Path $fixture 'runtime\wecom-cli');ReadTimeZone='Asia/Shanghai'
    TextEndpoint='https://example.invalid/v1/chat/completions';TextModel='fixture-old-model';ProtectedTextKey='synthetic-old-placeholder'
}
$setup = [pscustomobject]@{Version=1;Owner=$base.Owner;BotID='fixture-bot';ProtectedSecret='synthetic-placeholder';WeComChat=$legacyChat;Groups=@([pscustomobject]@{ID='fixture-group';Enabled=$true;Members=@()})}
$settingsPath = Join-Path $fixture 'runtime\operator-setup.json'
Write-PrivateJson $settingsPath $setup
$initial=Call-Desktop 'read'
Assert-ChatSettings ($initial.Success -and $initial.WeComChat.Groups[0].Mode -ceq 'reply' -and
    $initial.WeComChat.Groups[0].ReadChatID -ceq 'authorized-old-group' -and $initial.WeComChat.Model -ceq '' -and
    $initial.WeComChat.CLIConfigDir -ceq $legacyChat.CLIConfigDir -and
    ($initial|ConvertTo-Json -Depth 12) -notmatch 'fixture-old-model|synthetic-old-placeholder|example\.invalid') 'Legacy authorization, group or paused-model migration failed.'
$legacyEffective=New-EffectiveConfig $base $setup -Formal -WeComOnly
Assert-ChatSettings ($legacyEffective.WeComChat.Groups[0].Mode -ceq 'reply' -and $legacyEffective.WeComChat.Model -ceq '' -and
    $legacyEffective.WeComChat.Groups[0].ReadChatID -ceq 'authorized-old-group') 'Legacy reply intent or read group was lost at launch.'
$officeOnly=$setup | Select-Object -Property * -ExcludeProperty WeComChat
Assert-ChatSettings ($null -eq (New-EffectiveConfig $base $officeOnly -Formal -WeComOnly).PSObject.Properties['WeComChat']) 'A bot with no reader settings could not create an office-only runtime config.'

$options=[ordered]@{
    CLIPath=(Join-Path $fixture 'tools\wecom-cli.exe');
    CLIConfigDir=(Join-Path $fixture 'runtime\wecom-cli');ReadTimeZone='Asia/Shanghai';
    Model='fixture-reply-model';Effort='low';Agent='codex'
    Groups=@([ordered]@{Group='fixture-group';ReadChatID='authorized-cli-group';Label='Test group';Mode='observe';Preview=$true})
}
$saved=Call-Desktop 'save' @{Version=$initial.Version;WeComChat=$options}
Assert-ChatSettings $saved.Success ("Settings save failed: " + ($saved | ConvertTo-Json -Compress))
$stored=Read-OperatorSetup $settingsPath $base
$current=Call-Desktop 'read'
Assert-ChatSettings ($current.WeComChat.Groups[0].Mode -ceq 'observe' -and $current.WeComChat.Groups[0].Preview -and
    $current.WeComChat.Model -ceq 'fixture-reply-model' -and $current.WeComChat.Effort -ceq 'low') 'Saved observe mode or independent model selection is missing.'
$effective=New-EffectiveConfig $base $stored -Formal -WeComOnly
Assert-ChatSettings ($effective.WeComChat.BotID -ceq 'fixture-bot' -and $effective.WeComChat.Groups[0].ReadChatID -ceq 'authorized-cli-group' -and $null -eq $effective.WeComChat.PSObject.Properties['ProtectedTextKey']) 'Effective configuration lost group and account scoping or included the old key.'
$other=Call-Desktop 'create' @{Name='Second fixture';Platform='wecom'}
Assert-ChatSettings $other.Success 'Could not create the second fixture.'
$otherRead=Call-Desktop 'read' $null $other.ID
Assert-ChatSettings ($otherRead.Success -and $otherRead.WeComChat.Groups.Count -eq 0 -and $otherRead.WeComChat.Model -ceq '') 'The second bot inherited chat settings.'
$options.CLIConfigDir=$otherRead.WeComChat.CLIConfigDir
$options.Groups=@(
    @{Group='first-group';ReadChatID='first-reader';Label='First fixture';Mode='observe';Preview=$false},
    @{Group='second-group';ReadChatID='';Label='';Mode='reply';Preview=$false},
    @{Group='third-group';ReadChatID='third-reader';Label='Third fixture';Mode='off';Preview=$false}
)
$created=Call-Desktop 'save' @{
    Version='';Owner='second-owner';BotID='second-fixture-bot';Secret='synthetic-only'
    FirstGroup='first-group';InitialWeComGroups=@('second-group','third-group');WeComChat=$options
    AgentSettings=@{Engine='codex';Model='fixture-office-model';Effort='high';Prompt=''}
} $other.ID
Assert-ChatSettings $created.Success ("First connection and context save failed: " + ($created|ConvertTo-Json -Compress))
$otherSaved=Call-Desktop 'read' $null $other.ID
Assert-ChatSettings ($otherSaved.WeComChat.Groups.Count -eq 3 -and $otherSaved.WeComChat.Groups[1].ReadChatID -ceq '' -and
    $otherSaved.WeComChat.Groups[1].Mode -ceq 'reply' -and $otherSaved.AgentSettings.Model -ceq 'fixture-office-model' -and
    $otherSaved.WeComChat.Model -ceq 'fixture-reply-model') 'Initial multi-group settings, pending authorization or model separation did not persist.'
$otherContext=Get-BotContext $fixture $other.ID
$otherSetup=Read-OperatorSetup $otherContext.Settings $otherContext.Base
$otherEffective=New-EffectiveConfig $otherContext.Base $otherSetup -Formal -WeComOnly
Assert-ChatSettings ($otherEffective.WeComChat.Groups.Count -eq 2 -and $otherEffective.WeComChat.Groups.Group -cnotcontains 'third-group') 'Disabled context groups reached the runtime.'
$options.Groups[2].ReadChatID='first-reader'
$rejected=Call-Desktop 'save' @{Version=$otherSaved.Version;WeComChat=$options} $other.ID
Assert-ChatSettings (!$rejected.Success) 'A single reader group could be paired with two bot groups.'
$otherSetup.Groups=@($otherSetup.Groups | Where-Object ID -CEQ 'third-group')
Write-PrivateJson $otherContext.Settings $otherSetup
$partialRoster=Call-Desktop 'read' $null $other.ID
Assert-ChatSettings ($partialRoster.Success -and $partialRoster.WeComChat.Groups.Count -eq 1 -and
    $partialRoster.WeComChat.Groups[0].Group -ceq 'third-group') 'Removed roster groups remained in the desktop context settings.'
$context=Get-BotContext $fixture
$stored.WeComChat.Groups[0].Mode='off'
Write-BotPendingSettings $context $stored
$pending=Call-Desktop 'read'
Assert-ChatSettings ($pending.PendingRestart -and $pending.WeComChat.Groups[0].Mode -ceq 'off') 'Pending off mode did not survive the desktop settings path.'
Assert-ChatSettings ($null -eq (New-EffectiveConfig $base $stored -Formal -WeComOnly).PSObject.Properties['WeComChat']) 'Disabled chat should not start a worker.'
Write-Output 'PASS: first-save group settings, legacy migration, independent model, launch projection, and restart.'
