# BuscaLogo Agent — build MSI (Windows)
#
# Prerequisites:
#   - WiX Toolset v4 or v5:  winget install WiXToolset.WiX
#   - Staging folder: run `make msi-stage` (Linux or Windows) first,
#     or this script will expect ..\..\dist\msi-stage
#
# Usage (from repo root on Windows PowerShell):
#   .\packaging\windows\build.ps1
#   .\packaging\windows\build.ps1 -Version 0.1.14
#   .\packaging\windows\build.ps1 -Ui neutralino   (a janela antiga, depois de `make msi-stage UI=neutralino`)

param(
    [string]$Version = "",
    [string]$StageDir = "",
    [string]$OutDir = "",
    [ValidateSet("rust", "neutralino")]
    [string]$Ui = "rust"
)

$ErrorActionPreference = "Stop"
$Root = Resolve-Path (Join-Path $PSScriptRoot "..\..")
if (-not $Version) {
    $verFile = Join-Path $Root "VERSION"
    if (Test-Path $verFile) {
        $Version = (Get-Content $verFile -Raw).Trim()
    } else {
        $Version = "0.1.0"
    }
}
# WiX requires up to 4 numeric parts
if ($Version -notmatch '^\d+\.\d+\.\d+') {
    throw "VERSION must look like x.y.z (got '$Version')"
}

# A janela antiga sai em pasta e arquivo com "-neutralino", sem trocar os de sempre.
$Suffix = if ($Ui -eq "rust") { "" } else { "-$Ui" }
if (-not $StageDir) { $StageDir = Join-Path $Root "dist\msi-stage$Suffix" }
if (-not $OutDir) { $OutDir = Join-Path $Root "dist" }

$Required = @(
    "buscalogo-agentd.exe",
    "buscalogo-agent.exe",
    "resources.neu",
    "trayIcon.png",
    "wintun.dll"
)
if ($Ui -eq "rust") { $Required = $Required | Where-Object { $_ -ne "resources.neu" } }
foreach ($f in $Required) {
    $p = Join-Path $StageDir $f
    if (-not (Test-Path $p)) {
        throw "Missing staging file: $p`nRun: make msi-stage UI=$Ui"
    }
}

# O MSI não troca a janela por uma sem versão ou de versão menor, e ainda apaga a antiga:
# a pessoa ficaria sem janela depois de atualizar.
if ($Ui -eq "rust") {
    $exe = Join-Path $StageDir "buscalogo-agent.exe"
    $info = (Get-Item $exe).VersionInfo
    $have = [version]::new($info.FileMajorPart, $info.FileMinorPart, $info.FileBuildPart, $info.FilePrivatePart)
    $want = [version]((($Version -replace '[^0-9.].*$', '') + ".0.0").Split(".")[0..3] -join ".")
    if ($have -lt $want) {
        throw "A janela tem FileVersion $have e precisa de $want ou maior: sem isso, atualizar apagaria a janela. Rode de novo: make msi-stage"
    }
} else {
    Write-Warning "Este MSI não serve para voltar da janela em Rust para a Neutralino: ela tem a versão 0.1.0.0, e o Windows ficaria sem janela nenhuma."
}

# Copy stage next to wxs so Source paths msi-stage\... resolve
$PackDir = $PSScriptRoot
$LocalStage = Join-Path $PackDir "msi-stage"
if (Test-Path $LocalStage) { Remove-Item -Recurse -Force $LocalStage }
New-Item -ItemType Directory -Path $LocalStage | Out-Null
Copy-Item (Join-Path $StageDir "*") $LocalStage -Force

$wix = Get-Command wix -ErrorAction SilentlyContinue
if (-not $wix) {
    throw "WiX CLI 'wix' not found. Install WiX Toolset v4+: winget install WiXToolset.WiX"
}

$OutMsi = Join-Path $OutDir "BuscaLogoAgent-$Version-amd64$Suffix.msi"
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

Push-Location $PackDir
try {
    & wix build `
        .\BuscaLogo.wxs `
        -d Version=$Version `
        -d Ui=$Ui `
        -o $OutMsi
    if ($LASTEXITCODE -ne 0) { throw "wix build failed ($LASTEXITCODE)" }
} finally {
    Pop-Location
}

Write-Host ">> MSI: $OutMsi"
Write-Host ">> Install as Admin. Service: BuscaLogoAgent. Data: %ProgramData%\BuscaLogo"
Write-Host ">> Optional: signtool sign /fd SHA256 /a `"$OutMsi`""
