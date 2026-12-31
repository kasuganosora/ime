#!/usr/bin/env pwsh
# Build the Sora Japanese data pack natively on Windows from the pinned public
# azooKey snapshot plus Sora's open Japanese supplement dictionary.
param(
    [string]$Out = "",
    [switch]$VerifyRebuild,
    [switch]$QualityGate,
    [string]$QualityReport = "",
    [string[]]$Supplement = @(),
    [switch]$NoSupplement
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

if ($QualityReport -and -not $QualityGate) {
    throw "-QualityReport requires -QualityGate"
}

$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$DistDir = if ($env:DIST_DIR) { $env:DIST_DIR } else { Join-Path $Root "dist" }
if (-not $Out) {
    $Out = Join-Path $DistDir "sora-ja-pack"
}

$Commit = "4d418525b090cf49c219819d05a7e3cc2a4346eb"
$ArchiveSha256 = "9a4f66c3f4b6a80d59471eb7890209faf49a6c856e7a72c1a6f9b862266aa026"
$SourceUrl = if ($env:SORA_JA_SOURCE_URL) {
    $env:SORA_JA_SOURCE_URL
} else {
    "https://codeload.github.com/azooKey/azooKey_dictionary_storage/tar.gz/$Commit"
}

$Work = Join-Path ([System.IO.Path]::GetTempPath()) ("sora-ja-pack-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $Work | Out-Null

try {
    if ($env:SORA_JA_SOURCE_ARCHIVE) {
        $archive = (Resolve-Path $env:SORA_JA_SOURCE_ARCHIVE).Path
    } else {
        $archive = Join-Path $Work "azooKey_dictionary_storage-$Commit.tar.gz"
        Write-Host "Downloading pinned azooKey snapshot..."
        Invoke-WebRequest -Uri $SourceUrl -OutFile $archive -UseBasicParsing
    }

    $actualSha = (Get-FileHash -Path $archive -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actualSha -ne $ArchiveSha256) {
        throw "source archive SHA-256 mismatch: got $actualSha, want $ArchiveSha256"
    }

    & tar.exe -xzf $archive -C $Work
    if ($LASTEXITCODE -ne 0) { throw "tar.exe extraction failed" }

    $sourceDir = Join-Path $Work "azooKey_dictionary_storage-$Commit"
    $srcLicense = Join-Path $sourceDir "LICENSE"
    if (-not (Test-Path $srcLicense)) {
        throw "pinned source archive has no root LICENSE"
    }

    $compilerExe = Join-Path $Work "ja-dict-compile.exe"
    Push-Location $Root
    try {
        $prevCgo = $env:CGO_ENABLED
        try {
            $env:CGO_ENABLED = "0"
            & go build -trimpath -o $compilerExe ./cmd/ja-dict-compile
            if ($LASTEXITCODE -ne 0) { throw "go build cmd/ja-dict-compile failed" }
        } finally {
            if ($null -eq $prevCgo) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $prevCgo }
        }
    } finally {
        Pop-Location
    }

    $compileArgs = @("-source", "azookey", "-input", $sourceDir)
    $defaultSupp = Join-Path $Root "dicts\ja_supplement.tsv"
    if (-not $NoSupplement -and (Test-Path $defaultSupp)) {
        $compileArgs += @("-supplement", $defaultSupp)
    }
    foreach ($s in $Supplement) {
        if ($s) {
            $compileArgs += @("-supplement", (Resolve-Path $s).Path)
        }
    }

    $packDir = Join-Path $Work "pack"
    & $compilerExe @compileArgs -out $packDir
    if ($LASTEXITCODE -ne 0) { throw "ja-dict-compile failed" }

    $requiredFiles = @("manifest.json", "system.jadict", "conn.bin", "LICENSE.azookey.txt")
    foreach ($f in $requiredFiles) {
        $fp = Join-Path $packDir $f
        if (-not (Test-Path $fp) -or (Get-Item $fp).Length -le 0) {
            throw "compiled pack is missing $f"
        }
    }
    if ((Get-FileHash $srcLicense -Algorithm SHA256).Hash -ne (Get-FileHash (Join-Path $packDir "LICENSE.azookey.txt") -Algorithm SHA256).Hash) {
        throw "compiled pack license does not match pinned source LICENSE"
    }
    if (-not (Select-String -Path (Join-Path $packDir "manifest.json") -SimpleMatch '"license": "Apache-2.0"' -Quiet)) {
        throw "compiled pack manifest does not declare Apache-2.0 source license"
    }

    if ($VerifyRebuild) {
        $rebuildDir = Join-Path $Work "pack-rebuild"
        & $compilerExe @compileArgs -out $rebuildDir
        if ($LASTEXITCODE -ne 0) { throw "second ja-dict-compile failed" }
        foreach ($f in $requiredFiles) {
            $h1 = (Get-FileHash (Join-Path $packDir $f) -Algorithm SHA256).Hash
            $h2 = (Get-FileHash (Join-Path $rebuildDir $f) -Algorithm SHA256).Hash
            if ($h1 -ne $h2) {
                throw "second compilation produced different bytes for $f ($h1 != $h2)"
            }
        }
    }

    if ($QualityGate) {
        $qualityExe = Join-Path $Work "sora-ja-quality.exe"
        Push-Location $Root
        try {
            $prevCgo = $env:CGO_ENABLED
            try {
                $env:CGO_ENABLED = "0"
                & go build -trimpath -o $qualityExe ./cmd/sora-ja-quality
                if ($LASTEXITCODE -ne 0) { throw "go build cmd/sora-ja-quality failed" }
            } finally {
                if ($null -eq $prevCgo) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $prevCgo }
            }
        } finally {
            Pop-Location
        }
        $reportOut = Join-Path $Work "quality-report.json"
        & $qualityExe -data $packDir -gate -json | Set-Content -Path $reportOut -Encoding UTF8
        if ($LASTEXITCODE -ne 0) {
            throw "frozen holdout quality gate failed"
        }
        if ($QualityReport) {
            $rpParent = Split-Path -Parent $QualityReport
            if ($rpParent) { New-Item -ItemType Directory -Force -Path $rpParent | Out-Null }
            Copy-Item -Force $reportOut $QualityReport
        }
    }

    New-Item -ItemType Directory -Force -Path $Out | Out-Null
    foreach ($f in $requiredFiles) {
        Copy-Item -Force (Join-Path $packDir $f) (Join-Path $Out $f)
    }

    Write-Host "Built Japanese pack in $Out"
    foreach ($f in $requiredFiles) {
        $h = (Get-FileHash (Join-Path $Out $f) -Algorithm SHA256).Hash.ToLowerInvariant()
        Write-Host "$f sha256 $h"
    }
} finally {
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $Work
}
