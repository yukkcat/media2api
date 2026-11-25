param(
    [ValidateSet('operator', 'api', 'all')]
    [string]$Role = 'all',
    [string]$HttpAddr = '',
    [switch]$SkipDatabaseInit,
    [switch]$SkipBootstrap
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$projectRoot = Split-Path -Parent $PSScriptRoot
Set-Location $projectRoot
$applicationVersion = (Get-Content -Raw (Join-Path $projectRoot 'VERSION')).Trim()
$versionLinkerArgs = "-X main.version=$applicationVersion"

function Import-DotEnv([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) {
        throw "Missing $Path. Copy .env.example to .env and set a 32-byte MEDIA2API_OPERATOR_TOKEN."
    }
    foreach ($line in Get-Content -LiteralPath $Path) {
        $trimmed = $line.Trim()
        if (-not $trimmed -or $trimmed.StartsWith('#')) { continue }
        $separator = $trimmed.IndexOf('=')
        if ($separator -lt 1) { continue }
        $name = $trimmed.Substring(0, $separator).Trim()
        $value = $trimmed.Substring($separator + 1).Trim()
        if ($value.Length -ge 2 -and (($value.StartsWith('"') -and $value.EndsWith('"')) -or ($value.StartsWith("'") -and $value.EndsWith("'")))) {
            $value = $value.Substring(1, $value.Length - 2)
        }
        [Environment]::SetEnvironmentVariable($name, $value, 'Process')
    }
}

function Test-TcpPort([string]$HostName, [int]$Port) {
    $client = [System.Net.Sockets.TcpClient]::new()
    try {
        $pending = $client.BeginConnect($HostName, $Port, $null, $null)
        if (-not $pending.AsyncWaitHandle.WaitOne(1000)) { return $false }
        $client.EndConnect($pending)
        return $true
    } catch {
        return $false
    } finally {
        $client.Dispose()
    }
}

function Start-WslKeepAlive {
    $wsl = Get-Command wsl.exe -ErrorAction SilentlyContinue
    if (-not $wsl) { throw 'WSL is required for the documented local PostgreSQL setup.' }
    # cat waits on a pipe owned by this PowerShell process. Closing the pipe
    # (including when this process exits) ends the Linux process as well.
    $startInfo = [System.Diagnostics.ProcessStartInfo]::new()
    $startInfo.FileName = $wsl.Source
    $startInfo.Arguments = '-d Ubuntu-24.04 --exec /bin/cat'
    $startInfo.UseShellExecute = $false
    $startInfo.CreateNoWindow = $true
    $startInfo.RedirectStandardInput = $true
    $startInfo.RedirectStandardOutput = $true
    $startInfo.RedirectStandardError = $true
    $process = [System.Diagnostics.Process]::new()
    $process.StartInfo = $startInfo
    [void]$process.Start()
    Start-Sleep -Milliseconds 500
    if ($process.HasExited) {
        $process.Dispose()
        throw 'Could not keep Ubuntu-24.04 running for PostgreSQL. Check the WSL distribution and try again.'
    }
    return $process
}

Import-DotEnv (Join-Path $projectRoot '.env')

if ([string]::IsNullOrWhiteSpace($env:DATABASE_URL)) {
    $env:DATABASE_URL = 'postgres://media2api:media2api_dev@127.0.0.1:5432/media2api?sslmode=disable'
}
$databaseUri = $null
if (-not [Uri]::TryCreate($env:DATABASE_URL, [UriKind]::Absolute, [ref]$databaseUri) -or $databaseUri.Scheme -notin @('postgres', 'postgresql') -or -not $databaseUri.Host) {
    throw 'DATABASE_URL must be a postgres:// or postgresql:// URL with a database host.'
}
$databaseHost = $databaseUri.Host
$databasePort = if ($databaseUri.Port -lt 0) { 5432 } else { $databaseUri.Port }
if ([string]::IsNullOrWhiteSpace($env:MEDIA2API_CLIENT_KEY_PEPPER)) {
    $env:MEDIA2API_CLIENT_KEY_PEPPER = 'bWVkaWEyYXBpLWRldi1wZXBwZXItcm90YXRlLW1lLTAx'
}
if ([string]::IsNullOrWhiteSpace($env:MEDIA2API_OBJECT_STORE_DRIVER)) {
    $env:MEDIA2API_OBJECT_STORE_DRIVER = 'local'
}
if ([string]::IsNullOrWhiteSpace($env:MEDIA2API_OBJECT_STORE_ROOT)) {
    $env:MEDIA2API_OBJECT_STORE_ROOT = Join-Path $projectRoot 'data/media2api-objects'
}
if ($Role -in @('all', 'api') -and [string]::IsNullOrWhiteSpace($env:REDIS_URL)) {
    $env:REDIS_URL = 'redis://127.0.0.1:6379/0'
}

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    throw 'Go is required. Install Go 1.26 or a compatible current Go toolchain.'
}

# PostgreSQL is managed by WSL for the documented local setup. An attached WSL
# process keeps the distro alive while Windows-hosted Go services use its DB;
# WSL otherwise shuts down the distro after the short service-start command.
$wslKeepAlive = $null
$exitCode = 1
try {
    $usesLocalWslPostgres = $databaseHost -in @('127.0.0.1', 'localhost') -and $databasePort -eq 5432
    if ($usesLocalWslPostgres) {
        $listenerOwners = @()
        try {
            $listenerOwners = @(Get-NetTCPConnection -State Listen -LocalPort $databasePort -ErrorAction Stop | Select-Object -ExpandProperty OwningProcess -Unique)
        } catch { }
        $isWslForward = $false
        foreach ($owner in $listenerOwners) {
            $ownerProcess = Get-Process -Id $owner -ErrorAction SilentlyContinue
            if ($ownerProcess -and $ownerProcess.ProcessName -eq 'wslrelay') { $isWslForward = $true }
        }

        if ($isWslForward -or -not (Test-TcpPort $databaseHost $databasePort)) {
            $wslKeepAlive = Start-WslKeepAlive
            & wsl.exe -d Ubuntu-24.04 -- sudo service postgresql start
            if ($LASTEXITCODE -ne 0) { throw "Could not start PostgreSQL in Ubuntu-24.04 (wsl exit code $LASTEXITCODE)." }
        }
    }
    if (-not (Test-TcpPort $databaseHost $databasePort)) {
        throw "PostgreSQL is not reachable at $databaseHost`:$databasePort. Start the configured database or check DATABASE_URL."
    }
    if ($Role -in @('all', 'api') -and -not (Test-TcpPort '127.0.0.1' 6379)) {
        if (Get-Command wsl.exe -ErrorAction SilentlyContinue) {
            & wsl.exe -d Ubuntu-24.04 -- bash -lc 'sudo service redis-server start || sudo service valkey-server start'
            if ($LASTEXITCODE -ne 0) { throw "Could not start Redis in Ubuntu-24.04 (wsl exit code $LASTEXITCODE)." }
        }
    }
    if ($Role -in @('all', 'api') -and -not (Test-TcpPort '127.0.0.1' 6379)) {
        throw 'Redis is not reachable at 127.0.0.1:6379. Install/start redis-server in WSL or set REDIS_URL to a reachable instance.'
    }

    if ([string]::IsNullOrWhiteSpace($HttpAddr)) {
        $HttpAddr = ':8080'
    }
    $env:MEDIA2API_ROLE = $Role
    $env:MEDIA2API_HTTP_ADDR = $HttpAddr

    if (-not $SkipDatabaseInit) {
        & go run -ldflags $versionLinkerArgs ./cmd/media2api init-db
        if ($LASTEXITCODE -ne 0) { throw "Database initialization failed (exit code $LASTEXITCODE)." }
    }
    if (-not $SkipBootstrap) {
        & go run -ldflags $versionLinkerArgs ./cmd/media2api bootstrap
        if ($LASTEXITCODE -ne 0) { throw "Database bootstrap failed (exit code $LASTEXITCODE)." }
    }

    Write-Host "Starting Media2API role '$Role' at http://127.0.0.1$HttpAddr (Docker not required)."
    if ($Role -eq 'all') {
        Write-Host 'The application serves the console, Operator API, and public API at http://127.0.0.1:8080/. Vite is optional for hot reload.'
    } elseif ($Role -eq 'operator') {
        Write-Host 'The Operator API is available under /operator/v1 on the application address. Vite is optional for hot reload.'
    } else {
        Write-Host 'The public API is available on the application address. Vite is optional for hot reload.'
    }
    & go run -ldflags $versionLinkerArgs ./cmd/media2api --role $Role --http-addr $HttpAddr
    $exitCode = $LASTEXITCODE
} finally {
    if ($wslKeepAlive) {
        if (-not $wslKeepAlive.HasExited) {
            $wslKeepAlive.StandardInput.Close()
            if (-not $wslKeepAlive.WaitForExit(3000)) { $wslKeepAlive.Kill() }
        }
        $wslKeepAlive.Dispose()
    }
}
exit $exitCode
