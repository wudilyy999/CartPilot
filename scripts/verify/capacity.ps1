param(
  [ValidateRange(2,1000)][int[]]$Concurrency = @(500,1000),
  [ValidateRange(1,600)][int]$DurationSeconds = 60,
  [ValidateRange(1,120)][int]$RequestTimeoutSeconds = 3,
  [string]$Scenarios = 'all',
  [switch]$SkipBuild,
  [string]$RunDirectory
)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
Push-Location -LiteralPath $root
try {
  $revision = (& git rev-parse HEAD).Trim()
  $dirty = [bool](& git status --porcelain)
  if (!$SkipBuild) {
    if ($IsWindows -or $env:OS -eq 'Windows_NT') { & .\mvnw.cmd -ntp -B verify }
    else { & sh ./mvnw -ntp -B verify }
    if ($LASTEXITCODE -ne 0) { throw 'Java 回归构建失败' }
  }
  if (!$RunDirectory) { $RunDirectory = Join-Path $root ('eval/verification/capacity-' + (Get-Date -Format 'yyyyMMdd-HHmmss') + '-' + [guid]::NewGuid().ToString('N').Substring(0,6)) }
  if (Test-Path -LiteralPath $RunDirectory) { throw '压测输出目录必须为新目录' }
  $dir = [IO.Path]::GetFullPath($RunDirectory)
  $classes = Join-Path $dir 'classes'
  $lib = Join-Path $dir 'lib'
  New-Item -ItemType Directory -Path $classes,$lib | Out-Null
  Copy-Item -LiteralPath 'target/cartpilot-1.0.0.jar' -Destination (Join-Path $dir 'app.jar')
  Add-Type -AssemblyName System.IO.Compression.FileSystem
  $zip = [IO.Compression.ZipFile]::OpenRead((Join-Path $dir 'app.jar'))
  try {
    foreach ($entry in $zip.Entries) {
      if ($entry.FullName -match '^BOOT-INF/lib/[^/]+\.jar$') { [IO.Compression.ZipFileExtensions]::ExtractToFile($entry,(Join-Path $lib $entry.Name)) }
      elseif ($entry.FullName.StartsWith('BOOT-INF/classes/') -and !$entry.FullName.EndsWith('/')) {
        $target = Join-Path $classes $entry.FullName.Substring(17)
        New-Item -ItemType Directory -Path (Split-Path $target) -Force | Out-Null
        [IO.Compression.ZipFileExtensions]::ExtractToFile($entry,$target)
      }
    }
  } finally { $zip.Dispose() }
  Get-ChildItem -LiteralPath 'target/test-classes/cartpilot' -Filter 'Capacity*.class' | Where-Object { $_.Name -notmatch 'Test' } | Copy-Item -Destination (Join-Path $classes 'cartpilot')
  $java = if ($env:JAVA_HOME) { Join-Path $env:JAVA_HOME $(if ($env:OS -eq 'Windows_NT') {'bin/java.exe'} else {'bin/java'}) } else { (Get-Command java).Source }
  $priorRevision,$priorDirty = $env:CARTPILOT_LOAD_REVISION,$env:CARTPILOT_LOAD_DIRTY
  try {
    $env:CARTPILOT_LOAD_REVISION = $revision
    $env:CARTPILOT_LOAD_DIRTY = $dirty.ToString()
    Write-Output "容量验收目录 $dir"
    & $java -Xmx768m -cp "$classes$([IO.Path]::PathSeparator)$lib/*" cartpilot.Capacity $dir ($Concurrency -join ',') $DurationSeconds $Scenarios $RequestTimeoutSeconds
    $exit = $LASTEXITCODE
    if ($exit -ne 0) {
      [ordered]@{ state = 'failed'; driver_exit_code = $exit; recorded_at = [DateTimeOffset]::UtcNow.ToString('o'); driver_status_file = 'status.json'; original_status_preserved = $true } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $dir 'execution-status.json') -Encoding ascii
      throw "容量验收失败，见 $dir/status.json 和 execution-status.json"
    }
    [ordered]@{ state = 'passed'; driver_exit_code = $exit; recorded_at = [DateTimeOffset]::UtcNow.ToString('o') } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $dir 'execution-status.json') -Encoding ascii
  } finally { $env:CARTPILOT_LOAD_REVISION,$env:CARTPILOT_LOAD_DIRTY = $priorRevision,$priorDirty }
  $status = Get-Content -LiteralPath (Join-Path $dir 'status.json') -Raw | ConvertFrom-Json
  if ($status.state -ne 'passed') { throw '压测驱动没有写入通过终态' }
  & ./scripts/verify/capacity-report.ps1 -RunDirectory $dir
} finally { Pop-Location }
