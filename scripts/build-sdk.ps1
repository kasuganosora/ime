#!/usr/bin/env pwsh
# Build a self-contained prebuilt libimecore Windows dynamic library + Chinese/Japanese
# dictionaries SDK archive (.zip).
param(
    [string]$JaPackDir = "",
    [switch]$NoJapanese
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest

$Root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$DistDir = if ($env:DIST_DIR) { $env:DIST_DIR } else { Join-Path $Root "dist" }
$IncludeJa = (-not $NoJapanese) -and ($env:SORA_WITH_JA -ne "0")
if (-not $JaPackDir -and $env:SORA_JA_PACK_DIR) {
    $JaPackDir = $env:SORA_JA_PACK_DIR
}

if (-not (Get-Command dlltool -ErrorAction SilentlyContinue)) {
    foreach ($candidate in @("C:\mingw64\bin", "C:\msys64\mingw64\bin", "C:\msys64\ucrt64\bin")) {
        if (Test-Path (Join-Path $candidate "dlltool.exe")) {
            $env:PATH = "$candidate;$env:PATH"
            break
        }
    }
}

function Resolve-PackageVersion {
    if ($env:VERSION) {
        return ($env:VERSION -replace '^v', '')
    }
    $gitDir = Join-Path $Root ".git"
    if ((Get-Command git -ErrorAction SilentlyContinue) -and (Test-Path $gitDir)) {
        try {
            $tag = (& git -C $Root describe --tags --exact-match 2>$null)
            if ($LASTEXITCODE -eq 0 -and $tag -match '^v?[0-9]+\.[0-9]+\.[0-9]+') {
                return ($tag.Trim() -replace '^v', '')
            }
        } catch {}
    }
    foreach ($line in Get-Content (Join-Path $Root "Makefile")) {
        if ($line -match '^VERSION\s*(?:\?=|:=)\s*(\S+)') {
            return $Matches[1].Trim()
        }
    }
    throw "Failed to determine package version from env, git tag, or Makefile"
}

$RawVersion = Resolve-PackageVersion
$GoArch = (& go env GOARCH).Trim()
if ($LASTEXITCODE -ne 0 -or -not $GoArch) {
    throw "go env GOARCH failed"
}

$PkgName = "libimecore-$RawVersion-windows-$GoArch"
$WorkDir = Join-Path ([System.IO.Path]::GetTempPath()) ("imecore-sdk-" + [System.Guid]::NewGuid().ToString("N"))
$Stage = Join-Path $WorkDir $PkgName

try {
    foreach ($sub in @("bin", "lib", "include", "dicts", "cmake")) {
        New-Item -ItemType Directory -Force -Path (Join-Path $Stage $sub) | Out-Null
    }
    New-Item -ItemType Directory -Force -Path $DistDir | Out-Null

    Push-Location $Root
    try {
        $dllPath = Join-Path $Stage "bin\libimecore.dll"
        $cliPath = Join-Path $Stage "bin\imecore-cli.exe"
        $goLdFlags = "-s -w -X github.com/kasuganosora/ime/core.Version=$RawVersion"

        $prevCgo = $env:CGO_ENABLED
        $prevCgoLd = $env:CGO_LDFLAGS
        try {
            $env:CGO_ENABLED = "1"
            $env:CGO_LDFLAGS = "-static-libgcc"
            & go build -trimpath -ldflags $goLdFlags -buildmode=c-shared -o $dllPath ./capi
            if ($LASTEXITCODE -ne 0) { throw "go build libimecore.dll failed" }
            Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path $Stage "bin\libimecore.h")

            $env:CGO_ENABLED = "0"
            Remove-Item Env:CGO_LDFLAGS -ErrorAction SilentlyContinue
            & go build -trimpath -ldflags $goLdFlags -o $cliPath ./cmd/imecore-cli
            if ($LASTEXITCODE -ne 0) { throw "go build imecore-cli.exe failed" }
        } finally {
            if ($null -eq $prevCgo) { Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue } else { $env:CGO_ENABLED = $prevCgo }
            if ($null -eq $prevCgoLd) { Remove-Item Env:CGO_LDFLAGS -ErrorAction SilentlyContinue } else { $env:CGO_LDFLAGS = $prevCgoLd }
        }

        # Guard against accidentally leaking MinGW runtime DLL dependencies (libwinpthread / libgcc).
        if (Get-Command objdump -ErrorAction SilentlyContinue) {
            $imports = (& objdump -p $dllPath | Select-String "DLL Name:") | ForEach-Object { $_.Line.Trim() }
            foreach ($imp in $imports) {
                if ($imp -match 'libgcc|libwinpthread|libstdc\+\+') {
                    throw "libimecore.dll has non-system MinGW runtime dependency: $imp"
                }
            }
        }

        # Generate clean module-definition file (.def) from public IMECORE_API declarations in include/imecore.h.
        $hdrText = Get-Content -Raw (Join-Path $Root "include\imecore.h")
        $exports = [System.Collections.Generic.SortedSet[string]]::new()
        foreach ($m in [regex]::Matches($hdrText, 'IMECORE_API\s+[^;()]+?\b(ime_[a-z0-9_]+)\s*\(')) {
            [void]$exports.Add($m.Groups[1].Value)
        }
        if ($exports.Count -lt 25) {
            throw "Parsed unexpectedly few IMECORE_API exports ($($exports.Count)) from include/imecore.h"
        }

        $defPath = Join-Path $Stage "lib\libimecore.def"
        $defLines = @("LIBRARY libimecore.dll", "EXPORTS") + ($exports | ForEach-Object { "    $_" })
        [System.IO.File]::WriteAllLines($defPath, $defLines, [System.Text.UTF8Encoding]::new($false))

        # Build MinGW import library (libimecore.dll.a) and MSVC COFF import library (imecore.lib).
        $mingwImplib = Join-Path $Stage "lib\libimecore.dll.a"
        $msvcImplib = Join-Path $Stage "lib\imecore.lib"

        $dlltoolCmd = Get-Command dlltool -ErrorAction SilentlyContinue
        if (-not $dlltoolCmd) {
            throw "dlltool not found in PATH (required to generate libimecore.dll.a)"
        }
        & $dlltoolCmd.Source -d $defPath -D "libimecore.dll" -l $mingwImplib
        if ($LASTEXITCODE -ne 0) { throw "dlltool failed generating libimecore.dll.a" }

        $libExe = $null
        $cmdLib = Get-Command "lib.exe" -ErrorAction SilentlyContinue
        if ($cmdLib) {
            $libExe = $cmdLib.Source
        } else {
            $vswhere = "${env:ProgramFiles(x86)}\Microsoft Visual Studio\Installer\vswhere.exe"
            if (Test-Path $vswhere) {
                $vsInstall = (& $vswhere -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath 2>$null | Select-Object -First 1)
                if ($vsInstall) {
                    $vcHostArch = if ($GoArch -eq "arm64") { "arm64" } else { "x64" }
                    $foundLib = Get-ChildItem -Path (Join-Path $vsInstall "VC\Tools\MSVC") -Recurse -Filter "lib.exe" -ErrorAction SilentlyContinue |
                        Where-Object { $_.FullName -match "\\Hostx64\\$vcHostArch\\lib\.exe$" } |
                        Select-Object -Last 1
                    if ($foundLib) { $libExe = $foundLib.FullName }
                }
            }
        }

        if ($libExe) {
            $machine = switch ($GoArch) {
                "amd64" { "X64" }
                "arm64" { "ARM64" }
                "386"   { "X86" }
                default { "X64" }
            }
            & $libExe /nologo "/def:$defPath" "/machine:$machine" "/out:$msvcImplib" | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "MSVC lib.exe failed generating imecore.lib" }
            Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path $Stage "lib\imecore.exp")
        } elseif (Get-Command "llvm-dlltool" -ErrorAction SilentlyContinue) {
            $llvmMach = if ($GoArch -eq "arm64") { "arm64" } else { "i386:x86-64" }
            & llvm-dlltool -m $llvmMach -d $defPath -D "libimecore.dll" -l $msvcImplib
            if ($LASTEXITCODE -ne 0) { throw "llvm-dlltool failed generating imecore.lib" }
        } else {
            & $dlltoolCmd.Source -d $defPath -D "libimecore.dll" -l $msvcImplib
            if ($LASTEXITCODE -ne 0) { throw "dlltool fallback failed generating imecore.lib" }
        }

        Copy-Item (Join-Path $Root "include\imecore.h") (Join-Path $Stage "include\imecore.h")
        Copy-Item (Join-Path $Root "wrappers\cpp\imecore_wrapper.hpp") (Join-Path $Stage "include\imecore_wrapper.hpp")
        Copy-Item (Join-Path $Root "packaging\sdk\imecoreConfig.cmake") (Join-Path $Stage "cmake\imecoreConfig.cmake")
        Copy-Item (Join-Path $Root "packaging\sdk\README.md") (Join-Path $Stage "README.md")

        $dictBins = @(
            "imecore_dict.bin",
            "imecore_bigram.bin",
            "imecore_assoc.bin",
            "imecore_assoc_rank.bin",
            "imecore_radical.bin",
            "imecore_rerank.bin"
        )
        foreach ($bin in $dictBins) {
            $srcBin = Join-Path $Root "dicts\$bin"
            if (-not (Test-Path $srcBin)) {
                throw "Missing required dictionary file: $srcBin"
            }
            Copy-Item $srcBin (Join-Path $Stage "dicts\$bin")
        }
        $sumsFile = Join-Path $Root "dicts\SHA256SUMS"
        if (Test-Path $sumsFile) {
            Copy-Item $sumsFile (Join-Path $Stage "dicts\SHA256SUMS")
        }
        $licenseFile = Join-Path $Root "LICENSE"
        if (Test-Path $licenseFile) {
            Copy-Item $licenseFile (Join-Path $Stage "LICENSE")
        }
        $noticesFile = Join-Path $Root "dicts\THIRD_PARTY_NOTICES.md"
        if (Test-Path $noticesFile) {
            Copy-Item $noticesFile (Join-Path $Stage "dicts\THIRD_PARTY_NOTICES.md")
        }

        if ($IncludeJa) {
            $resolvedJa = $JaPackDir
            if (-not $resolvedJa) {
                $defaultDistJa = Join-Path $DistDir "sora-ja-pack"
                if ((Test-Path (Join-Path $defaultDistJa "manifest.json")) -and
                    (Test-Path (Join-Path $defaultDistJa "system.jadict")) -and
                    (Test-Path (Join-Path $defaultDistJa "conn.bin"))) {
                    $resolvedJa = $defaultDistJa
                } else {
                    $resolvedJa = Join-Path $WorkDir "ja-pack"
                    & (Join-Path $PSScriptRoot "build-ja-pack.ps1") -Out $resolvedJa
                }
            }
            $jaStage = Join-Path $Stage "dicts\ja"
            New-Item -ItemType Directory -Force -Path $jaStage | Out-Null
            foreach ($jf in @("manifest.json", "system.jadict", "conn.bin", "LICENSE.azookey.txt")) {
                $srcJf = Join-Path $resolvedJa $jf
                if (-not (Test-Path $srcJf) -or (Get-Item $srcJf).Length -le 0) {
                    throw "Missing required Japanese pack file: $srcJf"
                }
                Copy-Item $srcJf (Join-Path $jaStage $jf)
            }
            $jaNotice = Join-Path $Root "packaging\ja\NOTICE"
            if (Test-Path $jaNotice) {
                Copy-Item $jaNotice (Join-Path $jaStage "NOTICE")
            }
        }

        $OutZip = (Join-Path $DistDir "$PkgName.zip")
        if (Test-Path $OutZip) { Remove-Item -Force $OutZip }
        Compress-Archive -Path $Stage -DestinationPath $OutZip -CompressionLevel Optimal
        Write-Host "Built $OutZip"
    } finally {
        Pop-Location
    }
} finally {
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue $WorkDir
}
