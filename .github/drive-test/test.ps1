# Runs the Windows drive set-up file against a real AeroVault: HTTPS, HTTP,
# falling back, replacing an old drive, and coming back after a crash or outage.
$ErrorActionPreference = 'Stop'
$n = 0
$here = $PSScriptRoot
$tmp = Join-Path $env:RUNNER_TEMP 'drive'
New-Item -ItemType Directory -Force "$tmp\data", "$tmp\backups" | Out-Null
$env:AV_DATA_DIR = "$tmp\data"; $env:AV_BACKUP_DIR = "$tmp\backups"
$env:AV_BACKUP_TIME = 'off'; $env:AV_UPDATE_CHECK = 'false'
$https = 'https://127.0.0.1:9999/dav/'; $http = 'http://127.0.0.1:8080/dav/'
$dead = 'https://127.0.0.1:9/dav/'
$api = 'http://127.0.0.1:8080/api'; $hdr = @{ 'X-AV' = '1' }

function Start-Server {
  $script:server = Start-Process $env:AEROVAULT_EXE -PassThru -RedirectStandardError "$tmp\server.log"
  Until 'server up' 30 { (Invoke-WebRequest "http://127.0.0.1:8080/healthz").StatusCode -eq 200 }
}
function Until($what, $seconds, [scriptblock]$ok) {
  $end = (Get-Date).AddSeconds($seconds); $t0 = Get-Date
  while ((Get-Date) -lt $end) {
    try { if (& $ok) { Write-Host ("ok: {0} ({1:n0}s)" -f $what, ((Get-Date) - $t0).TotalSeconds); return } } catch {}
    Start-Sleep 1
  }
  throw "timed out: $what"
}
function New-Password {
  Invoke-RestMethod "$api/me/app-passwords" -Method Post -Headers $hdr -WebSession $web -ContentType 'application/json' -Body '{"name":"drive"}'
}
function Run-Setup($pw, [string[]]$urls) {
  $script:n++
  node "$here\make.js" "$tmp\AeroVault-drive.cmd" V alice $pw @urls
  # Not through a pipe: the drive it starts would hold the pipe open for ever.
  Set-Content "$tmp\run.cmd" "@call `"$tmp\AeroVault-drive.cmd`" <nul >`"$tmp\out$n.txt`" 2>&1`r`n@exit %errorlevel%"
  $p = Start-Process cmd -ArgumentList '/c', "$tmp\run.cmd" -PassThru -WindowStyle Hidden
  $null = $p.Handle # keeps ExitCode available
  $done = $p.WaitForExit(240000)
  $fs = [IO.File]::Open("$tmp\out$n.txt", 'Open', 'Read', 'ReadWrite')
  $script:out = (New-Object IO.StreamReader $fs).ReadToEnd(); $fs.Close()
  Write-Host $out
  if (-not $done) { throw 'the set-up file did not finish' }
  $script:code = $p.ExitCode
}
function Check-Drive($name) {
  # through the drive to the server, and from the server to the drive
  Set-Content "V:\$name.txt" "hello $name" -NoNewline
  Until "$name.txt reached the server" 40 { (Invoke-RestMethod "$api/files/content?path=/$name.txt" -WebSession $web) -eq "hello $name" }
  Invoke-RestMethod "$api/files/mkdir" -Method Post -Headers $hdr -WebSession $web -ContentType 'application/json' -Body "{`"path`":`"/dir-$name`"}" | Out-Null
  Until "dir-$name shows on the drive" 60 { Test-Path "V:\dir-$name" }
}
function Must($ok, $what) { if (-not $ok) { throw "failed: $what" }; Write-Host "ok: $what" }

try {
  Start-Server
  Invoke-RestMethod "$api/setup" -Method Post -Headers $hdr -SessionVariable web -ContentType 'application/json' -Body '{"username":"alice","password":"alice-password"}' | Out-Null

  Write-Host '--- HTTPS'
  $first = New-Password
  Run-Setup $first.password $https
  Must ($code -eq 0) 'set-up over HTTPS'
  Check-Drive https

  Write-Host '--- HTTP, replacing the drive whose password was deleted'
  Invoke-RestMethod "$api/me/app-passwords/$($first.item.id)" -Method Delete -Headers $hdr -WebSession $web | Out-Null
  $pw = (New-Password).password
  Run-Setup $pw $http
  Must ($code -eq 0) 'set-up over HTTP'
  Check-Drive http
  Must (@(Get-Process rclone).Count -eq 1) 'only one drive is running'

  Write-Host '--- Automatic: HTTPS does not answer, HTTP does'
  Run-Setup $pw $dead, $http
  Must ($code -eq 0 -and $out -match "Trying $http\s+Connected") 'fell back to HTTP'
  Check-Drive auto

  Write-Host '--- rclone dies'
  Stop-Process -Name rclone -Force
  Until 'drive gone' 20 { -not (Test-Path V:\) }
  Until 'drive back' 40 { Test-Path V:\https.txt }

  Write-Host '--- AeroVault goes away; the drive starts without it, then recovers'
  Stop-Process $server -Force; $server.WaitForExit()
  Stop-Process -Name rclone -Force
  Start-Sleep 15
  Start-Server
  Until 'drive back' 90 { Test-Path V:\https.txt }
  Check-Drive again

  Write-Host '--- Nothing answers'
  Run-Setup $pw $dead
  Must ($code -eq 1 -and $out -match 'Could not connect') 'says it could not connect'
  Write-Host 'ALL PASSED'
} catch {
  Get-Content "$env:LOCALAPPDATA\AeroVault\drive.log", "$tmp\server.log" -ErrorAction Continue | Select-Object -Last 60
  Get-Content "$env:APPDATA\Microsoft\Windows\Start Menu\Programs\Startup\AeroVault drive.vbs" -ErrorAction Continue
  throw
} finally {
  Get-Process wscript, rclone -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
  if ($server -and -not $server.HasExited) { Stop-Process $server -Force }
}
