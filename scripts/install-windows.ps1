[CmdletBinding()]
param(
    [ValidateSet('connect', 'detect', 'test', 'undo', 'claude-connect', 'claude-detect', 'claude-test', 'claude-undo', 'claude-desktop-connect', 'claude-desktop-detect', 'claude-desktop-test', 'claude-desktop-undo')] [string]$Action = 'connect',
    [ValidateSet('key', 'device')] [string]$Auth,
    [ValidateSet('stable020','stable015','discount010')] [string]$Group,
    [string]$Model,
    [switch]$Yes,
    [switch]$Probe,
    [switch]$DeviceCode,
    [switch]$Reconfigure,
    [string]$Archive,
    [switch]$VerifyOnly,
    [ValidateSet('mirror','official','offline')] [string]$DownloadSource
)
$ErrorActionPreference = 'Stop'
if (!$VerifyOnly -and $Action -eq 'connect') {
    $build = (Get-ItemProperty -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion' -Name CurrentBuildNumber).CurrentBuildNumber
    if ([int]$build -lt 19041) {
        throw 'The desktop app requires 64-bit Windows 10 (build 19041 or later) or Windows 11. Upgrade Windows or use another computer.'
    }
}
$url = '@ZIP_URL@'
$expected = '@ZIP_SHA256@'
if ($expected -cnotmatch '^[0-9a-f]{64}$') { throw 'Use install-windows.ps1 from the packaged release.' }
$temp = Join-Path ([IO.Path]::GetTempPath()) ('aibj-connect-' + [guid]::NewGuid().ToString('N'))
[void][IO.Directory]::CreateDirectory($temp)
$exitCode = 0
try {
    $zip = Join-Path $temp 'package.zip'
    if ($Archive) {
        Copy-Item -LiteralPath $Archive -Destination $zip
    } else {
        if (!$url) { throw 'For a local build, pass -Archive PATH_TO_ZIP.' }
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
        Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing -MaximumRedirection 0
    }
    if ((Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash -ine $expected) {
        throw 'ZIP SHA-256 mismatch.'
    }
    if ($VerifyOnly) { Write-Output 'ZIP SHA-256 verified.'; return }
    Expand-Archive -LiteralPath $zip -DestinationPath $temp
    $parameters = @{ Action = $Action }
    if ($Auth) { $parameters.Auth = $Auth }
    if ($Group) { $parameters.Group = $Group }
    if ($Model) { $parameters.Model = $Model }
    if ($Yes) { $parameters.Yes = $true }
    if ($Probe) { $parameters.Probe = $true }
    if ($DeviceCode) { $parameters.DeviceCode = $true }
    if ($Reconfigure) { $parameters.Reconfigure = $true }
    if ($DownloadSource) { $parameters.DownloadSource = $DownloadSource }
    $global:LASTEXITCODE = 0
    & (Join-Path $temp 'aibj-connect-windows\install-windows.ps1') @parameters
    $exitCode = $LASTEXITCODE
} finally {
    Remove-Item -LiteralPath $temp -Recurse -Force
}
exit $exitCode
