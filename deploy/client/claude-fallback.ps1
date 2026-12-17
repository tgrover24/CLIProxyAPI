# Starts Claude Code through your CLIProxyAPI proxy when the proxy is healthy, and with your
# own claude.ai login when it is not. Install: copy this file to $HOME\.cliproxy-claude.ps1,
# put the proxy address and key in $HOME\.cliproxy, and add this line to your $PROFILE:
#   . "$HOME\.cliproxy-claude.ps1"
# Set $env:CLIPROXY_OFF = '1' to skip the proxy for one terminal, and $env:CLIPROXY_CONFIG to
# read the settings from another file.

function claude {
    $real = Get-Command claude -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $real) { Write-Error 'claude.exe was not found on PATH.'; return }

    $cfg = @{}
    $file = if ($env:CLIPROXY_CONFIG) { $env:CLIPROXY_CONFIG } else { Join-Path $HOME '.cliproxy' }
    if (Test-Path $file) {
        foreach ($line in Get-Content $file) {
            if ($line -match '^\s*(CLIPROXY_URL|CLIPROXY_KEY)\s*=\s*(.*?)\s*$') { $cfg[$Matches[1]] = $Matches[2] }
        }
    }
    $url = "$($cfg['CLIPROXY_URL'])".TrimEnd('/')
    $key = $cfg['CLIPROXY_KEY']

    # Healthy means reachable within 3 seconds and serving at least one Claude model,
    # which it only does while a Claude account is signed in.
    $healthy = $false
    if ($env:CLIPROXY_OFF -ne '1' -and $url -and $key) {
        try {
            $models = Invoke-RestMethod -Uri "$url/v1/models" -Headers @{ 'x-api-key' = $key } -TimeoutSec 3
            $healthy = [bool]($models.data | Where-Object { $_.id -like 'claude-*' })
        } catch { }
    }

    $savedUrl = $env:ANTHROPIC_BASE_URL
    $savedToken = $env:ANTHROPIC_AUTH_TOKEN
    try {
        if ($healthy) {
            $env:ANTHROPIC_BASE_URL = $url
            $env:ANTHROPIC_AUTH_TOKEN = $key
            Write-Host "claude: using the proxy at $url" -ForegroundColor DarkGray
        } else {
            Remove-Item Env:ANTHROPIC_BASE_URL, Env:ANTHROPIC_AUTH_TOKEN -ErrorAction SilentlyContinue
            if ($env:CLIPROXY_OFF -eq '1') { Write-Host 'claude: proxy turned off (CLIPROXY_OFF), using your claude.ai login' -ForegroundColor DarkGray }
            elseif ($url) { Write-Host 'claude: proxy not reachable, using your claude.ai login' -ForegroundColor Yellow }
        }
        & $real.Source @args
    } finally {
        if ($null -ne $savedUrl) { $env:ANTHROPIC_BASE_URL = $savedUrl } else { Remove-Item Env:ANTHROPIC_BASE_URL -ErrorAction SilentlyContinue }
        if ($null -ne $savedToken) { $env:ANTHROPIC_AUTH_TOKEN = $savedToken } else { Remove-Item Env:ANTHROPIC_AUTH_TOKEN -ErrorAction SilentlyContinue }
    }
}
