# Miyabi - PotPlayer playback bridge installer (Windows, per-user, reversible)
# Registers the "miyabi-potplayer://" URL protocol so the web UI's
# "Play with PotPlayer" can launch the LOCAL PotPlayer and attach subtitles.
$ErrorActionPreference = 'Stop'

function Find-PotPlayer {
  foreach ($key in @(
    'HKCU:\Software\Microsoft\Windows\CurrentVersion\App Paths\PotPlayerMini64.exe',
    'HKLM:\Software\Microsoft\Windows\CurrentVersion\App Paths\PotPlayerMini64.exe',
    'HKCU:\Software\Microsoft\Windows\CurrentVersion\App Paths\PotPlayerMini.exe',
    'HKLM:\Software\Microsoft\Windows\CurrentVersion\App Paths\PotPlayerMini.exe'
  )) {
    if (Test-Path $key) {
      $p = (Get-ItemProperty -Path $key -ErrorAction SilentlyContinue).'(default)'
      if ($p) { $p = $p.Trim().Trim('"'); if (Test-Path $p) { return $p } }
    }
  }
  foreach ($p in @(
    "$env:ProgramFiles\DAUM\PotPlayer\PotPlayerMini64.exe",
    "${env:ProgramFiles(x86)}\DAUM\PotPlayer\PotPlayerMini64.exe",
    "$env:ProgramFiles\DAUM\PotPlayer\PotPlayerMini.exe",
    "${env:ProgramFiles(x86)}\DAUM\PotPlayer\PotPlayerMini.exe",
    "$env:ProgramFiles\PotPlayer\PotPlayerMini64.exe",
    "$env:LOCALAPPDATA\Programs\PotPlayer\PotPlayerMini64.exe"
  )) { if ($p -and (Test-Path $p)) { return $p } }
  return $null
}

$potplayer = Find-PotPlayer
if (-not $potplayer) {
  $potplayer = Read-Host 'PotPlayerMini64.exe not found. Enter full path (e.g. C:\Program Files\DAUM\PotPlayer\PotPlayerMini64.exe)'
  if ($potplayer) { $potplayer = $potplayer.Trim().Trim('"') }
}
if (-not $potplayer -or -not (Test-Path $potplayer)) {
  Write-Host "PotPlayer not found: $potplayer" -ForegroundColor Red
  exit 1
}

$targetDir = Join-Path $env:LOCALAPPDATA 'Miyabi'
New-Item -ItemType Directory -Force -Path $targetDir | Out-Null
$wrapperPath = Join-Path $targetDir 'potplayer-open.ps1'

$wrapper = @'
param([string]$Uri)
$Uri = $Uri.Trim()
if ($Uri -notmatch '^miyabi-potplayer://play/?\?(.+)\z') { exit }
$query = $Matches[1]
$p = @{}
foreach ($pair in $query.Split('&')) {
  $kv = $pair.Split('=', 2)
  if ($kv.Length -ne 2 -or $kv[0] -notin 'u', 's') { continue }
  $p[$kv[0]] = [Net.WebUtility]::UrlDecode($kv[1])
}
$httpUrl = '^https?://[^\s"<>\\\p{Cc}]+\z'
if ($p['u'] -notmatch $httpUrl) { exit }
$potArgs = @('"' + $p['u'] + '"')
if ($p['s'] -match $httpUrl) {
  $subExt = 'srt'
  $subText = $null
  try {
    $resp = Invoke-WebRequest -Uri $p['s'] -TimeoutSec 10 -UseBasicParsing
    if ($resp.RawContentLength -gt 0 -and $resp.RawContentLength -le 2097152 -and $resp.Content) {
      $cd = [string]$resp.Headers['Content-Disposition']
      $ext = [regex]::Match($cd, '\.(srt|vtt|ass|ssa)\b', [System.Text.RegularExpressions.RegexOptions]::IgnoreCase)
      if ($ext.Success) { $subExt = $ext.Groups[1].Value.ToLower() }
      $subText = [string]$resp.Content
    }
  } catch { }
  if ($subText) {
    Get-ChildItem -Path $env:TEMP -Filter 'miyabi-potplayer-*' -ErrorAction SilentlyContinue |
      Where-Object { -not $_.PSIsContainer -and $_.LastWriteTime -lt (Get-Date).AddDays(-1) } |
      Remove-Item -Force -ErrorAction SilentlyContinue
    $subPath = Join-Path $env:TEMP ('miyabi-potplayer-' + [guid]::NewGuid().ToString('N') + '.' + $subExt)
    try {
      [IO.File]::WriteAllText($subPath, $subText, [Text.UTF8Encoding]::new($false))
      $potArgs += '/sub="' + $subPath + '"'
    } catch { }
  }
}
Start-Process -FilePath '__POTPLAYER__' -ArgumentList $potArgs
'@
$wrapper = $wrapper.Replace('__POTPLAYER__', $potplayer.Replace("'", "''"))
Set-Content -Path $wrapperPath -Value $wrapper -Encoding UTF8

$base = 'HKCU:\Software\Classes\miyabi-potplayer'
New-Item -Path $base -Force | Out-Null
Set-ItemProperty -Path $base -Name '(default)' -Value 'URL:miyabi-potplayer'
New-ItemProperty -Path $base -Name 'URL Protocol' -Value '' -PropertyType String -Force | Out-Null
$commandKey = Join-Path $base 'shell\open\command'
New-Item -Path $commandKey -Force | Out-Null
$command = 'powershell -NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File "' + $wrapperPath + '" "%1"'
Set-ItemProperty -Path $commandKey -Name '(default)' -Value $command

Write-Host ''
Write-Host 'Miyabi PotPlayer bridge installed.' -ForegroundColor Green
Write-Host "  potplayer: $potplayer"
Write-Host "  wrapper:   $wrapperPath"
Write-Host '  scheme:    miyabi-potplayer://'
Write-Host 'Now use "Play with PotPlayer" from the movie card context menu.'
