<#
.SYNOPSIS
Builds, stamps, catalogs, and signs the Kong Virtual Display UMDF2 IddCx driver.

.DESCRIPTION
Compiles drivers/windows/kong-virtual-display/KongVirtualDisplay.vcxproj with MSVC + WDK,
stamps KongVirtualDisplay.inf, builds KongVirtualDisplay.cat via inf2cat.exe, and signs both
KongVirtualDisplay.dll and KongVirtualDisplay.cat via signtool.exe.

Outputs ready-to-package artifacts under:
  drivers/windows/kong-virtual-display/dist/<arch>/
    KongVirtualDisplay.dll
    KongVirtualDisplay.inf
    KongVirtualDisplay.cat
#>
[CmdletBinding()]
param(
    [string[]]$Arch = @("amd64"),
    [ValidateSet("Release", "Debug")]
    [string]$Configuration = "Release",
    [switch]$TestSign,
    [string]$CertThumbprint = $env:KONG_WIN_VDD_CERT_THUMBPRINT,
    [string]$TimestampUrl = "http://timestamp.digicert.com",
    [string]$DriverVersion = "",
    [switch]$CreateAttestationCab,
    [string]$OutRoot = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$DriverDir = Join-Path $RepoRoot "drivers\windows\kong-virtual-display"
$Vcxproj = Join-Path $DriverDir "KongVirtualDisplay.vcxproj"
$InfSource = Join-Path $DriverDir "KongVirtualDisplay.inf"

if (-not (Test-Path $Vcxproj)) {
    throw "Missing driver project: $Vcxproj"
}
if (-not (Test-Path $InfSource)) {
    throw "Missing driver INF: $InfSource"
}

if ([string]::IsNullOrWhiteSpace($OutRoot)) {
    $OutRoot = Join-Path $DriverDir "dist"
}

function Find-MsBuild {
    $cmd = Get-Command msbuild.exe -ErrorAction SilentlyContinue
    if ($cmd) {
        return $cmd.Source
    }
    $vswhere = Join-Path ${env:ProgramFiles(x86)} "Microsoft Visual Studio\Installer\vswhere.exe"
    if (Test-Path $vswhere) {
        $found = & $vswhere -latest -requires Microsoft.Component.MSBuild -find "MSBuild\**\Bin\amd64\MSBuild.exe" | Select-Object -First 1
        if (-not $found) {
            $found = & $vswhere -latest -requires Microsoft.Component.MSBuild -find "MSBuild\**\Bin\MSBuild.exe" | Select-Object -First 1
        }
        if ($found -and (Test-Path $found)) {
            return $found
        }
    }
    throw "MSBuild.exe not found. Run from Visual Studio Developer PowerShell with WDK installed."
}

function Find-WdkTool([string]$ToolName) {
    $kitsRoot = Join-Path ${env:ProgramFiles(x86)} "Windows Kits\10\bin"
    if (Test-Path $kitsRoot) {
        $candidates = Get-ChildItem -Path $kitsRoot -Directory | Sort-Object Name -Descending
        foreach ($verDir in $candidates) {
            foreach ($sub in @("x64", "x86", "arm64")) {
                $p = Join-Path $verDir.FullName "$sub\$ToolName"
                if (Test-Path $p) {
                    return $p
                }
            }
        }
    }
    $cmd = Get-Command $ToolName -ErrorAction SilentlyContinue
    if ($cmd) {
        return $cmd.Source
    }
    return $null
}

function Ensure-TestCertificate {
    $existing = Get-ChildItem -Path Cert:\CurrentUser\My | Where-Object { $_.Subject -eq "CN=Kong Virtual Display Test" } | Sort-Object NotAfter -Descending | Select-Object -First 1
    if ($existing -and $existing.NotAfter -gt (Get-Date).AddDays(7)) {
        return $existing.Thumbprint
    }
    $cert = New-SelfSignedCertificate `
        -Type CodeSigningCert `
        -Subject "CN=Kong Virtual Display Test" `
        -FriendlyName "Kong Virtual Display Test Signing" `
        -KeyUsage DigitalSignature `
        -KeyExportPolicy Exportable `
        -CertStoreLocation "Cert:\CurrentUser\My" `
        -NotAfter (Get-Date).AddYears(3)
    return $cert.Thumbprint
}

function Resolve-VersionTuple {
    if (-not [string]::IsNullOrWhiteSpace($DriverVersion)) {
        return $DriverVersion
    }
    $mygoJson = Join-Path $RepoRoot "mygo.json"
    if (Test-Path $mygoJson) {
        try {
            $cfg = Get-Content -Raw $mygoJson | ConvertFrom-Json
            if ($cfg.version -match '^(\d+)\.(\d+)\.(\d+)') {
                return "$($Matches[1]).$($Matches[2]).$($Matches[3]).0"
            }
        } catch {}
    }
    return "1.0.0.0"
}

$MsBuild = Find-MsBuild
$StampInf = Find-WdkTool "stampinf.exe"
$Inf2Cat = Find-WdkTool "inf2cat.exe"
$SignTool = Find-WdkTool "signtool.exe"
$InfVerif = Find-WdkTool "infverif.exe"

if (-not $StampInf) { throw "WDK stampinf.exe not found under Windows Kits\10\bin" }
if (-not $Inf2Cat)  { throw "WDK inf2cat.exe not found under Windows Kits\10\bin" }
if (-not $SignTool) { throw "WDK signtool.exe not found under Windows Kits\10\bin" }

$ResolvedVersion = Resolve-VersionTuple
$ExpandedArches = @()
foreach ($item in $Arch) {
    foreach ($part in ($item -split ",")) {
        $trimmed = $part.Trim().ToLowerInvariant()
        if ($trimmed) {
            $ExpandedArches += $trimmed
        }
    }
}
if ($ExpandedArches.Count -eq 0) {
    throw "No target architecture specified."
}

$SigningThumbprint = $CertThumbprint
$UseTimestamp = $true
if ($TestSign) {
    if ([string]::IsNullOrWhiteSpace($SigningThumbprint)) {
        $SigningThumbprint = Ensure-TestCertificate
    }
    $UseTimestamp = $false
    Write-Host "==> Using test-signing certificate thumbprint: $SigningThumbprint"
} elseif ([string]::IsNullOrWhiteSpace($SigningThumbprint) -and -not $CreateAttestationCab) {
    throw "Provide -CertThumbprint <SHA1> (or KONG_WIN_VDD_CERT_THUMBPRINT) for EV/release signing, -TestSign for dev VMs, or -CreateAttestationCab for WHCP upload."
}

foreach ($rawArch in $ExpandedArches) {
    switch ($rawArch) {
        "amd64" {
            $MsBuildPlatform = "x64"
            $StampArch = "amd64"
            $Inf2CatOs = "10_VB_X64,10_CO_X64,10_NI_X64"
            $GoArch = "amd64"
            $MsBuildOutSubdir = "x64\$Configuration"
        }
        "x64" {
            $MsBuildPlatform = "x64"
            $StampArch = "amd64"
            $Inf2CatOs = "10_VB_X64,10_CO_X64,10_NI_X64"
            $GoArch = "amd64"
            $MsBuildOutSubdir = "x64\$Configuration"
        }
        "arm64" {
            $MsBuildPlatform = "ARM64"
            $StampArch = "arm64"
            $Inf2CatOs = "10_VB_ARM64,10_CO_ARM64,10_NI_ARM64"
            $GoArch = "arm64"
            $MsBuildOutSubdir = "ARM64\$Configuration"
        }
        default {
            throw "Unsupported architecture '$rawArch' (expected amd64, x64, or arm64)"
        }
    }

    Write-Host "==> Building KongVirtualDisplay ($Configuration|$MsBuildPlatform)"
    & $MsBuild $Vcxproj `
        "/p:Configuration=$Configuration" `
        "/p:Platform=$MsBuildPlatform" `
        "/m" `
        "/nologo"
    if ($LASTEXITCODE -ne 0) {
        throw "MSBuild failed for $Configuration|$MsBuildPlatform (exit $LASTEXITCODE)"
    }

    $BuiltDllCandidates = @(
        (Join-Path $DriverDir "$MsBuildOutSubdir\KongVirtualDisplay.dll"),
        (Join-Path $DriverDir "$MsBuildOutSubdir\KongVirtualDisplay\KongVirtualDisplay.dll")
    )
    $BuiltDll = $BuiltDllCandidates | Where-Object { Test-Path $_ } | Select-Object -First 1
    if (-not $BuiltDll) {
        $foundDll = Get-ChildItem -Path $DriverDir -Filter "KongVirtualDisplay.dll" -Recurse |
            Where-Object { $_.FullName -like "*\$MsBuildPlatform\*" -and $_.FullName -notlike "*\dist\*" } |
            Select-Object -First 1
        if ($foundDll) {
            $BuiltDll = $foundDll.FullName
        }
    }
    if (-not $BuiltDll) {
        throw "Built KongVirtualDisplay.dll not found under $DriverDir\$MsBuildOutSubdir"
    }

    $StageDir = Join-Path $OutRoot $GoArch
    if (Test-Path $StageDir) {
        Remove-Item -Recurse -Force $StageDir
    }
    New-Item -ItemType Directory -Force -Path $StageDir | Out-Null

    $StagedDll = Join-Path $StageDir "KongVirtualDisplay.dll"
    $StagedInf = Join-Path $StageDir "KongVirtualDisplay.inf"
    $StagedCat = Join-Path $StageDir "KongVirtualDisplay.cat"

    Copy-Item -Path $BuiltDll -Destination $StagedDll -Force
    Copy-Item -Path $InfSource -Destination $StagedInf -Force

    Write-Host "==> Stamping INF ($StampArch v$ResolvedVersion)"
    & $StampInf -f $StagedInf -a $StampArch -d "*" -v $ResolvedVersion
    if ($LASTEXITCODE -ne 0) {
        throw "stampinf.exe failed (exit $LASTEXITCODE)"
    }

    if ($InfVerif) {
        Write-Host "==> Running infverif.exe"
        & $InfVerif /u $StagedInf
        if ($LASTEXITCODE -ne 0) {
            throw "infverif.exe failed (exit $LASTEXITCODE)"
        }
    }

    Write-Host "==> Creating catalog ($Inf2CatOs)"
    & $Inf2Cat "/driver:$StageDir" "/os:$Inf2CatOs"
    if ($LASTEXITCODE -ne 0) {
        throw "inf2cat.exe failed (exit $LASTEXITCODE)"
    }
    if (-not (Test-Path $StagedCat)) {
        throw "inf2cat.exe completed without producing $StagedCat"
    }

    if (-not [string]::IsNullOrWhiteSpace($SigningThumbprint)) {
        foreach ($targetFile in @($StagedDll, $StagedCat)) {
            Write-Host "==> Signing $(Split-Path -Leaf $targetFile)"
            $signArgs = @("sign", "/v", "/fd", "SHA256", "/sha1", $SigningThumbprint)
            if ($UseTimestamp -and -not [string]::IsNullOrWhiteSpace($TimestampUrl)) {
                $signArgs += @("/tr", $TimestampUrl, "/td", "SHA256")
            }
            $signArgs += $targetFile
            & $SignTool @signArgs
            if ($LASTEXITCODE -ne 0) {
                throw "signtool.exe failed on $targetFile (exit $LASTEXITCODE)"
            }
        }
    }

    if ($TestSign -and -not [string]::IsNullOrWhiteSpace($SigningThumbprint)) {
        $cerPath = Join-Path $StageDir "KongVirtualDisplayTest.cer"
        Export-Certificate -Cert "Cert:\CurrentUser\My\$SigningThumbprint" -FilePath $cerPath | Out-Null
        Write-Host "    Exported test certificate: $cerPath"
        Write-Host "    On target test VM (admin): bcdedit /set testsigning on && certutil -addstore Root KongVirtualDisplayTest.cer && certutil -addstore TrustedPublisher KongVirtualDisplayTest.cer"
    }

    if ($CreateAttestationCab) {
        $CabPath = Join-Path $OutRoot "KongVirtualDisplay-$GoArch-attestation.cab"
        $DdfPath = Join-Path $env:TEMP "kong-vdd-$GoArch.ddf"
        $DdfContent = @"
.OPTION EXPLICIT
.Set CabinetNameTemplate=$(Split-Path -Leaf $CabPath)
.Set DiskDirectoryTemplate=$OutRoot
.Set CompressionType=MSZIP
.Set Cabinet=ON
.Set Compress=ON
.Set DestinationDir=driver
"$StagedDll"
"$StagedInf"
"$StagedCat"
"@
        Set-Content -Path $DdfPath -Value $DdfContent -Encoding Ascii
        & makecab.exe /F $DdfPath | Out-Null
        Remove-Item -Force $DdfPath -ErrorAction SilentlyContinue
        if ($LASTEXITCODE -ne 0 -or -not (Test-Path $CabPath)) {
            throw "makecab.exe failed while creating WHCP attestation CAB"
        }
        if (-not [string]::IsNullOrWhiteSpace($SigningThumbprint)) {
            $cabSignArgs = @("sign", "/v", "/fd", "SHA256", "/sha1", $SigningThumbprint)
            if ($UseTimestamp -and -not [string]::IsNullOrWhiteSpace($TimestampUrl)) {
                $cabSignArgs += @("/tr", $TimestampUrl, "/td", "SHA256")
            }
            $cabSignArgs += $CabPath
            & $SignTool @cabSignArgs
            if ($LASTEXITCODE -ne 0) {
                throw "signtool.exe failed on $CabPath (exit $LASTEXITCODE)"
            }
        }
        Write-Host "==> WHCP attestation cabinet created: $CabPath"
    }

    Write-Host "==> Staged signed driver package: $StageDir"
}
