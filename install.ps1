$ErrorActionPreference = "Stop"
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$Repo = "HongSon04/HarnessGo"
$InstallDir = if ($env:HARNESS2_INSTALL_DIR) { $env:HARNESS2_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "HarnessGo" }

$Release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest" -Headers @{ "User-Agent" = "HarnessGo-Installer" }
$Tag = $Release.tag_name
if (-not $Tag -or $Tag -notmatch '^v[0-9]+\.[0-9]+\.[0-9]+([-+.0-9A-Za-z]+)?$') {
    throw "Failed to resolve valid release tag for ${Repo}: $Tag"
}

$RawArch = $null
try {
    $RawArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
} catch {
    $RawArch = $null
}
if (-not $RawArch) {
    $RawArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
}
$Arch = switch ($RawArch.ToLowerInvariant()) {
    "x64"   { "amd64" }
    "amd64" { "amd64" }
    "arm64" { "arm64" }
    default { throw "Unsupported Windows architecture: $RawArch" }
}

$Pkg = "harness2_${Tag}_windows_${Arch}"
$Archive = "$Pkg.zip"
$BaseUrl = "https://github.com/$Repo/releases/download/$Tag"
$Url = "$BaseUrl/$Archive"
$ChecksumsUrl = "$BaseUrl/checksums.txt"
$Tmp = Join-Path $env:TEMP ("harnessgo-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $Tmp | Out-Null

try {
    $ZipPath = Join-Path $Tmp $Archive
    $ChecksumsPath = Join-Path $Tmp "checksums.txt"
    Write-Host "Downloading $Archive..."
    Invoke-WebRequest -Uri $Url -OutFile $ZipPath
    Invoke-WebRequest -Uri $ChecksumsUrl -OutFile $ChecksumsPath

    $Expected = $null
    foreach ($Line in Get-Content -Path $ChecksumsPath) {
        if ($Line -match '^\s*([0-9a-fA-F]{64})\s+\*?(.+?)\s*$') {
            if ($Matches[2] -eq $Archive) {
                $Expected = $Matches[1].ToLowerInvariant()
                break
            }
        }
    }
    if (-not $Expected) {
        throw "Missing SHA256 entry for $Archive in checksums.txt"
    }

    $Actual = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($Actual -ne $Expected) {
        throw "SHA256 mismatch for ${Archive}: expected $Expected, got $Actual"
    }

    Expand-Archive -Path $ZipPath -DestinationPath $Tmp -Force

    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    Copy-Item -Force (Join-Path $Tmp "$Pkg\harness2.exe") (Join-Path $InstallDir "harness2.exe")
    Copy-Item -Force (Join-Path $Tmp "$Pkg\harness2-jb-runner.exe") (Join-Path $InstallDir "harness2-jb-runner.exe")

    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $NormalizedInstallDir = $InstallDir.Trim().TrimEnd('\')
    $PathEntries = if ($UserPath) {
        $UserPath -split ';' | ForEach-Object { $_.Trim().TrimEnd('\') } | Where-Object { $_ -ne '' }
    } else {
        @()
    }
    $InPath = $false
    foreach ($Entry in $PathEntries) {
        if ($Entry.Equals($NormalizedInstallDir, [StringComparison]::OrdinalIgnoreCase)) {
            $InPath = $true
            break
        }
    }
    if (-not $InPath) {
        $NewPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
        [Environment]::SetEnvironmentVariable("Path", $NewPath, "User")
        $env:Path = "$env:Path;$InstallDir"
        Write-Host "Added $InstallDir to User PATH"
    }

    Write-Host "Installed harness2 $Tag to $InstallDir"
    & (Join-Path $InstallDir "harness2.exe") install
    Write-Host "Done! Restart your IDE to load HarnessGo MCP."
} finally {
    Remove-Item -Recurse -Force $Tmp -ErrorAction SilentlyContinue
}
