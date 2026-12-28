[CmdletBinding()]
param(
    [ValidateSet('connect','detect','test','undo','provision-media','claude-connect','claude-detect','claude-test','claude-undo','claude-desktop-connect','claude-desktop-detect','claude-desktop-test','claude-desktop-undo')] [string]$Action = 'connect',
    [string]$Model,
    [ValidateSet('key','device')] [string]$Auth,
    [ValidateSet('stable020','stable015','discount010')] [string]$Group,
    [switch]$Yes,
    [switch]$Probe,
    [switch]$DeviceCode,
    [switch]$Reconfigure,
    [ValidateSet('mirror','official','offline')] [string]$DownloadSource
)
$ErrorActionPreference = 'Stop'
if ($Action -eq 'connect' -or $Action -eq 'provision-media') {
    $build = (Get-ItemProperty -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion' -Name CurrentBuildNumber).CurrentBuildNumber
    if ([int]$build -lt 19041) {
        throw 'The desktop app requires 64-bit Windows 10 (build 19041 or later) or Windows 11. Upgrade Windows or use another computer.'
    }
}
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
$msixName = "ChatGPT-$msixArch.msix"
$msix = Join-Path $PSScriptRoot "media\$msixName"
$license = Join-Path $PSScriptRoot 'media\ChatGPT-License.xml'
$downloadBase = 'https://persistent.oaistatic.com/codex-app-prod'
$licenseUrl = "$downloadBase/ChatGPT-License.xml"
function Install-ChatGPTForCurrentUser {
    $url = "$downloadBase/$msixName"
    $tempDir = Join-Path $env:LOCALAPPDATA ('aibj-chatgpt-' + [guid]::NewGuid().ToString('N'))
    [void][IO.Directory]::CreateDirectory($tempDir)
    try {
        $package = Join-Path $tempDir $msixName
        Write-Host "Checking for the latest ChatGPT installer from $url"
        & $source download-desktop $tempDir
        if ($LASTEXITCODE -ne 0) { throw 'Run the installer again to resume the download.' }
        Assert-MediaIdentity $package
        Add-AppxPackage -Path $package
        if (!$Yes -and (Get-CodexPackage)) {
            & $source cleanup-desktop $tempDir
            if ($LASTEXITCODE -ne 0) { Write-Warning 'Could not remove the installer. Continuing setup.' }
        }
    } catch {
        throw "ChatGPT installation failed. $($_.Exception.Message) For offline installation, save $url and $licenseUrl in the extracted helper's media folder and run install-windows.ps1 again."
    } finally {
        Remove-Item -LiteralPath $tempDir -Recurse -Force
    }
}
if ($Action -eq 'provision-media') {
    if (!(Test-Path -LiteralPath $license -PathType Leaf)) { throw "Save $licenseUrl beside the MSIX in media." }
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
function Install-Helper {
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
if ($Action -like 'claude-*') {
    $claudeOptions = @()
    if ($Auth) { $claudeOptions += @('-auth', $Auth) }
    if ($Yes) { $claudeOptions += '-yes' }
    if ($Probe) { $claudeOptions += '-probe' }
    if ($DeviceCode) { $claudeOptions += '-device-code' }
    if ($Reconfigure) { $claudeOptions += '-reconfigure' }
    if ($DownloadSource) { $claudeOptions += @('-source', $DownloadSource) }
    if ($Action -ne 'claude-connect' -and $Action -ne 'claude-desktop-connect') {
        & $source $Action @claudeOptions
        exit $LASTEXITCODE
    }
    # Claude Code calls the per-user helper copy for its credential.
    Install-Helper
    & $helper $Action @claudeOptions
    exit $LASTEXITCODE
}
if ($Action -ne 'connect') {
    & $source $Action @helperOptions
    exit $LASTEXITCODE
}
if ($Action -eq 'connect') {
    $status = & $source detect @helperOptions
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    if ($status -cin @('manual', 'repair', 'conflict')) { exit 1 }
    if ($status -cne 'ready' -and $status -cne 'configured') { throw 'Unexpected config check result.' }
    $pkg = Get-CodexPackage
    if (!$pkg) {
        if (Test-Path -LiteralPath $msix) {
            Assert-MediaIdentity $msix
            if (!(Test-Path -LiteralPath $license -PathType Leaf)) { throw "Save $licenseUrl beside the MSIX in media." }
            # Only device provisioning elevates. Pairing continues under the original user.
            $arg = '-NoProfile -File "' + $PSCommandPath + '" -Action provision-media'
            $proc = Start-Process -FilePath powershell.exe -Verb RunAs -ArgumentList $arg -Wait -PassThru
            if ($proc.ExitCode -ne 0) { throw 'Offline package provisioning failed.' }
            if (!(Get-CodexPackage)) { Add-AppxPackage -Path $msix }
        } else {
            Install-ChatGPTForCurrentUser
        }
        $pkg = Get-CodexPackage
        if (!$pkg) { throw 'Store-signed desktop package unavailable for this user. Sign out and back in after provisioning, then rerun.' }
    }
    if ($status -ceq 'configured') {
        Write-Host 'Quit and reopen ChatGPT, then check the provider and model in a new Codex chat.'
        exit 0
    }
    Install-Helper
}
& $helper connect-wrapper @helperOptions
if ($LASTEXITCODE -eq 10) { exit 0 }
exit $LASTEXITCODE
