param([string]$ProjectRoot=(Split-Path $PSScriptRoot -Parent),[switch]$LifecycleOnly)
$ErrorActionPreference='Stop'
$evidence=Join-Path $PSScriptRoot 'bot-lifecycle\desktop-evidence'
$cache=Join-Path $ProjectRoot 'build-cache'
$variables=@{
    GOTOOLCHAIN='local';GOPROXY='off';GOMODCACHE=(Join-Path $cache 'modules');GOCACHE=(Join-Path $cache 'go-build');GOPATH=(Join-Path $cache 'gopath');CGO_ENABLED='0'
    GOTMPDIR=(Join-Path $cache 'tmp');TEMP=(Join-Path $cache 'tmp');TMP=(Join-Path $cache 'tmp')
    CC_DESKTOP_EXE=(Join-Path $PSScriptRoot '..\bin\desktop\tongxu.exe');CC_DESKTOP_EVIDENCE_DIR=$evidence
}
$saved=@{}
try{
    foreach($key in $variables.Keys){$saved[$key]=[Environment]::GetEnvironmentVariable($key,'Process');[Environment]::SetEnvironmentVariable($key,$variables[$key],'Process')}
    & (Join-Path $PSScriptRoot 'Test-BotLifecycle.ps1') -ProjectRoot $ProjectRoot
    if($LifecycleOnly){return}
    & (Join-Path $PSScriptRoot 'Test-MultipleBots.ps1') -ProjectRoot $ProjectRoot
    Push-Location -LiteralPath (Join-Path $ProjectRoot 'backend')
    try{
        & go.exe test ./cmd/group-assistant -run '^TestDesktopFrontendIsolatedIntegration$' -count=1 -timeout=240s -v
        if($LASTEXITCODE -ne 0){throw 'Desktop integration failed.'}
    }finally{Pop-Location}
}finally{foreach($key in $saved.Keys){[Environment]::SetEnvironmentVariable($key,$saved[$key],'Process')}}
