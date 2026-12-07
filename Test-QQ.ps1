param([string]$AppID='')
$ErrorActionPreference='Stop'
$binary=Join-Path $PSScriptRoot 'bin\group-assistant.exe'
if(-not(Test-Path -LiteralPath $binary -PathType Leaf)){throw '请先构建同序。'}
if(-not $AppID){$AppID=Read-Host 'QQ AppID'}
if($AppID -cnotmatch '^[1-9][0-9]{0,17}$'){throw 'AppID 格式无效。'}
$secret=Read-Host 'AppSecret（隐藏输入，不保存）' -AsSecureString
$start=[Diagnostics.ProcessStartInfo]::new()
$start.FileName=$binary;$start.Arguments='-probe-qq';$start.UseShellExecute=$false
try{
    $start.EnvironmentVariables['CC_GROUP_BOT_ID']=$AppID
    $start.EnvironmentVariables['CC_GROUP_BOT_SECRET']=[Net.NetworkCredential]::new('', $secret).Password
    $start.EnvironmentVariables.Remove('CC_GROUP_QQ_TOKEN')
    Write-Host '请先在 QQ 开放平台启用 WebSocket，把机器人加入你管理的测试群。'
    Write-Host '在群里 @机器人 /whoami，记录用户 ID 和群 ID；这不是数字 QQ 号。Ctrl+C 结束。'
    Write-Host '此入口不调用模型、不处理任务、不读取或下载附件。'
    $process=[Diagnostics.Process]::Start($start)
    try{$process.WaitForExit();if($process.ExitCode -ne 0){throw 'QQ 接入测试退出，请核对 AppID、AppSecret、WebSocket 和开放平台权限。'}}finally{$process.Dispose()}
}finally{
    $start.EnvironmentVariables.Remove('CC_GROUP_BOT_SECRET')
    $secret.Dispose()
}
