param([ValidateRange(1,1440)][int]$Minutes = 1200, [ValidateRange(5,60)][int]$IntervalSeconds = 60)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
Push-Location -LiteralPath $root
try {
  & .\mvnw.cmd -ntp -B verify
  if ($LASTEXITCODE -ne 0) { throw 'Java 验收构建失败' }
  $dir = Join-Path $root ('eval/verification/endurance-' + (Get-Date -Format 'yyyyMMdd-HHmmss') + '-' + [guid]::NewGuid().ToString('N').Substring(0,6))
  $classes = Join-Path $dir 'classes/cartpilot'
  $lib = Join-Path $dir 'lib'
  New-Item -ItemType Directory -Path $classes, $lib | Out-Null
  $jar = Join-Path $dir 'app.jar'
  Copy-Item -LiteralPath 'target/cartpilot-1.0.0.jar' -Destination $jar
  Copy-Item -LiteralPath 'target/test-classes/cartpilot/Endurance.class','target/classes/cartpilot/Doc.class','target/classes/cartpilot/Doc$1.class','target/classes/cartpilot/Fault.class' -Destination $classes
  Add-Type -AssemblyName System.IO.Compression.FileSystem
  $zip = [IO.Compression.ZipFile]::OpenRead($jar)
  try {
    foreach ($entry in $zip.Entries) {
      if ($entry.FullName -match '^BOOT-INF/lib/jackson-(annotations|core|databind)-[0-9][^/]*\.jar$') {
        [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, (Join-Path $lib $entry.Name))
      }
    }
  } finally { $zip.Dispose() }
  $java = if ($env:JAVA_HOME) { Join-Path $env:JAVA_HOME 'bin/java.exe' } else { (Get-Command java).Source }
  Write-Output "持续验收目录 $dir"
  & $java -Xmx96m -cp "$dir/classes;$lib/*" cartpilot.Endurance $dir $Minutes $IntervalSeconds
  if ($LASTEXITCODE -ne 0) { throw "持续验收失败，见 $dir/status.json" }
} finally { Pop-Location }
