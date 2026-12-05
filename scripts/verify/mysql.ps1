param(
  [Parameter(Mandatory)][string]$MySqlHome,
  [ValidateRange(0,1440)][int]$EnduranceMinutes = 0,
  [ValidateRange(5,60)][int]$IntervalSeconds = 60,
  [switch]$Capacity,
  [ValidateRange(2,1000)][int[]]$Concurrency = @(500,1000),
  [ValidateRange(1,600)][int]$DurationSeconds = 60,
  [ValidateRange(1,120)][int]$RequestTimeoutSeconds = 3,
  [string]$Scenarios = 'all',
  [switch]$SkipBuild
)
$ErrorActionPreference = 'Stop'
if ($Capacity -and $EnduranceMinutes -gt 0) { throw 'Capacity 与 EnduranceMinutes 不能同时选择' }
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
$base = (Resolve-Path -LiteralPath $MySqlHome).Path
$daemon = Join-Path $base 'bin/mysqld.exe'
$client = Join-Path $base 'bin/mysql.exe'
$runId = [guid]::NewGuid().ToString('N')
$dir = Join-Path $root "eval/verification/mysql-run-$runId"
$schema = "cartpilot_acceptance_$runId"
$migrationSchema = "${schema}_migration"
$data = Join-Path $dir 'data'
New-Item -ItemType Directory -Path $data | Out-Null
$listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
$listener.Start()
$port = $listener.LocalEndpoint.Port
$listener.Stop()
$rootPassword = [guid]::NewGuid().ToString('N')
$password = [guid]::NewGuid().ToString('N')
$init = Join-Path ([IO.Path]::GetTempPath()) "cartpilot-init-$runId.sql"
$server = $null
$priorUrl = $env:CARTPILOT_TEST_MYSQL_URL
$priorPassword = $env:CARTPILOT_TEST_MYSQL_PASSWORD
$priorClientPassword = $env:MYSQL_PWD
$priorEnduranceUrl = $env:CARTPILOT_ENDURANCE_MYSQL_URL
$priorEndurancePassword = $env:CARTPILOT_ENDURANCE_MYSQL_PASSWORD
$priorCapacityUrl = $env:CARTPILOT_CAPACITY_MYSQL_URL
$priorCapacityPassword = $env:CARTPILOT_CAPACITY_MYSQL_PASSWORD
$priorMigrationUrl = $env:CARTPILOT_MIGRATION_MYSQL_URL
Push-Location -LiteralPath $root
try {
  $common = @('--no-defaults', "--basedir=`"$base`"", "--datadir=`"$data`"", '--console')
  $bootstrap = Start-Process $daemon -ArgumentList ($common + '--initialize-insecure') -WindowStyle Hidden -PassThru -RedirectStandardError "$dir/init.log" -Wait
  if ($bootstrap.ExitCode -ne 0) { throw "初始化失败，见 $dir/init.log" }
  @(
    "ALTER USER 'root'@'localhost' IDENTIFIED BY '$rootPassword';"
    "CREATE DATABASE $schema CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;"
    "CREATE DATABASE $migrationSchema CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;"
    "CREATE USER 'cartpilot_test'@'localhost' IDENTIFIED BY '$password';"
    "GRANT ALL PRIVILEGES ON ``$schema``.* TO 'cartpilot_test'@'localhost';"
    "GRANT ALL PRIVILEGES ON ``$migrationSchema``.* TO 'cartpilot_test'@'localhost';"
  ) | Set-Content -Encoding Ascii -LiteralPath $init
  $server = Start-Process $daemon -ArgumentList ($common + @("--port=$port", '--bind-address=127.0.0.1', '--mysqlx=OFF', "--init-file=`"$init`"")) -WindowStyle Hidden -PassThru -RedirectStandardError "$dir/server.log"
  $argsClient = @('--no-defaults', '--protocol=TCP', '--host=127.0.0.1', "--port=$port", '--connect-timeout=2', '--batch')
  $env:MYSQL_PWD = $password
  $ready = $false
  $deadline = (Get-Date).AddMinutes(1)
  while ((Get-Date) -lt $deadline -and !$server.HasExited) {
    $socket = [Net.Sockets.TcpClient]::new()
    try { $socket.Connect('127.0.0.1', $port); $ready = $true } catch [Net.Sockets.SocketException] {} finally { $socket.Dispose() }
    if ($ready) { break }
    Start-Sleep -Milliseconds 300
  }
  if (!$ready) { throw "实例未启动，见 $dir/server.log" }
  & $client @argsClient --user=cartpilot_test "--database=$schema" '--execute=SELECT VERSION(), DATABASE();' | Tee-Object "$dir/database.log"
  if ($LASTEXITCODE -ne 0) { throw '测试用户无法连接专用库' }
  Remove-Item -LiteralPath $init
  $env:MYSQL_PWD = $null
  $verificationUrl = "jdbc:mysql://127.0.0.1:$port/$schema"
  if ($Capacity) {
    $env:CARTPILOT_CAPACITY_MYSQL_URL = $verificationUrl
    $env:CARTPILOT_CAPACITY_MYSQL_PASSWORD = $password
    $env:CARTPILOT_TEST_MYSQL_URL = $null
    & ./scripts/verify/capacity.ps1 -Concurrency $Concurrency -DurationSeconds $DurationSeconds -RequestTimeoutSeconds $RequestTimeoutSeconds -Scenarios $Scenarios -SkipBuild:$SkipBuild -RunDirectory (Join-Path $dir 'capacity') | Tee-Object "$dir/capacity.log"
  } elseif ($EnduranceMinutes -gt 0) {
    $env:CARTPILOT_ENDURANCE_MYSQL_URL = $verificationUrl
    $env:CARTPILOT_ENDURANCE_MYSQL_PASSWORD = $password
    $env:CARTPILOT_TEST_MYSQL_URL = $null
    & ./scripts/verify/endurance.ps1 -Minutes $EnduranceMinutes -IntervalSeconds $IntervalSeconds | Tee-Object "$dir/endurance.log"
  } else {
    $env:CARTPILOT_TEST_MYSQL_URL = $verificationUrl
    $env:CARTPILOT_TEST_MYSQL_PASSWORD = $password
    $env:CARTPILOT_MIGRATION_MYSQL_URL = "jdbc:mysql://127.0.0.1:$port/$migrationSchema"
    & .\mvnw.cmd -B -ntp '-Dtest=PlatformTest,LogisticsEventsTest,StockLedgerTest' test | Tee-Object "$dir/platform.log"
    if ($LASTEXITCODE -ne 0) { throw "MySQL 业务验收失败，见 $dir/platform.log" }
  }
} finally {
  if (Test-Path -LiteralPath $init) { Remove-Item -LiteralPath $init }
  if ($server -and !$server.HasExited) {
    try {
      $env:MYSQL_PWD = $rootPassword
      & $client --no-defaults --protocol=TCP --host=127.0.0.1 "--port=$port" --connect-timeout=2 --user=root '--execute=SHUTDOWN' | Out-Null
    } finally { if (!$server.WaitForExit(10000)) { $server.Kill(); $server.WaitForExit() } }
  }
  $env:CARTPILOT_MIGRATION_MYSQL_URL = $priorMigrationUrl
  $env:CARTPILOT_CAPACITY_MYSQL_URL = $priorCapacityUrl
  $env:CARTPILOT_CAPACITY_MYSQL_PASSWORD = $priorCapacityPassword
  $env:CARTPILOT_ENDURANCE_MYSQL_URL = $priorEnduranceUrl
  $env:CARTPILOT_ENDURANCE_MYSQL_PASSWORD = $priorEndurancePassword
  $env:MYSQL_PWD = $priorClientPassword
  $env:CARTPILOT_TEST_MYSQL_URL = $priorUrl
  $env:CARTPILOT_TEST_MYSQL_PASSWORD = $priorPassword
  Pop-Location
}
