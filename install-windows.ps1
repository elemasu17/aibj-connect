[CmdletBinding()]
param(
    [ValidateSet('connect','test','undo','provision-media')] [string]$Action = 'connect',
    [string]$Model,
    [ValidateSet('key','device')] [string]$Auth,
    [ValidateSet('stable020','stable015','discount010')] [string]$Group,
    [switch]$Yes,
    [switch]$Probe,
    [switch]$DeviceCode,
    [switch]$Reconfigure
)
$ErrorActionPreference = 'Stop'
$family = 'OpenAI.Codex_2p2nqsd0c76g0'
$arch = $env:PROCESSOR_ARCHITEW6432
if (!$arch) { $arch = $env:PROCESSOR_ARCHITECTURE }
switch ($arch) {
    'AMD64' { $helperArch = 'amd64'; $msixArch = 'x64' }
    'ARM64' { $helperArch = 'arm64'; $msixArch = 'arm64' }
    default { throw "Unsupported Windows architecture: $arch" }
}
function Get-CodexPackage {
    Get-AppxPackage -Name OpenAI.Codex | Where-Object {
        $_.PackageFamilyName -ceq $family -and $_.SignatureKind -eq 'Store' -and $_.Status -eq 'Ok'
    } | Select-Object -First 1
}
function Assert-MediaIdentity([string]$path) {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::OpenRead($path)
    try {
        $entry = $zip.GetEntry('AppxManifest.xml')
        if (!$entry -or $entry.Length -gt 2MB) { throw 'Invalid MSIX manifest.' }
        $stream = $entry.Open()
        try {
            $xml = New-Object System.Xml.XmlDocument
            $xml.XmlResolver = $null
            $xml.Load($stream)
        } finally { $stream.Dispose() }
        $identity = $xml.Package.Identity
        if ($identity.Name -cne 'OpenAI.Codex' -or $identity.ProcessorArchitecture -ine $msixArch) {
            throw 'Wrong MSIX identity or architecture.'
        }
        # Windows uses the high 64 bits of the SHA-256 of the UTF-16LE publisher name.
        $sha = [Security.Cryptography.SHA256]::Create()
        try { $hash = $sha.ComputeHash([Text.Encoding]::Unicode.GetBytes([string]$identity.Publisher)) }
        finally { $sha.Dispose() }
        $bits = -join ($hash[0..7] | ForEach-Object { [Convert]::ToString($_, 2).PadLeft(8, '0') })
        $bits += '0'
        $alphabet = '0123456789abcdefghjkmnpqrstvwxyz'
        $pub = -join (0..12 | ForEach-Object { $alphabet[[Convert]::ToInt32($bits.Substring(5*$_, 5), 2)] })
        if ("OpenAI.Codex_$pub" -cne $family) { throw 'Unexpected MSIX publisher.' }
    } finally { $zip.Dispose() }
}
$msix = Join-Path $PSScriptRoot "media\ChatGPT-$msixArch.msix"
$license = Join-Path $PSScriptRoot 'media\ChatGPT-License.xml'
if ($Action -eq 'provision-media') {
    if (!(Test-Path -LiteralPath $license -PathType Leaf)) { throw 'Original ChatGPT-License.xml is required beside the MSIX.' }
    Assert-MediaIdentity $msix
    # Windows validates the package signature and offline license on provisioning.
    Add-AppxProvisionedPackage -Online -PackagePath $msix -LicensePath $license -Regions all | Out-Null
    exit 0
}
$helper = Join-Path $env:LOCALAPPDATA 'AIBJ\CodexConnect\bin\aibj-connect.exe'
$helperOptions = @()
if ($Model) { $helperOptions += @('-model', $Model) }
if ($Auth) { $helperOptions += @('-auth', $Auth) }
if ($Group) { $helperOptions += @('-group', $Group) }
if ($Yes) { $helperOptions += '-yes' }
if ($Probe) { $helperOptions += '-probe' }
if ($DeviceCode) { $helperOptions += '-device-code' }
if ($Reconfigure) { $helperOptions += '-reconfigure' }
$relative = "bin/aibj-connect-$helperArch.exe"
$source = Join-Path $PSScriptRoot $relative
$lines = @(Get-Content -LiteralPath (Join-Path $PSScriptRoot SHA256SUMS) | Where-Object {
    $_ -match ('^[A-Fa-f0-9]{64}\s+' + [regex]::Escape($relative) + '$')
})
if ($lines.Count -ne 1 -or (Get-FileHash -Algorithm SHA256 -LiteralPath $source).Hash -ine $lines[0].Substring(0,64)) {
    throw 'Helper checksum mismatch.'
}
if ($Action -ne 'connect') {
    & $source $Action @helperOptions
    exit $LASTEXITCODE
}
if ($Action -eq 'connect') {
    $status = & $source detect @helperOptions
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    if ($status -cne 'ready' -and $status -cne 'configured') { throw 'Unexpected config check result.' }
    $pkg = Get-CodexPackage
    if (!$pkg) {
        if (Test-Path -LiteralPath $msix) {
            Assert-MediaIdentity $msix
            if (!(Test-Path -LiteralPath $license)) { throw 'Missing media\ChatGPT-License.xml.' }
            # Only device provisioning elevates. Pairing continues under the original user.
            $arg = '-NoProfile -File "' + $PSCommandPath + '" -Action provision-media'
            $proc = Start-Process -FilePath powershell.exe -Verb RunAs -ArgumentList $arg -Wait -PassThru
            if ($proc.ExitCode -ne 0) { throw 'Offline package provisioning failed.' }
            if (!(Get-CodexPackage)) { Add-AppxPackage -Path $msix }
        } else {
            if (!(Get-Command winget.exe -ErrorAction SilentlyContinue)) { throw 'Supply the original MSIX and license in media/, or install Windows App Installer.' }
            & winget.exe install --id 9PLM9XGG6VKS -s msstore
            if ($LASTEXITCODE -ne 0) { throw 'Store install failed. Place the original MSIX and license in media/ and rerun.' }
        }
        $pkg = Get-CodexPackage
        if (!$pkg) { throw 'Store-signed desktop package unavailable for this user. Sign out and back in after provisioning, then rerun.' }
    }
    if ($status -ceq 'configured') {
        Write-Host 'Codex desktop is ready. Open a new Codex chat to use the existing gateway.'
        exit 0
    }
    $dir = Split-Path -Parent $helper
    [IO.Directory]::CreateDirectory($dir) | Out-Null
    $stage = Join-Path $dir ([guid]::NewGuid().ToString() + '.exe')
    Copy-Item -LiteralPath $source -Destination $stage
    if (Test-Path -LiteralPath $helper) {
        $backup = "$stage.previous"
        [IO.File]::Replace($stage, $helper, $backup)
        Remove-Item -LiteralPath $backup
    }
    else { [IO.File]::Move($stage, $helper) }
}
$helperAction = $Action
if ($Action -eq 'connect') { $helperAction = 'connect-wrapper' }
& $helper $helperAction @helperOptions
if ($Action -eq 'connect' -and $LASTEXITCODE -eq 10) { exit 0 }
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
if ($Action -eq 'connect') {
    $manifest = Get-AppxPackageManifest -Package $pkg
    $app = $manifest.Package.Applications.Application | Select-Object -First 1
    $exe = Join-Path $pkg.InstallLocation $app.Executable
    $running = @(Get-Process | Where-Object { $_.Path -ieq $exe -and $_.MainWindowHandle -ne 0 })
    foreach ($p in $running) {
        if (!$p.CloseMainWindow() -or !$p.WaitForExit(20000)) { throw 'App is still busy. Quit normally and reopen when ready.' }
    }
    $background = @(Get-Process | Where-Object { $_.Path -ieq $exe })
    if ($background.Count) { throw 'App still has a background process. Quit from its tray and reopen when ready.' }
    Start-Process explorer.exe -ArgumentList ('shell:AppsFolder\' + $family + '!' + $app.Id)
}
