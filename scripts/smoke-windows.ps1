param([string]$Output = 'dist')
$ErrorActionPreference = 'Stop'
$Output = (Resolve-Path -LiteralPath $Output).Path
$temp = Join-Path ([IO.Path]::GetTempPath()) ('aibj ' + [char]0x6D4B + [char]0x8BD5 + ' ' + [guid]::NewGuid())
[void][IO.Directory]::CreateDirectory($temp)
try {
    $zip = Join-Path $Output 'aibj-codex-windows.zip'
    $bootstrap = Join-Path $Output 'install-windows.ps1'
    if ((Get-AuthenticodeSignature -LiteralPath $bootstrap).Status -eq 'NotSigned') {
        $refused = $false
        try { & "$PSScriptRoot/verify-windows-release.ps1" -Output $Output -PublisherThumbprint ('0' * 40) }
        catch { $refused = $_.Exception.Message -like 'Expected a valid embedded Authenticode signature:*' }
        if (!$refused) { throw 'Unsigned CI package was accepted by the signed release check.' }
    }
    & $bootstrap -Archive $zip -VerifyOnly
    Expand-Archive -LiteralPath $zip -DestinationPath $temp
    $root = Join-Path $temp 'aibj-codex-windows'
    $gui = Join-Path $root 'AIBJ Codex Connect.exe'
    # Run the public scripts end to end with an argument recorder instead of the real helper.
    $fixture = Join-Path $temp 'fixture\aibj-codex-windows'
    $bin = New-Item -ItemType Directory -Path (Join-Path $fixture 'bin') -Force
    $arch = if (($env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') -or ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64')) { 'arm64' } else { 'amd64' }
    $probe = Join-Path $bin.FullName "aibj-connect-$arch.exe"
    Add-Type -OutputAssembly $probe -OutputType ConsoleApplication -TypeDefinition @'
using System;
public class GroupArgv {
    public static int Main(string[] argv) {
        if (String.Join(" ", argv) != "test -group stable015") return 4;
        Console.WriteLine("group argument received");
        return 0;
    }
}
'@
    Copy-Item -LiteralPath (Join-Path $root 'install-windows.ps1') -Destination $fixture
    $probeHash = (Get-FileHash -Algorithm SHA256 $probe).Hash
    Set-Content -Encoding ASCII -LiteralPath (Join-Path $fixture 'SHA256SUMS') -Value "$probeHash  bin/aibj-connect-$arch.exe"
    $fixtureZip = Join-Path $temp 'fixture.zip'
    Compress-Archive -Path $fixture -DestinationPath $fixtureZip
    $realHash = (Get-FileHash -Algorithm SHA256 $zip).Hash.ToLowerInvariant()
    $fixtureHash = (Get-FileHash -Algorithm SHA256 $fixtureZip).Hash.ToLowerInvariant()
    $fixtureStart = Join-Path $temp 'fixture-bootstrap.ps1'
    (Get-Content -Raw -LiteralPath $bootstrap).Replace($realHash, $fixtureHash) | Set-Content -Encoding UTF8 $fixtureStart
    $receipt = & $fixtureStart -Archive $fixtureZip -Action test -Group stable015
    if ($LASTEXITCODE -ne 0 -or $receipt -ne 'group argument received') { throw 'Group did not reach the helper.' }
    $p = Start-Process -FilePath $gui -ArgumentList '--self-test' -Wait -PassThru
    if ($p.ExitCode -ne 0) { throw 'Windows window self-test failed.' }
    Remove-Item -LiteralPath (Join-Path $root 'install-windows.ps1')
    $p = Start-Process -FilePath $gui -ArgumentList '--self-test' -Wait -PassThru
    if ($p.ExitCode -ne 0) { throw 'Native GUI dispatch still depends on a PowerShell entry.' }
    $nativeHelper = Join-Path $root "bin\aibj-connect-$arch.exe"
    Add-Content -LiteralPath $nativeHelper -Value 'smoke tamper'
    $p = Start-Process -FilePath $gui -ArgumentList '--self-test' -Wait -PassThru
    if ($p.ExitCode -ne 2) { throw 'Changed native helper passed GUI verification.' }
    $manifest = Join-Path $root 'SHA256SUMS'
    $freshHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $nativeHelper).Hash.ToLowerInvariant()
    Set-Content -Encoding ASCII -LiteralPath $manifest -Value "$freshHash  bin/aibj-connect-$arch.exe"
    $p = Start-Process -FilePath $gui -ArgumentList '--self-test' -Wait -PassThru
    if ($p.ExitCode -ne 2) { throw 'Changed helper and matching replacement manifest passed GUI verification.' }
    $changed = Join-Path $temp 'changed.zip'
    Copy-Item -LiteralPath $zip -Destination $changed
    Add-Content -LiteralPath $changed -Value 'tamper'
    $rejected = $false
    try { & $bootstrap -Archive $changed -VerifyOnly } catch { $rejected = $_.Exception.Message -eq 'ZIP SHA-256 mismatch.' }
    if (!$rejected) { throw 'Changed ZIP passed verification.' }
} finally {
    Remove-Item -LiteralPath $temp -Recurse -Force
}
