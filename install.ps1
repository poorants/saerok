# Saerok installer for Windows. Run it again to upgrade.
#
#   irm https://raw.githubusercontent.com/poorants/saerok/main/install.ps1 | iex
#
# Settings, as environment variables:
#   SAEROK_VERSION       a specific release, as in v0.1.0 (default: the latest)
#   SAEROK_INSTALL_DIR   where to put the program (default: %LOCALAPPDATA%\Programs\saerok)
#   SAEROK_DOWNLOAD_URL  another place to download from; needs SAEROK_VERSION
#
# Errors are thrown, not "exit": under iex, exit would close the window.
& {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue' # the progress bar slows 5.1 down a lot
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

  $releases = 'https://github.com/poorants/saerok/releases'
  $dir = $env:SAEROK_INSTALL_DIR
  if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\saerok' }
  $cpu = $env:PROCESSOR_ARCHITEW6432
  if (-not $cpu) { $cpu = $env:PROCESSOR_ARCHITECTURE }
  $arch = switch ($cpu) {
    'AMD64' { 'amd64' }
    'ARM64' { 'arm64' }
    default { throw "saerok install: there is no download for $cpu" }
  }

  $version = $env:SAEROK_VERSION
  if (-not $version) {
    $req = [Net.WebRequest]::Create("$releases/latest")
    $req.Method = 'HEAD'
    $resp = $req.GetResponse()
    $final = $resp.ResponseUri.AbsoluteUri
    $resp.Close()
    if ($final -notmatch '/tag/(.+)$') { throw "saerok install: no release was found at $releases" }
    $version = $Matches[1]
  }
  $bin = Join-Path $dir 'saerok.exe'
  if ((Test-Path $bin) -and ((& $bin version) -eq "saerok $version")) {
    Write-Host "saerok $version is already installed: $bin"
    return
  }

  $file = "saerok_${version}_windows_$arch.zip"
  $from = $env:SAEROK_DOWNLOAD_URL
  if (-not $from) { $from = "$releases/download/$version" }
  $tmp = Join-Path ([IO.Path]::GetTempPath()) ('saerok-' + [Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory $tmp | Out-Null
  try {
    Invoke-WebRequest -UseBasicParsing "$from/$file" -OutFile "$tmp\$file"
    Invoke-WebRequest -UseBasicParsing "$from/SHA256SUMS" -OutFile "$tmp\SHA256SUMS"
    $want = Get-Content "$tmp\SHA256SUMS" | ForEach-Object { , ($_ -split '\s+') } |
      Where-Object { $_[1] -eq $file } | ForEach-Object { $_[0] }
    if (-not $want -or (Get-FileHash "$tmp\$file" -Algorithm SHA256).Hash -ne $want) {
      throw "saerok install: the checksum of $file is wrong; nothing was installed"
    }
    Expand-Archive "$tmp\$file" "$tmp\out"

    New-Item -ItemType Directory -Force $dir | Out-Null
    # Windows cannot overwrite a running program but can rename it, so the old
    # one steps aside. A later run removes it once nothing uses it.
    Remove-Item "$bin.old-*" -Force -ErrorAction SilentlyContinue
    $old = $null
    if (Test-Path $bin) {
      $old = "$bin.old-" + [Guid]::NewGuid().ToString('N').Substring(0, 8)
      Move-Item $bin $old
    }
    try { Move-Item "$tmp\out\saerok.exe" $bin }
    catch {
      if ($old) { Move-Item $old $bin }
      throw
    }
    Remove-Item "$bin.old-*" -Force -ErrorAction SilentlyContinue
  } finally {
    Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
  }
  if ((& $bin version) -ne "saerok $version") { throw "saerok install: $bin was installed but does not run" }
  Write-Host "Installed saerok ${version}: $bin"
  Write-Host ''
  Write-Host 'To connect Claude Code:'
  Write-Host ''
  Write-Host "  claude mcp add --scope user saerok -- `"$bin`" mcp"
}
