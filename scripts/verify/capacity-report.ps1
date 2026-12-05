param([Parameter(Mandatory)][string]$RunDirectory)
$ErrorActionPreference = 'Stop'
$dir = (Resolve-Path -LiteralPath $RunDirectory).Path
$classes = Join-Path $dir 'classes'
$lib = Join-Path $dir 'lib'
$java = if ($env:JAVA_HOME) { Join-Path $env:JAVA_HOME $(if ($env:OS -eq 'Windows_NT') {'bin/java.exe'} else {'bin/java'}) } else { (Get-Command java).Source }
& $java -Xmx256m -cp "$classes$([IO.Path]::PathSeparator)$lib/*" cartpilot.CapacityReport $dir
if ($LASTEXITCODE -ne 0) { throw '原始容量报告独立复核失败' }
