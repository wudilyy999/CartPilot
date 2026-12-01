param(
  [Parameter(Mandatory)][string]$MySqlHome,
  [ValidateRange(0,1440)][int]$EnduranceMinutes = 0,
  [ValidateRange(5,60)][int]$IntervalSeconds = 60
)
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
$base = (Resolve-Path -LiteralPath $MySqlHome).Path
$daemon = Join-Path $base 'bin/mysqld.exe'
$client = Join-Path $base 'bin/mysql.exe'
$runId = [guid]::NewGuid().ToString('N')
$dir = Join-Path $root "eval/verification/mysql-run-$runId"
$schema = "cartpilot_acceptance_$runId"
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
Push-Location -LiteralPath $root
try {
  $common = @('--no-defaults', "--basedir=`"$base`"", "--datadir=`"$data`"", '--console')
  $bootstrap = Start-Process $daemon -ArgumentList ($common + '--initialize-insecure') -WindowStyle Hidden -PassThru -RedirectStandardError "$dir/init.log" -Wait
  if ($bootstrap.ExitCode -ne 0) { throw "初始化失败，见 $dir/init.log" }
  @(
    "ALTER USER 'root'@'localhost' IDENTIFIED BY '$rootPassword';"
    "CREATE DATABASE $schema CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;"
    "CREATE USER 'cartpilot_test'@'localhost' IDENTIFIED BY '$password';"
    "GRANT ALL PRIVILEGES ON ``$schema``.* TO 'cartpilot_test'@'localhost';"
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
  if ($EnduranceMinutes -gt 0) {
    $env:CARTPILOT_ENDURANCE_MYSQL_URL = $verificationUrl
    $env:CARTPILOT_ENDURANCE_MYSQL_PASSWORD = $password
    $env:CARTPILOT_TEST_MYSQL_URL = $null
    & ./scripts/verify/endurance.ps1 -Minutes $EnduranceMinutes -IntervalSeconds $IntervalSeconds | Tee-Object "$dir/endurance.log"
  } else {
    $env:CARTPILOT_TEST_MYSQL_URL = $verificationUrl
    $env:CARTPILOT_TEST_MYSQL_PASSWORD = $password
    & .\mvnw.cmd -B -ntp '-Dtest=PlatformTest' test | Tee-Object "$dir/platform.log"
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
  $env:CARTPILOT_ENDURANCE_MYSQL_URL = $priorEnduranceUrl
  $env:CARTPILOT_ENDURANCE_MYSQL_PASSWORD = $priorEndurancePassword
  $env:MYSQL_PWD = $priorClientPassword
  $env:CARTPILOT_TEST_MYSQL_URL = $priorUrl
  $env:CARTPILOT_TEST_MYSQL_PASSWORD = $priorPassword
  Pop-Location
}
