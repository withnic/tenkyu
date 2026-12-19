param(
    [Parameter(Mandatory)] [string] $ExePath,
    [int] $TimeoutMilliseconds = 5000,
    [int] $PollMilliseconds = 25
)

$ErrorActionPreference = 'Stop'
$expectedTitle = 'tenkyu（天球）'
$start = [System.Diagnostics.ProcessStartInfo]::new($ExePath)
$start.UseShellExecute = $false
$start.WorkingDirectory = Split-Path -Parent $ExePath
$start.EnvironmentVariables['TENKYU_WEBVIEW_DATA_DIR'] = Join-Path $start.WorkingDirectory 'webview'
$start.EnvironmentVariables['TENKYU_CONFIG_PATH'] = Join-Path $start.WorkingDirectory 'config.jsonc'
$start.EnvironmentVariables['TENKYU_DB_PATH'] = Join-Path $start.WorkingDirectory 'tenkyu.db'

$clock = [System.Diagnostics.Stopwatch]::StartNew()
$process = [System.Diagnostics.Process]::Start($start)
try {
    $appPid = $process.Id
    Write-Output "PID=$appPid"

    do {
        $process.Refresh()
        if ($process.HasExited) { throw "PID $appPid exited before opening a window (exit $($process.ExitCode))" }
        if ($process.MainWindowHandle -ne [IntPtr]::Zero) { break }
        Start-Sleep -Milliseconds $PollMilliseconds
    } while ($clock.ElapsedMilliseconds -lt $TimeoutMilliseconds)
    $opened = $clock.ElapsedMilliseconds
    if ($process.MainWindowHandle -eq [IntPtr]::Zero -or $opened -ge $TimeoutMilliseconds) {
        throw "PID $appPid did not open a main window within ${TimeoutMilliseconds}ms"
    }
    Write-Output "PID=$appPid window=${opened}ms"

    # The title changes only after the embedded JavaScript calls the generated Go binding.
    $clock.Restart()
    do {
        $process.Refresh()
        if ($process.HasExited) { throw "PID $appPid exited before the generated assets ran (exit $($process.ExitCode))" }
        if ($process.MainWindowTitle -ceq $expectedTitle) { break }
        Start-Sleep -Milliseconds $PollMilliseconds
    } while ($clock.ElapsedMilliseconds -lt $TimeoutMilliseconds)
    if ($process.MainWindowTitle -cne $expectedTitle -or $clock.ElapsedMilliseconds -ge $TimeoutMilliseconds) {
        throw "PID $appPid did not display the title from the embedded assets: $($process.MainWindowTitle)"
    }

    $clock.Restart()
    if (-not $process.CloseMainWindow()) { throw "CloseMainWindow failed for PID $appPid" }
    $remaining = [Math]::Max(0, $TimeoutMilliseconds - $clock.ElapsedMilliseconds)
    if (-not $process.WaitForExit($remaining) -or $clock.ElapsedMilliseconds -ge $TimeoutMilliseconds) {
        throw "PID $appPid did not exit within ${TimeoutMilliseconds}ms after CloseMainWindow"
    }
    if ($process.ExitCode -ne 0) { throw "PID $appPid exited with code $($process.ExitCode)" }
    Write-Output "T-BUILD-01 PID=$appPid window=${opened}ms embedded-title=ok close=$($clock.ElapsedMilliseconds)ms exit=0"
} finally {
    if (-not $process.HasExited) {
        & taskkill.exe /PID $process.Id /T /F
        if (-not $process.HasExited) { $process.Kill() }
        if (-not $process.WaitForExit($TimeoutMilliseconds)) { throw "Failed to reap PID $($process.Id)" }
    }
    $process.Dispose()
}
