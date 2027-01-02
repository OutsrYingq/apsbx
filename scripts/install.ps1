param(
  [string]$Repo = "OutsrYingq/apsbx",
  [string]$Version = "latest",
  [string]$InstallDir = (Join-Path $HOME ".local\bin"),
  [string]$SkillTarget = "agents",
  [switch]$OverwriteSkill
)

$ErrorActionPreference = "Stop"

$asset = "apsbx-windows-amd64.exe"
if ($Version -eq "latest") {
  $baseUrl = "https://github.com/$Repo/releases/latest/download"
} else {
  $baseUrl = "https://github.com/$Repo/releases/download/$Version"
}

$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("apsbx-install-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $tmp | Out-Null
try {
  $binTmp = Join-Path $tmp $asset
  $sumTmp = Join-Path $tmp "SHA256SUMS.txt"

  Write-Host "Downloading $asset and SHA256SUMS.txt..."
  Invoke-WebRequest -Uri "$baseUrl/$asset" -OutFile $binTmp -UseBasicParsing
  Invoke-WebRequest -Uri "$baseUrl/SHA256SUMS.txt" -OutFile $sumTmp -UseBasicParsing

  $line = Get-Content $sumTmp | Where-Object { $_ -match "\s+$([regex]::Escape($asset))$" } | Select-Object -First 1
  if (-not $line) {
    throw "Checksum entry for $asset not found in SHA256SUMS.txt"
  }
  $expected = ($line -split '\s+')[0].ToLowerInvariant()
  $actual = (Get-FileHash -Path $binTmp -Algorithm SHA256).Hash.ToLowerInvariant()
  if ($actual -ne $expected) {
    throw "SHA-256 mismatch for ${asset}: got $actual, expected $expected"
  }

  New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
  $dst = Join-Path $InstallDir "apsbx.exe"
  Move-Item -Force $binTmp $dst
  Write-Host "Installed apsbx to $dst"

  if ($SkillTarget -ne "none") {
    $skillArgs = @("skill", "install", "--target", $SkillTarget)
    if ($OverwriteSkill) {
      $skillArgs += "--overwrite"
    }
    & $dst @skillArgs
    if ($LASTEXITCODE -ne 0) {
      Write-Warning "apsbx binary was installed, but existing customized Skill files were preserved. Run '$dst skill status --target $SkillTarget' or re-run with -OverwriteSkill to replace them."
    }
  }
} finally {
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
