# Builds tenkyu.exe and packages it as an installer (Inno Setup) or a portable zip.
# Kept ASCII-only so Windows PowerShell 5.1 reads it correctly without a BOM.
param(
    [Parameter(Mandatory = $true)]
    [ValidateSet('installer', 'portable')]
    [string]$Target
)

$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
Set-Location $repo

function Invoke-Native {
    param([string]$File, [string[]]$Arguments)
    Write-Host "> $File $($Arguments -join ' ')"
    & $File @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$File failed with exit code $LASTEXITCODE" }
}

function Assert-Command {
    param([string]$Name)
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "$Name was not found on PATH. See README.md (requirements)."
    }
}

function Find-Iscc {
    $onPath = Get-Command 'ISCC.exe' -ErrorAction SilentlyContinue
    if ($onPath) { return $onPath.Source }
    $candidates = @(
        (Join-Path $env:LOCALAPPDATA 'Programs\Inno Setup 6\ISCC.exe'),
        (Join-Path ${env:ProgramFiles(x86)} 'Inno Setup 6\ISCC.exe'),
        (Join-Path $env:ProgramFiles 'Inno Setup 6\ISCC.exe')
    )
    foreach ($path in $candidates) {
        if ($path -and (Test-Path $path)) { return $path }
    }
    throw 'Inno Setup 6 (ISCC.exe) was not found. Install it with: winget install JRSoftware.InnoSetup'
}

foreach ($name in 'go', 'task', 'pnpm') { Assert-Command $name }
$iscc = if ($Target -eq 'installer') { Find-Iscc } else { $null }

$version = (Get-Content (Join-Path $PSScriptRoot 'VERSION') -Raw).Trim()
$exe = Join-Path $repo 'build\tenkyu.exe'
$dist = Join-Path $repo 'dist'
New-Item -ItemType Directory -Force -Path $dist | Out-Null

Invoke-Native 'pnpm' @('--dir', 'frontend', 'install', '--frozen-lockfile')
Invoke-Native 'task' @('build')
if (-not (Test-Path $exe)) { throw "Build finished but $exe is missing." }

if ($Target -eq 'installer') {
    Invoke-Native $iscc @(
        '/Q',
        "/DAppVersion=$version",
        "/DSourceExe=$exe",
        "/DOutputDir=$dist",
        (Join-Path $PSScriptRoot 'installer.iss')
    )
    $output = Join-Path $dist "tenkyu-$version-setup.exe"
} else {
    $output = Join-Path $dist "tenkyu-$version-portable.zip"
    Compress-Archive -Path $exe -DestinationPath $output -Force
}

Write-Host ''
Write-Host "Done: $output" -ForegroundColor Green
