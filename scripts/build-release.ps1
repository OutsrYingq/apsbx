param(
  [string]$Version = "0.1.0-dev",
  [string]$OutDir = "dist"
)

$ErrorActionPreference = "Stop"

if ([string]::IsNullOrWhiteSpace($OutDir)) {
  throw "OutDir must not be empty"
}

New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$stageDir = Join-Path $OutDir (".apsbx-stage-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $stageDir | Out-Null

$targets = @(
  @{ OS = "linux";   Arch = "amd64"; Ext = "" },
  @{ OS = "linux";   Arch = "arm64"; Ext = "" },
  @{ OS = "darwin";  Arch = "amd64"; Ext = "" },
  @{ OS = "darwin";  Arch = "arm64"; Ext = "" },
  @{ OS = "windows"; Arch = "amd64"; Ext = ".exe" }
)

try {
  $sums = New-Object System.Collections.Generic.List[string]
  $builtNames = New-Object System.Collections.Generic.List[string]
  foreach ($t in $targets) {
    $name = "apsbx-$($t.OS)-$($t.Arch)$($t.Ext)"
    $stagePath = Join-Path $stageDir $name
    Write-Host "Building $(Join-Path $OutDir $name) (version=$Version)..."
    $env:CGO_ENABLED = "0"
    $env:GOOS = $t.OS
    $env:GOARCH = $t.Arch
    go build -trimpath -ldflags "-s -w -X github.com/OutsrYingq/apsbx/internal/cli.Version=$Version" -o $stagePath ./cmd/apsbx
    if ($LASTEXITCODE -ne 0) {
      throw "go build failed for $name"
    }
    $hash = (Get-FileHash -Path $stagePath -Algorithm SHA256).Hash.ToLowerInvariant()
    $sums.Add("$hash  $name")
    $builtNames.Add($name)
  }

  $stageSumPath = Join-Path $stageDir "SHA256SUMS.txt"
  [System.IO.File]::WriteAllLines($stageSumPath, $sums, (New-Object System.Text.UTF8Encoding($false)))

  # Replace ONLY the exact apsbx release artifacts inside OutDir; never recursively delete OutDir.
  foreach ($name in $builtNames) {
    Move-Item -Force (Join-Path $stageDir $name) (Join-Path $OutDir $name)
  }
  Move-Item -Force $stageSumPath (Join-Path $OutDir "SHA256SUMS.txt")

  Write-Host "Built release artifacts in ${OutDir}:"
  Get-Content (Join-Path $OutDir "SHA256SUMS.txt")
} finally {
  Remove-Item Env:GOOS -ErrorAction SilentlyContinue
  Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
  Remove-Item -Recurse -Force $stageDir -ErrorAction SilentlyContinue
}
