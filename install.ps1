# Installs the AgentDM CLI (agentdm) on Windows from GitHub Releases.
#
#   irm https://raw.githubusercontent.com/ZorionTen/AgentDM/main/install.ps1 | iex
#
# Options:
#   $env:AGENTDM_VERSION = "v1.1.0"   # default: latest
#   $env:AGENTDM_INSTALL_DIR = "..."  # default: %LOCALAPPDATA%\Programs\agentdm

$ErrorActionPreference = "Stop"

$repo = "ZorionTen/AgentDM"
$version = if ($env:AGENTDM_VERSION) { $env:AGENTDM_VERSION } else { "latest" }
$installDir = if ($env:AGENTDM_INSTALL_DIR) {
  $env:AGENTDM_INSTALL_DIR
} else {
  Join-Path $env:LOCALAPPDATA "Programs\agentdm"
}

$arch = $env:PROCESSOR_ARCHITECTURE
if ($arch -eq "ARM64") {
  Write-Error "AgentDM does not publish Windows ARM64 binaries yet."
  exit 1
}

if ($version -eq "latest") {
  $base = "https://github.com/$repo/releases/latest/download"
} else {
  $base = "https://github.com/$repo/releases/download/$version"
}

$asset = "agentdm-windows-x64.exe"
$target = Join-Path $installDir "agentdm.exe"

New-Item -ItemType Directory -Force -Path $installDir | Out-Null

Write-Host "Downloading $asset ($version)..."
Invoke-WebRequest -Uri "$base/$asset" -OutFile $target -UseBasicParsing

try {
  $sha = (Invoke-WebRequest -Uri "$base/$asset.sha256" -UseBasicParsing).Content
  $expected = ($sha -split "\s+")[0].ToLower()
  $actual = (Get-FileHash -Algorithm SHA256 -Path $target).Hash.ToLower()
  if ($expected -ne $actual) {
    Remove-Item $target -Force
    Write-Error "Checksum mismatch for $asset"
    exit 1
  }
  Write-Host "Checksum verified."
} catch {
  Write-Host "Warning: no checksum published; skipping verification."
}

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($userPath -notlike "*$installDir*") {
  [Environment]::SetEnvironmentVariable(
    "Path",
    "$userPath;$installDir",
    "User"
  )
  Write-Host "Added $installDir to the user PATH (open a new terminal to use it)."
}

Write-Host "Installed $target"
& $target version
Write-Host "Next: agentdm login"
