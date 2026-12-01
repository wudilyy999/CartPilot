param([Parameter(Mandatory)][string]$RunDirectory)
$ErrorActionPreference = 'Stop'
$directoryPath = (Resolve-Path -LiteralPath $RunDirectory).Path
$state = Get-Content -LiteralPath (Join-Path $directoryPath 'status.json') -Raw | ConvertFrom-Json
$rows = @(Import-Csv -LiteralPath (Join-Path $directoryPath 'rounds.csv'))
$completed = [int]$state.completed_rounds
# 每轮先写 CSV 再原子替换状态。运行中只核对此次读取状态已确认的前缀。
if ($rows.Count -lt $completed -or ($state.state -eq 'passed' -and $rows.Count -ne $completed)) {
  throw '轮次原始记录与状态文件不一致'
}
$unique = [Collections.Generic.HashSet[guid]]::new()
$warm = [Collections.Generic.List[long]]::new()
$restarts = [Collections.Generic.List[long]]::new()
$max = 0L
$previousStart = 1
$previousTime = [DateTimeOffset]$state.started_at
for ($index = 0; $index -lt $completed; $index++) {
  $row = $rows[$index]
  $round = $index + 1
  $currentStart = [int]$row.service_start
  $duration = [long]$row.elapsed_ms
  $time = [DateTimeOffset]$row.at
  if ([int]$row.round -ne $round -or $time -lt $previousTime -or $duration -lt 0 -or [int]$row.contenders -ne 4) { throw "第 $round 轮时序或请求数不符" }
  if ([int]$row.stock_before -ne [int]$row.stock_after -or [int]$row.stock_before -lt 1) { throw "第 $round 轮库存不守恒" }
  if (!$unique.Add([guid]$row.trade_no)) { throw "第 $round 轮重复使用已完成交易号" }
  $expectedRestart = $round -eq 1 -or $round % 30 -eq 0
  if ($currentStart -ne ($previousStart + [int]$expectedRestart)) { throw "第 $round 轮重启记录不符" }
  if ($expectedRestart) { $restarts.Add($duration) } else { $warm.Add($duration) }
  $max = [Math]::Max($max, $duration)
  $previousTime = $time
  $previousStart = $currentStart
}
if ($completed -gt 0 -and ($max -ne [long]$state.maximum_round_ms -or $previousStart -ne [int]$state.service_starts)) { throw '最大耗时或启动次数不一致' }
function Get-DurationSummary($Samples) {
  if ($Samples.Count -eq 0) { return $null }
  $Samples.Sort()
  [ordered]@{
    count = $Samples.Count
    p50_ms = $Samples[[int][Math]::Ceiling($Samples.Count * 0.5) - 1]
    p95_ms = $Samples[[int][Math]::Ceiling($Samples.Count * 0.95) - 1]
    max_ms = $Samples[$Samples.Count - 1]
  }
}
[ordered]@{
  run = Split-Path $directoryPath -Leaf
  state = $state.state
  started_at = $state.started_at
  updated_at = $state.updated_at
  duration_minutes = [Math]::Round((([DateTimeOffset]$state.updated_at) - ([DateTimeOffset]$state.started_at)).TotalMinutes, 2)
  completed_rounds = $completed
  stock_rounds_verified = $completed
  unique_trades = $unique.Count
  service_starts = $state.service_starts
  regular_rounds = Get-DurationSummary $warm
  restart_rounds = Get-DurationSummary $restarts
  error = $state.error
} | ConvertTo-Json -Depth 3
if ($state.state -eq 'failed') { throw '持续验收驱动报告了失败' }
