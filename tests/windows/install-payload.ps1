# Serve the output of install-payload-fixture.sh over HTTP. Run in Windows PowerShell.
param(
  [Parameter(Mandatory)][string]$Base,
  [string]$Installer = "$PSScriptRoot\..\..\install.ps1",
  [string]$Launcher = "$PSScriptRoot\..\..\bin\offstage-mcp.cmd",
  [string]$BrowserTest
)
$ErrorActionPreference = 'Stop'
$root = Join-Path ([IO.Path]::GetTempPath()) ("offstage-payload-test-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path "$root\local", "$root\roaming", "$root\home", "$root\independent" | Out-Null
$env:LOCALAPPDATA = "$root\local"
$env:APPDATA = "$root\roaming"
$env:USERPROFILE = "$root\home"
$env:OFFSTAGE_NO_AUTO_UPDATE = '1'
$env:OFFSTAGE_NO_UPDATE_CHECK = '1'
$env:OFFSTAGE_BETA_KEY = ''
$env:OFFSTAGE_BIN_DIR = "$root\test bin"
$env:OFFSTAGE_BARE_RELEASE_BASE = "$Base/bare/v0.1.34"
$env:OFFSTAGE_BARE_VERSION = 'v0.0.0'
$bin = $env:OFFSTAGE_BIN_DIR
$exe = Join-Path $bin 'offstage.exe'
$files = 'offstage.exe', 'offstage-apps.exe', 'bare-mcp.exe', 'bare-drive.exe', 'release.tsv'
$oldTag = 'v9.1.0-beta.1'
$newTag = 'v9.1.0-beta.2'

function Install-Fixture($dir, $tag, $status = 0, [switch]$Repair) {
  $env:OFFSTAGE_VERSION = $tag
  $env:OFFSTAGE_RELEASE_BASE = "$Base/$dir"
  $mode = @(if ($Repair) { '-BareOnly' } else { '-Agents', 'none' })
  & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $Installer @mode
  if ($LASTEXITCODE -ne $status) { throw "$dir returned $LASTEXITCODE (expected $status)" }
}

function Hashes($dir) {
  foreach ($name in $files) { (Get-FileHash -LiteralPath (Join-Path $dir $name)).Hash }
}

function Reply($proc) {
  $read = $proc.StandardOutput.ReadLineAsync()
  if (-not $read.Wait(30000) -or -not $read.Result) { throw 'MCP server did not return a JSON reply' }
  $read.Result | ConvertFrom-Json
}

function Start-Mcp($file, $flags) {
  $info = New-Object Diagnostics.ProcessStartInfo -Property @{
    FileName = $file; Arguments = $flags; UseShellExecute = $false
    RedirectStandardInput = $true; RedirectStandardOutput = $true
  }
  $proc = [Diagnostics.Process]::Start($info)
  try {
    $proc.StandardInput.WriteLine('{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}')
    if (-not (Reply $proc).result.serverInfo) { throw 'MCP initialization failed' }
    $proc.StandardInput.WriteLine('{"jsonrpc":"2.0","method":"notifications/initialized"}')
    $proc.StandardInput.WriteLine('{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}')
    if ('browser_open' -notin (Reply $proc).result.tools.name) { throw 'pinned Bare did not initialize' }
    $proc
  } catch {
    Stop-Mcp $proc
    throw
  }
}

function Stop-Mcp($proc) {
  $proc.StandardInput.Close()
  if (-not $proc.WaitForExit(10000)) { $proc.Kill(); $proc.WaitForExit() }
  $proc.Dispose()
  Stop-Update
}

# The launcher updates an installed payload in a background installer.
function Stop-Update([switch]$Kill) {
  Get-CimInstance Win32_Process -Filter "Name = 'powershell.exe'" |
    Where-Object CommandLine -like '*install.ps1*-BinaryOnly*' | ForEach-Object {
      if ($Kill) { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
      else { Wait-Process -Id $_.ProcessId -Timeout 60 -ErrorAction SilentlyContinue }
    }
}

try {
  Install-Fixture release $oldTag
  $initial = (Hashes $bin) -join ','
  & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $Installer -Channel stable -BinaryOnly
  if ($LASTEXITCODE -ne 1 -or ((Hashes $bin) -join ',') -ne $initial) {
    throw 'stable channel accepted a beta pin or changed the installed payload'
  }
  $config = Join-Path $env:APPDATA 'offstage\config.toml'
  Add-Content -LiteralPath $config '# existing configuration'
  $profile = New-Item -ItemType Directory (Join-Path $env:APPDATA 'bare\profiles\saved')
  Set-Content -LiteralPath (Join-Path $profile.FullName 'prefs') 'existing profile'
  $configHash = (Get-FileHash -LiteralPath $config).Hash
  foreach ($name in $files) { Copy-Item -LiteralPath (Join-Path $bin $name) "$root\independent" }
  $env:PATH = "$root\independent;$env:PATH"
  $running = Start-Mcp $exe 'mcp'
  try {
    foreach ($bad in 'corrupt', 'missing', 'duplicate', 'invalid', 'incomplete') {
      Install-Fixture $bad $newTag 1
      if (((Hashes $bin) -join ',') -ne $initial) { throw "$bad changed the installed payload" }
    }
    Install-Fixture legacy 'v9.1.0' 1
    if (((Hashes $bin) -join ',') -ne $initial) { throw 'stable 404 changed the installed payload' }
    Stop-Mcp (Start-Mcp $exe 'mcp')

    # Lock the last destination against renames. The other files must roll back.
    $hold = [IO.File]::Open((Join-Path $bin 'release.tsv'), 'Open', 'Read', 'ReadWrite')
    try { Install-Fixture upgrade $newTag 1 } finally { $hold.Dispose() }
    if (((Hashes $bin) -join ',') -ne $initial) { throw 'partial swap did not restore the previous payload' }

    # Keep the old process running while replacing its executable.
    Install-Fixture upgrade $newTag
    if ($running.HasExited -or (& $exe version) -ne $newTag) { throw 'running executable upgrade failed' }
  } finally {
    Stop-Mcp $running
  }

  # A second installer must wait until the per-directory lock is released.
  $hold = [IO.File]::Open("$exe.update.lock", 'Open', 'ReadWrite', 'None')
  try {
    $waiting = Start-Process powershell.exe -ArgumentList "-NoProfile -ExecutionPolicy Bypass -File `"$Installer`" -BareOnly" -PassThru
    if ($waiting.WaitForExit(1500)) { throw 'second installer did not wait for the lock' }
  } finally {
    $hold.Dispose()
  }
  if (-not $waiting.WaitForExit(30000) -or $waiting.ExitCode -ne 0) { throw 'second installer failed after lock release' }
  $waiting.Dispose()

  $upgraded = (Hashes $bin) -join ','
  Remove-Item -LiteralPath (Join-Path $bin 'bare-drive.exe')
  Install-Fixture upgrade $newTag -Repair
  if (((Hashes $bin) -join ',') -ne $upgraded) { throw 'repair did not restore the pinned payload' }
  Stop-Mcp (Start-Mcp 'cmd.exe' ('/d /c ""' + $Launcher + '""'))

  # The launcher verifies a newer installed payload against its local manifest.
  New-Item -ItemType Directory -Path "$root\plugin\bin", "$root\plugin\.claude-plugin" | Out-Null
  Copy-Item -LiteralPath $Installer "$root\plugin\install.ps1"
  Copy-Item -LiteralPath $Launcher "$root\plugin\bin\offstage-mcp.cmd"
  Set-Content -LiteralPath "$root\plugin\.claude-plugin\plugin.json" '{"version":"9.1.0-beta.1"}'
  $env:OFFSTAGE_VERSION = ''
  $env:OFFSTAGE_RELEASE_BASE = ''
  Stop-Mcp (Start-Mcp 'cmd.exe' ('/d /c ""' + "$root\plugin\bin\offstage-mcp.cmd" + '""'))
  if (((Hashes $bin) -join ',') -ne $upgraded) { throw 'implicit launcher downgraded the installed payload' }
  if ($BrowserTest) {
    & $BrowserTest -offstage $exe
    if ($LASTEXITCODE -ne 0) { throw "browser E2E failed ($LASTEXITCODE)" }
  }

  Install-Fixture release $oldTag
  if (((Hashes $bin) -join ',') -ne $initial) { throw 'pin did not roll back the entire payload' }
  if ((Get-FileHash -LiteralPath $config).Hash -ne $configHash -or
      (Get-Content -LiteralPath (Join-Path $profile.FullName 'prefs')) -ne 'existing profile') {
    throw 'existing config or profile changed'
  }

  # The launcher serves the installed payload while an update downloads.
  # Claude Code stops a server that does not answer within 30 s.
  $stall = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
  $stall.Start()
  try {
    Set-Content -LiteralPath "$root\plugin\.claude-plugin\plugin.json" '{"version":"9.1.0-beta.2"}'
    $env:OFFSTAGE_VERSION = ''
    $env:OFFSTAGE_RELEASE_BASE = "http://127.0.0.1:$($stall.LocalEndpoint.Port)"
    $started = [Diagnostics.Stopwatch]::StartNew()
    $proc = Start-Mcp 'cmd.exe' ('/d /c ""' + "$root\plugin\bin\offstage-mcp.cmd" + '""')
    if ($started.Elapsed.TotalSeconds -gt 10) { throw 'launcher waited for the update before it served' }
    Stop-Update -Kill
    Stop-Mcp $proc
  } finally {
    Stop-Update -Kill
    $stall.Stop()
  }
  if (((Hashes $bin) -join ',') -ne $initial) { throw 'stalled update changed the installed payload' }

  $proc = Start-Process powershell.exe -Wait -PassThru -NoNewWindow -ArgumentList @(
    '-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', ('"' + $Installer + '"'), '-Uninstall')
  if ($proc.ExitCode -ne 0 -or (Test-Path -LiteralPath $exe) -or (Test-Path -LiteralPath (Join-Path $bin 'bare-mcp.exe'))) {
    throw 'uninstall did not remove the managed payload'
  }
  if ((Get-FileHash -LiteralPath $config).Hash -ne $configHash -or
      (Get-Content -LiteralPath (Join-Path $profile.FullName 'prefs')) -ne 'existing profile') {
    throw 'uninstall removed existing config or profile'
  }

  $env:OFFSTAGE_BIN_DIR = "$root\legacy"
  Install-Fixture legacy $oldTag
  if ((& "$root\legacy\offstage.exe" version) -ne $oldTag -or (Test-Path "$root\legacy\release.tsv")) {
    throw 'explicit legacy prerelease fallback failed'
  }

  $env:OFFSTAGE_BIN_DIR = ''
  $env:OFFSTAGE_VERSION = ''
  Stop-Mcp (Start-Mcp 'cmd.exe' ('/d /c ""' + $Launcher + '""'))
  if (((Hashes "$root\independent") -join ',') -ne $initial -or (Test-Path "$env:LOCALAPPDATA\offstage\bin")) {
    throw 'launcher modified an independent PATH installation'
  }
  Write-Output 'Windows payload install, MCP, rejection, rollback, running upgrade, repair and isolation passed'
} finally {
  Remove-Item -LiteralPath $root -Recurse -Force
}
