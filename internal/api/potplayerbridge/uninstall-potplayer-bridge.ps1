# Miyabi - PotPlayer playback bridge uninstaller (removes the miyabi-potplayer:// protocol)
$ErrorActionPreference = 'SilentlyContinue'

$base = 'HKCU:\Software\Classes\miyabi-potplayer'
if (Test-Path $base) { Remove-Item -Path $base -Recurse -Force }

$wrapperPath = Join-Path (Join-Path $env:LOCALAPPDATA 'Miyabi') 'potplayer-open.ps1'
if (Test-Path $wrapperPath) { Remove-Item -Path $wrapperPath -Force }

Get-ChildItem -Path $env:TEMP -Filter 'miyabi-potplayer-*' -ErrorAction SilentlyContinue |
  Where-Object { -not $_.PSIsContainer } |
  Remove-Item -Force -ErrorAction SilentlyContinue

Write-Host 'Miyabi PotPlayer bridge removed.' -ForegroundColor Green
