#Requires -Version 5.1
[CmdletBinding()]
param([switch]$Push)
$ErrorActionPreference = 'Stop'
function Run([string]$File, [string[]]$CommandArgs) {
    & $File @CommandArgs
    if ($LASTEXITCODE -ne 0) { throw "$File $($CommandArgs[0]) failed ($LASTEXITCODE)" }
}

Push-Location $PSScriptRoot
$created = $false
$work = Join-Path ([IO.Path]::GetTempPath()) ("cpa-sync-" + [guid]::NewGuid().ToString('N'))
try {
    $fork = 'https://github.com/ChiphaLo/CLIProxyAPI.git'
    $upstream = 'https://github.com/router-for-me/CLIProxyAPI.git'
    if ((Run git @('remote','get-url','origin')) -notmatch '^https://github\.com/ChiphaLo/CLIProxyAPI(\.git)?$') { throw 'Unexpected fork remote' }
    Run git @('fetch','--no-tags','origin','refs/heads/main:refs/remotes/origin/main')
    Run git @('fetch','--no-tags',$upstream,'refs/heads/main:refs/remotes/upstream/main')
    $base = Run git @('rev-parse','refs/remotes/origin/main')
    $tip = Run git @('rev-parse','refs/remotes/upstream/main')
    $count = Run git @('rev-list','--count',"$base..$tip")
    if ($count -eq '0') { Write-Host "GitHub main already includes $tip"; return }
    Write-Host "Merging $count upstream commits into GitHub main ($base)"
    Run git @('worktree','add','--detach',$work,$base)
    $created = $true
    Push-Location $work
    try {
        & git -c rerere.enabled=false merge --no-ff --no-commit $tip
        if ($LASTEXITCODE) {
            & git diff --name-only --diff-filter=U
            throw 'Merge failed. Manual review required. Nothing pushed.'
        }
        $protected = Run git @('diff','--cached','--name-only',$base,'--','.github','internal/chiphalo','cmd/cpa-*','Sync-Upstream.*','README*.md')
        if ($protected) { throw "Protected paths changed; review required: $protected" }
        Run git @('diff','--cached','--check')
        $tree = Run git @('write-tree')
        Run go @('build','-o',(Join-Path $work 'sync-server.exe'),'./cmd/server')
        Run go @('build','./cmd/cpa-gateway','./cmd/cpa-gui','./cmd/cpa-admin-helper')
        # Keep Windows test fixtures separate from the shared system temp directory.
        $oldTemp, $oldTmp = $env:TEMP, $env:TMP
        try {
            $testTemp = New-Item -ItemType Directory -Path (Join-Path $work '.sync-test-temp')
            $env:TEMP = $env:TMP = $testTemp.FullName
            Run go @('test','./internal/chiphalo/...','./internal/runtime/executor/...','./internal/thinking','./internal/translator/codex/openai/responses','./internal/translator/openai/openai/responses','./sdk/cliproxy/session','./sdk/cliproxy/usage','./sdk/cliproxy/auth','./sdk/api/handlers')
        } finally {
            $env:TEMP, $env:TMP = $oldTemp, $oldTmp
        }
        Run git @('diff','--exit-code','--quiet',$tree)
        if (!$Push) { Write-Host 'Validation passed. Preview only; nothing pushed.'; return }
        $commit = Run git @('commit-tree',$tree,'-p',$base,'-p',$tip,'-m',"Merge upstream CLIProxyAPI $tip into the CPA fork")
        $current = Run git @('ls-remote','--exit-code',$fork,'refs/heads/main')
        if (($current -split '\s+')[0] -ne $base) { throw 'Fork changed during validation. Please rerun.' }
        Run git @('push',$fork,"${commit}:refs/heads/main")
        $published = Run git @('ls-remote','--exit-code',$fork,'refs/heads/main')
        if (($published -split '\s+')[0] -ne $commit) { throw 'Remote verification failed. Check GitHub.' }
        Write-Host "Published $commit. Local checkout and production unchanged."
    } finally { Pop-Location }
} finally {
    try {
        if ($created) { Run git @('worktree','remove','--force',$work) }
    } finally { Pop-Location }
}
