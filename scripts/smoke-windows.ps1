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
    # Exercise the legacy OS branch without starting a download or a helper.
    & {
        function Get-ItemProperty {
            param($LiteralPath, $Name)
            if ($LiteralPath -ne 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion' -or $Name -ne 'CurrentBuildNumber') {
                throw 'Unexpected Windows build lookup.'
            }
            @{ CurrentBuildNumber = '7601' }
        }
        foreach ($entry in @($bootstrap, (Join-Path $root 'install-windows.ps1'))) {
            $refused = $false
            try { & $entry } catch { $refused = $_.Exception.Message -like '*requires 64-bit Windows 10 (build 19041 or later)*' }
            if (!$refused) { throw "Missing Windows 7 compatibility message: $entry" }
        }
    }
    # Run the public scripts end to end with an argument recorder instead of the real helper.
    $fixture = Join-Path $temp 'fixture\aibj-codex-windows'
    $bin = New-Item -ItemType Directory -Path (Join-Path $fixture 'bin') -Force
    $arch = if (($env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') -or ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64')) { 'arm64' } else { 'amd64' }
    $probe = Join-Path $bin.FullName "aibj-connect-$arch.exe"
    Add-Type -OutputAssembly $probe -OutputType ConsoleApplication -TypeDefinition @'
using System;
using System.IO;
public class GroupArgv {
    public static int Main(string[] argv) {
        if (argv.Length == 0) return 0;
        if (argv[0] == "detect") {
            string status = Environment.GetEnvironmentVariable("AIBJ_TEST_ROUTE") ?? "configured";
            bool repair = Array.IndexOf(argv, "-reconfigure") >= 0;
            Console.WriteLine(repair && status != "conflict" ? "ready" : status);
            return 0;
        }
        if (String.Join(" ", argv) == "connect-wrapper -reconfigure") {
            Console.WriteLine("repair confirmed");
            return 0;
        }
        if (argv.Length == 2 && argv[0] == "download-desktop") {
            string bin = AppDomain.CurrentDomain.BaseDirectory;
            string source = Directory.GetFiles(bin, "ChatGPT-*.msix")[0];
            string target = Path.Combine(argv[1], Path.GetFileName(source));
            File.Copy(source, target);
            File.AppendAllText(Path.Combine(bin, "downloads.txt"), target + Environment.NewLine);
            return 0;
        }
        if (argv.Length == 2 && argv[0] == "cleanup-desktop") {
            string bin = AppDomain.CurrentDomain.BaseDirectory;
            if (!File.Exists(Path.Combine(bin, "registered")) || Directory.GetFiles(argv[1], "ChatGPT-*.msix").Length != 1) return 5;
            File.AppendAllText(Path.Combine(bin, "prompts.txt"), argv[1] + Environment.NewLine);
            return 0;
        }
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
    # The default batch entry must work without a PowerShell file.
    $batchDir = New-Item -ItemType Directory -Path (Join-Path $temp 'batch')
    Copy-Item -LiteralPath (Join-Path $root 'install-windows.cmd') -Destination $batchDir.FullName
    Copy-Item -LiteralPath $probe -Destination (Join-Path $batchDir.FullName 'AIBJ Codex Connect.exe')
    & (Join-Path $batchDir.FullName 'install-windows.cmd')
    if ($LASTEXITCODE -ne 0) { throw 'Default batch entry did not run the native launcher.' }

    # No network, elevation, real app installation or credential access.
    & {
        $state = @{ installed = $false }
        $expectedArch = if ($arch -eq 'amd64') { 'x64' } else { 'arm64' }
        function Get-AppxPackage {
            param($Name)
            if ($state.installed) {
                [pscustomobject]@{ PackageFamilyName = 'OpenAI.Codex_2p2nqsd0c76g0'; SignatureKind = 'Store'; Status = 'Ok' }
            }
        }
        $mock = New-Item -ItemType Directory -Path (Join-Path $temp 'mock')
        $xml = '<Package><Identity Name="OpenAI.Codex" ProcessorArchitecture="' + $expectedArch + '" Publisher="CN=50BDFD77-8903-4850-9FFE-6E8522F64D5B"/></Package>'
        Set-Content -Encoding ASCII -LiteralPath (Join-Path $mock.FullName 'AppxManifest.xml') -Value $xml
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [IO.Compression.ZipFile]::CreateFromDirectory($mock.FullName, (Join-Path $bin.FullName "ChatGPT-$expectedArch.msix"))
        $log = Join-Path $bin.FullName 'downloads.txt'
        function Invoke-WebRequest { throw 'Downloads must use the verified helper.' }
        function Add-AppxPackage {
            param($Path)
            if ($Path -ne [IO.File]::ReadAllLines($log)[0] -or !(Test-Path -LiteralPath $Path)) { throw 'Unexpected MSIX.' }
            $state.path = $Path
            $state.installed = $true
            [IO.File]::WriteAllText((Join-Path $bin.FullName 'registered'), 'ok')
        }
        function Start-Process { throw 'Unexpected process or elevation.' }
        $entry = Join-Path $fixture 'install-windows.ps1'
        $savedLocal = $env:LOCALAPPDATA
        $savedRoute = $env:AIBJ_TEST_ROUTE
        try {
            $env:LOCALAPPDATA = $temp
            $state.installed = $true
            foreach ($result in 'manual','repair','conflict') {
                $env:AIBJ_TEST_ROUTE = $result
                $detected = & $entry -Action detect
                if ($LASTEXITCODE -ne 0 -or $detected -cne $result) { throw 'Wrong detection result.' }
                & $entry -Yes
                if ($LASTEXITCODE -ne 1) { throw 'Unconfirmed change was allowed.' }
            }
            & $entry -Reconfigure
            if ($LASTEXITCODE -ne 1 -or (Test-Path -LiteralPath (Join-Path $temp 'AIBJ'))) { throw 'Conflict changed the installation.' }
            $env:AIBJ_TEST_ROUTE = 'manual'
            $receipt = & $entry -Reconfigure
            if ($LASTEXITCODE -ne 0 -or $receipt -ne 'repair confirmed') { throw 'Repair option did not reach the installed helper.' }
        } finally {
            $env:LOCALAPPDATA = $savedLocal
            $env:AIBJ_TEST_ROUTE = $savedRoute
            $state.installed = $false
        }
        foreach ($attempt in 1,2) {
            & (Join-Path $fixture 'install-windows.ps1')
            if ($LASTEXITCODE -ne 0 -or !$state.installed -or [IO.File]::ReadAllLines($log).Length -ne 1 -or (Test-Path -LiteralPath $state.path)) {
                throw 'Direct MSIX install, repeat detection or staging cleanup failed.'
            }
            if ([IO.File]::ReadAllLines((Join-Path $bin.FullName 'prompts.txt')).Length -ne 1) { throw 'Expected one cleanup prompt after registration.' }
        }
    }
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
