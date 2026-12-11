# Compila los dos ejecutables en la carpeta bin\
#   syncer.exe   línea de comandos
#   syncerd.exe  segundo plano, sin ventana de consola
$ErrorActionPreference = "Stop"
Set-Location (Split-Path -Parent $PSScriptRoot)
New-Item -ItemType Directory -Force bin | Out-Null

go build -o bin\syncer.exe .\cmd\syncer
if ($LASTEXITCODE -ne 0) { throw "falló la compilación de syncer" }

go build -ldflags "-H=windowsgui" -o bin\syncerd.exe .\cmd\syncerd
if ($LASTEXITCODE -ne 0) { throw "falló la compilación de syncerd" }

Write-Host "Listo:"
Write-Host "  bin\syncer.exe   (línea de comandos)"
Write-Host "  bin\syncerd.exe  (segundo plano, sin ventana)"
