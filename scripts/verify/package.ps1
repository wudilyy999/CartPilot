param([switch]$Offline)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
$revision = git -C $root rev-parse --verify HEAD
if ($LASTEXITCODE -ne 0) { throw '无法读取当前 Git 提交' }
$short = $revision.Substring(0, 12)
$run = "$short-$([guid]::NewGuid().ToString('N').Substring(0, 8))"
$work = Join-Path $root "eval/verification/package-$run"
$zip = Join-Path $work "CartPilot-$short-source.zip"
$log = Join-Path $work 'maven.log'
New-Item -ItemType Directory -Path $work | Out-Null
& git -C $root archive --format=zip --prefix=CartPilot/ "--output=$zip" $revision
if ($LASTEXITCODE -ne 0) { throw '源码导出失败' }
Expand-Archive -LiteralPath $zip -DestinationPath $work
Push-Location -LiteralPath (Join-Path $work 'CartPilot')
try {
  $options = @('-B', '-ntp')
  if ($Offline) { $options += '-o' }
  & .\mvnw.cmd @options verify *> $log
  if ($LASTEXITCODE -ne 0) { throw "独立目录构建失败，日志见 $log" }
  $reports = @(Get-ChildItem -LiteralPath 'target/surefire-reports' -Filter 'TEST-*.xml')
  if ($reports.Count -eq 0) { throw '缺少后端验收报告' }
  $tests = 0
  foreach ($report in $reports) {
    $suite = ([xml](Get-Content -LiteralPath $report.FullName -Raw)).testsuite
    if ([int]$suite.errors + [int]$suite.failures + [int]$suite.skipped -ne 0) { throw "验收未全部通过，见 $($report.Name)" }
    $tests += [int]$suite.tests
  }
  if ($tests -lt 1) { throw '没有已执行的后端测试' }
  $output = Join-Path $root "target/distribution/$run"
  New-Item -ItemType Directory -Path $output | Out-Null
  Copy-Item -LiteralPath $zip -Destination $output
  Copy-Item -LiteralPath 'target/cartpilot-1.0.0.jar' -Destination (Join-Path $output "CartPilot-$short.jar")
  [ordered]@{ commit = $revision; offline = $Offline.IsPresent; backend_tests_passed = $tests; verified_at = [DateTimeOffset]::UtcNow.ToString('o') } |
    ConvertTo-Json | Set-Content -LiteralPath (Join-Path $output 'verification.json') -Encoding utf8
  Write-Output "通过 $tests 项后端验收，交付目录 $output"
} finally { Pop-Location }
