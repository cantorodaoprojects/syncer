# Compila los dos ejecutables en la carpeta bin\
#   syncer.exe   linea de comandos
#   syncerd.exe  segundo plano, con icono de bandeja y sin ventana de consola
$ErrorActionPreference = "Stop"
Set-Location (Split-Path -Parent $PSScriptRoot)
New-Item -ItemType Directory -Force bin | Out-Null

go build -o bin\syncer.exe .\cmd\syncer
if ($LASTEXITCODE -ne 0) { throw "fallo la compilacion de syncer" }

go build -ldflags "-H=windowsgui" -o bin\syncerd.exe .\cmd\syncerd
if ($LASTEXITCODE -ne 0) { throw "fallo la compilacion de syncerd" }

Write-Host "Listo:"
Write-Host "  bin\syncer.exe   (linea de comandos)"
Write-Host "  bin\syncerd.exe  (segundo plano, con icono de bandeja)"
