param([Parameter(Mandatory=$true)][ValidateSet('feishu','dingtalk')][string]$Platform,[string]$AppID='',[string]$RobotCode='',[switch]$Diagnostic)
$ErrorActionPreference='Stop'
$binary=Join-Path $PSScriptRoot 'bin\group-assistant.exe'
if($Diagnostic){
    if($Platform -ne 'dingtalk'){throw '此诊断版本用于钉钉。'}
    $binary=Join-Path $PSScriptRoot 'bin\group-assistant-dingtalk-diagnostic.exe'
}
if(-not(Test-Path -LiteralPath $binary -PathType Leaf)){throw '请先构建同序。'}
if(-not $AppID){$AppID=Read-Host 'App ID / Client ID'}
if($AppID -cnotmatch '^[A-Za-z0-9_-]{1,80}$'){throw '应用 ID 格式无效。'}
if($RobotCode -and $Platform -ne 'dingtalk'){throw '飞书不使用 RobotCode。'}
if($RobotCode -match '[\x00-\x20\x7f]' -or $RobotCode.Length -gt 128){throw 'RobotCode 格式无效。'}
. (Join-Path $PSScriptRoot 'Bot-Registry.ps1')
$probeRoot=Get-BotDataRoot $PSScriptRoot
$secret=Read-Host 'AppSecret / Client Secret（隐藏输入，不保存）' -AsSecureString
$start=[Diagnostics.ProcessStartInfo]::new()
$start.FileName=$binary;$start.Arguments='-probe-app '+$Platform;$start.UseShellExecute=$false
try{
    $start.EnvironmentVariables['CC_GROUP_BOT_ID']=$AppID
    $start.EnvironmentVariables['CC_GROUP_BOT_SECRET']=[Net.NetworkCredential]::new('', $secret).Password
    $start.EnvironmentVariables['CC_GROUP_ROBOT_CODE']=$RobotCode
    $start.EnvironmentVariables['CC_GROUP_PROBE_LOCK_ROOT']=$probeRoot
    $start.EnvironmentVariables.Remove('CC_GROUP_QQ_TOKEN')
    Write-Host '请先启用应用机器人和长连接 / Stream，发布至自己的组织并加入测试群。'
    Write-Host '在群内 @机器人发送 /whoami，记录完整的用户 ID 和群 ID；Ctrl+C 结束。'
    Write-Host '此入口只查询身份，不调用模型、不处理任务、不读取或下载附件，不支持私聊。'
    $process=[Diagnostics.Process]::Start($start)
    try{$process.WaitForExit();if($process.ExitCode -ne 0){throw '接入测试退出，请核对应用凭据、发布范围和平台权限。'}}finally{$process.Dispose()}
}finally{$start.EnvironmentVariables.Remove('CC_GROUP_BOT_SECRET');$secret.Dispose()}
