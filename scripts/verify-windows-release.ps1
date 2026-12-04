[CmdletBinding()]
param(
    [Parameter(Mandatory)] [ValidatePattern('^[0-9a-fA-F]{40}$')] [string]$PublisherThumbprint,
    [string]$Output = 'dist'
)
$ErrorActionPreference = 'Stop'
$Output = (Resolve-Path -LiteralPath $Output).Path

function Assert-Publisher([string]$Path) {
    $signature = Get-AuthenticodeSignature -LiteralPath $Path
    if ($signature.Status -ne 'Valid' -or $signature.SignatureType -ne 'Authenticode') {
        throw "Expected a valid embedded Authenticode signature: $Path ($($signature.Status))"
    }
    if ($signature.SignerCertificate.Thumbprint -ine $PublisherThumbprint) {
        throw "Unexpected publisher certificate: $Path"
    }
    if (!$signature.TimeStamperCertificate) { throw "Missing trusted timestamp: $Path" }
}

$bootstrap = Join-Path $Output 'install-windows.ps1'
$archive = Join-Path $Output 'aibj-codex-windows.zip'
Assert-Publisher $bootstrap
# The signed bootstrap pins the full ZIP, including the batch wrapper and checksum manifest.
$receipt = & $bootstrap -Archive $archive -VerifyOnly
if (($receipt -join ' ') -cne 'ZIP SHA-256 verified.') { throw 'Signed bootstrap did not verify the ZIP.' }
$temp = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString('N'))
try {
    Expand-Archive -LiteralPath $archive -DestinationPath $temp
    $root = Join-Path $temp 'aibj-codex-windows'
    foreach ($name in 'AIBJ Codex Connect.exe','install-windows.ps1','bin/aibj-connect-amd64.exe','bin/aibj-connect-arm64.exe') {
        Assert-Publisher (Join-Path $root $name)
    }
    Write-Output 'Verified the Windows ZIP, publisher certificate and timestamps for all three EXEs and both PowerShell scripts.'
} finally {
    if (Test-Path -LiteralPath $temp) { Remove-Item -LiteralPath $temp -Recurse -Force }
}
