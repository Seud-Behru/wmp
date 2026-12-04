param(
    [ValidateSet("up", "down", "version", "force")]
    [string]$Direction = "up",
    [int]$Steps = 0,
    [int]$ForceVersion = 0
)

$ErrorActionPreference = "Stop"

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$repoRoot = Split-Path -Parent $scriptDir
$envFile = Join-Path $repoRoot ".env"

if (Test-Path $envFile) {
    Get-Content $envFile | ForEach-Object {
        $line = $_.Trim()
        if ($line -and -not $line.StartsWith("#")) {
            $parts = $line -split "=", 2
            if ($parts.Length -eq 2) {
                $k = $parts[0].Trim()
                $v = $parts[1].Trim().Trim('"').Trim("'")
                if (-not [Environment]::GetEnvironmentVariable($k)) {
                    [Environment]::SetEnvironmentVariable($k, $v, "Process")
                }
            }
        }
    }
}

$databaseUrl = [Environment]::GetEnvironmentVariable("DATABASE_URL")
if (-not $databaseUrl) {
    Write-Error "DATABASE_URL must be set in environment or .env"
    exit 1
}

$migrateArgs = @("-path", "migrations", "-database", $databaseUrl)

switch ($Direction) {
    "up" {
        if ($Steps -gt 0) { $migrateArgs += @("up", "$Steps") } else { $migrateArgs += "up" }
    }
    "down" {
        if ($Steps -gt 0) { $migrateArgs += @("down", "$Steps") } else { $migrateArgs += @("down", "1") }
    }
    "version" { $migrateArgs += "version" }
    "force" {
        if ($ForceVersion -le 0) {
            Write-Error "Provide -ForceVersion <int> when using -Direction force"
            exit 1
        }
        $migrateArgs += @("force", "$ForceVersion")
    }
}

Push-Location $repoRoot
try {
    $migrateCmd = Get-Command migrate -ErrorAction SilentlyContinue
    if ($migrateCmd) {
        & $migrateCmd.Source @migrateArgs
    } else {
        & go run -tags "postgres" github.com/golang-migrate/migrate/v4/cmd/migrate@v4.18.2 @migrateArgs
    }
    if ($LASTEXITCODE -ne 0) {
        exit $LASTEXITCODE
    }
} finally {
    Pop-Location
}
