param(
  [string]$Version = "0.1.0-dev",
  [string]$OutDir = "dist"
)

$ErrorActionPreference = "Stop"

if (Test-Path $OutDir) {
  Remove-Item -Recurse -Force $OutDir
}
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

$targets = @(
  @{ OS = "linux";   Arch = "amd64"; Ext = "" },
  @{ OS = "darwin";  Arch = "amd64"; Ext = "" },
  @{ OS = "darwin";  Arch = "arm64"; Ext = "" },
  @{ OS = "windows"; Arch = "amd64"; Ext = ".exe" }
)

$sums = New-Object System.Collections.Generic.List[string]
foreach ($t in $targets) {
  $name = "apsbx-$($t.OS)-$($t.Arch)$($t.Ext)"
  $outPath = Join-Path $OutDir $name
  Write-Host "Building $outPath (version=$Version)..."
  $env:CGO_ENABLED = "0"
  $env:GOOS = $t.OS
  $env:GOARCH = $t.Arch
  go build -trimpath -ldflags "-s -w -X github.com/OutsrYingq/apsbx/internal/cli.Version=$Version" -o $outPath ./cmd/apsbx
  if ($LASTEXITCODE -ne 0) {
    throw "go build failed for $name"
  }
  $hash = (Get-FileHash -Path $outPath -Algorithm SHA256).Hash.ToLowerInvariant()
  $sums.Add("$hash  $name")
}

Remove-Item Env:GOOS -ErrorAction SilentlyContinue
Remove-Item Env:GOARCH -ErrorAction SilentlyContinue

$sumPath = Join-Path $OutDir "SHA256SUMS.txt"
[System.IO.File]::WriteAllLines($sumPath, $sums, (New-Object System.Text.UTF8Encoding($false)))
Write-Host "Built release artifacts in ${OutDir}:"
Get-Content $sumPath
