#requires -Version 5.1
<#
.SYNOPSIS
Offline release-installer fixtures. Run with Windows PowerShell 5.1 or pwsh.
.EXAMPLE
.\scripts\test_install.ps1 -ReleaseDir dist -ReleaseVersion v1.2.3
.NOTES
Uses real ZIP/checksum/file transactions. Fixtures isolate HTTP, user PATH and
font state, and substitute native version execution/platform detection only
where required. No test hooks exist in the production installer. Native Windows
checks additionally compile and execute a small --version fixture and exercise a
locked target; they do not need Go, Zig, administrator rights, or Pester.
#>
[CmdletBinding()]
param(
    [string] $ReleaseDir,
    [string] $ReleaseVersion
)

$ErrorActionPreference = 'Stop'
$installer = Join-Path (Split-Path $PSScriptRoot -Parent) 'install.ps1'
$nativeWindows = [Environment]::OSVersion.Platform -eq [PlatformID]::Win32NT
if ([bool] $ReleaseDir -ne [bool] $ReleaseVersion) { throw 'Real-release smoke acceptance needs both -ReleaseDir and -ReleaseVersion.' }
if ($ReleaseDir -and -not $nativeWindows) { throw 'Real Windows release acceptance must run natively on Windows, not on Linux or WSL.' }
$root = Join-Path ([IO.Path]::GetTempPath()) ('crude-installer-tests-' + [Guid]::NewGuid().ToString('N'))
[void] [IO.Directory]::CreateDirectory($root)
$originalProcessPath = $env:Path
$originalLocalAppData = $env:LOCALAPPDATA
$script:passed = 0
$script:failed = 0

function Assert-Equal($Actual, $Expected, [string] $Message) {
    if ($Actual -cne $Expected) { throw "$Message (expected '$Expected', got '$Actual')" }
}

function Assert-True($Condition, [string] $Message) {
    if (-not $Condition) { throw $Message }
}

function Assert-Fails([scriptblock] $Action, [string] $Pattern) {
    try { & $Action } catch {
        if ($_.Exception.Message -notmatch $Pattern) { throw "Wrong failure (expected '$Pattern'): $($_.Exception.Message)" }
        return
    }
    throw "Expected failure matching '$Pattern', but the operation succeeded."
}

function Get-TestHash([string] $Path) {
    # Some Windows PowerShell 5.1 installations have no Get-FileHash, so hash
    # through the runtime exactly as the installer does.
    $stream = [IO.File]::Open($Path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    try {
        $sha = [System.Security.Cryptography.SHA256]::Create()
        try { return ([BitConverter]::ToString($sha.ComputeHash($stream)) -replace '-', '') }
        finally { $sha.Dispose() }
    } finally { $stream.Dispose() }
}

function ConvertTo-ChildText {
    # Windows PowerShell wraps each native stderr line in an ErrorRecord and
    # formats it with this script's own position. Keep the line the child
    # wrote, so the checks see what a person at the child's console sees.
    process {
        if ($_ -is [Management.Automation.ErrorRecord]) { $_.Exception.Message } else { $_ }
    }
}

function Invoke-TestChild([string] $Shell, [string] $Probe) {
    # Capture the child without letting its intentional failure abort tests.
    $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($Probe))
    $savedPreference = $ErrorActionPreference
    try {
        $ErrorActionPreference = 'Continue'
        return (& $Shell -NoLogo -NoProfile -NonInteractive -EncodedCommand $encoded 2>&1 | ConvertTo-ChildText | Out-String)
    } finally { $ErrorActionPreference = $savedPreference }
}

function Assert-PlainFailure([string] $Output) {
    # A failure is one plain sentence with its next step. PowerShell error
    # records add the installer's source line and record fields.
    foreach ($noise in @('At line:', 'CategoryInfo', 'FullyQualifiedErrorId', 'Line \|', 'Exception calling')) {
        Assert-True ($Output -notmatch $noise) "A failure must not show '$noise': $Output"
    }
}

function Test-Case([string] $Name, [scriptblock] $Action) {
    try {
        & $Action
        $script:passed++
        Write-Host "PASS $Name"
    } catch {
        $script:failed++
        Write-Host "FAIL $Name`: $($_.Exception.Message)"
        Write-Host $_.ScriptStackTrace
    }
}

function New-TestZip([string] $Path, [object[]] $Entries) {
    # Windows PowerShell 5.1 does not autoload enum types from FileSystem's
    # referenced assembly before binding the Open overload.
    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zip = [IO.Compression.ZipFile]::Open($Path, [IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($item in $Entries) {
            $entry = $zip.CreateEntry($item.Name)
            if ($item.Mode) { $entry.ExternalAttributes = [int] $item.Mode }
            if ($item.Name.EndsWith('/')) { continue }
            $stream = $entry.Open()
            try {
                $bytes = [Text.Encoding]::UTF8.GetBytes($item.Value)
                $stream.Write($bytes, 0, $bytes.Length)
            } finally { $stream.Dispose() }
        }
    } finally { $zip.Dispose() }
}

function New-Fixture([string] $Tag = 'v1.2.3', [string] $Repository = 'opencrude/crude', [object[]] $ExtraEntries = @()) {
    $directory = Join-Path $root ([Guid]::NewGuid().ToString('N'))
    [void] [IO.Directory]::CreateDirectory($directory)
    $asset = "crude_${Tag}_windows_amd64.zip"
    $entries = @(
        @{ Name = 'crude.exe'; Value = "fixture executable $Tag" },
        @{ Name = 'LICENSE-MIT'; Value = "MIT license $Tag" },
        @{ Name = 'LICENSE-APACHE'; Value = "Apache license $Tag" },
        @{ Name = 'README.md'; Value = "Readme $Tag" },
        @{ Name = 'licenses/'; Value = '' },
        @{ Name = 'licenses/third-party/NOTICE.txt'; Value = "third-party notice $Tag" },
        @{ Name = 'fonts/'; Value = '' },
        @{ Name = 'fonts/CrudeRTL-Regular.ttf'; Value = "rtl font $Tag" },
        @{ Name = 'fonts/LICENSE-DejaVu'; Value = 'DejaVu license' },
        @{ Name = 'fonts/LICENSE-Vazir-Code'; Value = 'Vazir Code license' }
    ) + $ExtraEntries
    $archive = Join-Path $directory $asset
    New-TestZip $archive $entries
    $hash = (Get-TestHash $archive).ToLowerInvariant()
    [IO.File]::WriteAllText((Join-Path $directory 'SHA256SUMS'), "$hash  $asset`n")
    $baseUrl = "https://github.com/$Repository/releases/download/$Tag"
    $metadata = @{
        tag_name = $Tag; draft = $false; prerelease = $Tag.Contains('-')
        assets = @(
            @{ name = $asset; browser_download_url = "$baseUrl/$asset"; url = "https://api.github.com/repos/$Repository/releases/assets/1001" },
            @{ name = 'SHA256SUMS'; browser_download_url = "$baseUrl/SHA256SUMS"; url = "https://api.github.com/repos/$Repository/releases/assets/1002" }
        )
    }
    [IO.File]::WriteAllText((Join-Path $directory 'release.json'), ($metadata | ConvertTo-Json -Depth 5))
    return [pscustomobject] @{
        Tag = $Tag; Repository = $Repository; Directory = $directory; Asset = $asset
        Archive = $archive; Metadata = $metadata
        VersionOutput = "crude $Tag (0123456789abcdef0123456789abcdef01234567; 2026-10-18T12:00:00Z; windows/amd64)`n"
    }
}

function Save-FixtureMetadata($Fixture) {
    [IO.File]::WriteAllText((Join-Path $Fixture.Directory 'release.json'), ($Fixture.Metadata | ConvertTo-Json -Depth 5))
}

# Each fixture gets a new scope so production functions are restored between
# cases. All mocked storage lives under $root or in this process's variables.
function Invoke-InstallFixture($Fixture, [scriptblock] $Action) {
    . $installer
    $fixtureState = [pscustomobject] @{
        Fixture = $Fixture; Calls = New-Object 'System.Collections.Generic.List[string]'
        Attempts = 0; DownloadsFail = $false; TransientFailures = 0; ProbeCalls = 0
        UserPath = 'C:\Existing User Tools;%USERPROFILE%\custom'; UserWrites = 0
        PathWriteFailure = $false; FailAfterPathWrite = $false
        GitShell = 'C:\Fixture\Git\bin\bash.exe'; GitPackage = $null; GitShaMismatch = $false
        GitDownloadsFail = $false; GitTransientFailures = 0; GitExpandFails = $false; GitUnpackCalls = 0
        PrimaryDownloadsFail = $false; ApiDownloadsFail = $false
        FontPresent = $true; FontRegistrations = 0
        RegisteredFolder = $null; RegisteredNames = @(); FontRtlPresent = $false; FontRtlLoads = $false
        Terminal = $null
    }
    $install = Join-Path $Fixture.Directory 'install with spaces'
    Assert-True (-not (Test-Path -LiteralPath $install)) 'Each fixture needs an unused install folder'
    $fixtureState.Terminal = Join-Path $Fixture.Directory 'WindowsApps\wt.exe'
    [void] [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($fixtureState.Terminal))
    [IO.File]::WriteAllText($fixtureState.Terminal, 'terminal')
    $savedPath = $env:Path
    $savedLocalAppData = $env:LOCALAPPDATA
    $savedAppData = $env:APPDATA
    $oldFontKey = $script:CrudeFontKey
    $fontKey = 'Software\CrudeInstallerFonts-' + [Guid]::NewGuid().ToString('N')
    $script:CrudeFontKey = $fontKey
    $env:Path = 'C:\Windows\system32;C:\Machine Tools;C:\Existing User Tools'
    $env:LOCALAPPDATA = Join-Path $Fixture.Directory 'profile'
    $env:APPDATA = Join-Path $Fixture.Directory 'appdata'
    function Assert-CrudePlatform { }
    function Assert-CrudeUserSession { }
    function Get-CrudeSetupStatus { return [pscustomobject] @{ WindowsTerminal = $false; FontPresent = $false; FontsKnown = $false } }
    function Invoke-CrudeDownloadAttempt([Uri] $Uri, [string] $Destination, [long] $MaximumBytes, [int] $TimeoutSeconds = 120) {
        $fixtureState.Attempts++
        $url = $Uri.AbsoluteUri
        # Uri escapes spaces only in local fixture paths, never in public URLs.
        $fixtureState.Calls.Add($url)
        if ($fixtureState.DownloadsFail -or $fixtureState.TransientFailures -gt 0) {
            $fixtureState.TransientFailures--
            [IO.File]::WriteAllText($Destination, 'incomplete response')
            throw 'fixture network failure'
        }
        $fixture = $fixtureState.Fixture
        if ($fixtureState.PrimaryDownloadsFail -and $url -like '*github.com/*/releases/download/*') {
            throw 'fixture public download path unavailable'
        }
        if ($fixtureState.ApiDownloadsFail -and $url -like 'https://api.github.com/*/releases/assets/*') {
            throw 'fixture API asset path unavailable'
        }
        $api = "https://api.github.com/repos/$($fixture.Repository)/releases/"
        $download = "https://github.com/$($fixture.Repository)/releases/download/$($fixture.Tag)/"
        if ($url -ceq ($api + 'latest') -or $url -ceq ($api + 'tags/' + $fixture.Tag)) { $name = 'release.json' }
        elseif ($url -ceq ($download + 'SHA256SUMS')) { $name = 'SHA256SUMS' }
        elseif ($url -ceq ($download + $fixture.Asset)) { $name = $fixture.Asset }
        elseif ($url -ceq ($api + 'assets/1002')) { $name = 'SHA256SUMS' }
        elseif ($url -ceq ($api + 'assets/1001')) { $name = $fixture.Asset }
        elseif ($url -like 'https://github.com/git-for-windows/git/*' -or $url -like 'https://api.github.com/repos/git-for-windows/git/*') {
            if ($fixtureState.GitDownloadsFail -or $fixtureState.GitTransientFailures -gt 0) {
                $fixtureState.GitTransientFailures--
                [IO.File]::WriteAllText($Destination, 'incomplete response')
                throw 'fixture Git Shell network failure'
            }
            if (-not $fixtureState.GitPackage) { throw "Unexpected fixture URL: $url" }
            [IO.File]::Copy($fixtureState.GitPackage, $Destination, $true)
            return
        }
        else { throw "Unexpected fixture URL: $url" }
        $source = Join-Path $fixture.Directory $name
        if ((Get-Item -LiteralPath $source).Length -gt $MaximumBytes) { throw 'fixture response exceeds byte limit' }
        [IO.File]::Copy($source, $Destination, $true)
    }
    function Start-Sleep { param($Seconds) }
    function Get-CrudeGitShell { return $fixtureState.GitShell }
    $realGitPaths = ${function:Get-CrudeGitPaths}
    function Get-CrudeGitPaths {
        $paths = & $realGitPaths
        if ($fixtureState.GitPackage) {
            $paths.Asset = 'PortableGit-fixture.7z.exe'
            $paths.Sha256 = if ($fixtureState.GitShaMismatch) { '0' * 64 } else { (Get-TestHash $fixtureState.GitPackage).ToLowerInvariant() }
        }
        return $paths
    }
    function Expand-CrudeGitShell([string] $Setup, [string] $Destination) {
        $fixtureState.GitUnpackCalls++
        if ($fixtureState.GitExpandFails) { throw 'fixture Git Shell package could not unpack' }
        [void] [IO.Directory]::CreateDirectory((Join-Path $Destination 'bin'))
        [IO.File]::WriteAllText((Join-Path $Destination 'bin\bash.exe'), 'fixture bash')
    }
    # The window opens in the terminal Windows already provides. The fixture
    # stands in for its installed path and for the face Windows can draw.
    function Get-CrudeWindowsTerminal { return $fixtureState.Terminal }
    function Assert-CrudeGitShell([string] $Bash) {
        Assert-True ([IO.File]::Exists($Bash)) 'A verified Git Shell must hold bin\bash.exe'
    }
    function Get-CrudeCandidateVersion([string] $Executable) {
        $fixtureState.ProbeCalls++
        Assert-Equal ([IO.File]::ReadAllText($Executable)) "fixture executable $($fixtureState.Fixture.Tag)" 'The verified candidate must be the extracted archive executable'
        return $fixtureState.Fixture.VersionOutput
    }
    # A font this machine already has needs no file, no value and no download.
    function Test-CrudeFontAvailable($Paths) { return $fixtureState.FontPresent }
    function Get-CrudeFontFamily([string[]] $Families) {
        if ($fixtureState.FontPresent -and $Families -contains 'JetBrainsMono NF') { return [pscustomobject] @{ Known = $true; Name = 'JetBrainsMono NF' } }
        if ($fixtureState.FontRtlPresent -and $Families -contains 'Crude RTL') {
            return [pscustomobject] @{ Known = $true; Name = 'Crude RTL' }
        }
        return [pscustomobject] @{ Known = $true; Name = $null }
    }
    function Add-CrudeFontRegistration([string] $Folder, [string[]] $Names = $null) {
        $fixtureState.FontRegistrations++
        $fixtureState.RegisteredFolder = $Folder
        $fixtureState.RegisteredNames = @($Names)
        return 1
    }
    function Add-CrudeFontResource([string] $Path) {
        return ([IO.Path]::GetFileName($Path) -like 'CrudeRTL-*.ttf' -and ($fixtureState.FontRtlLoads -or $fixtureState.FontRtlPresent))
    }
    function Get-CrudeUserPath { return $fixtureState.UserPath }
    function Get-CrudeUserPathKind { return [Microsoft.Win32.RegistryValueKind]::ExpandString }
    function Set-CrudeUserPath([AllowNull()] [string] $Value, [Microsoft.Win32.RegistryValueKind] $Kind) {
        Assert-Equal $Kind ([Microsoft.Win32.RegistryValueKind]::ExpandString) 'User PATH update must preserve its original expandable registry value kind'
        $fixtureState.UserWrites++
        if ($fixtureState.PathWriteFailure) { throw 'fixture user PATH access denied' }
        $fixtureState.UserPath = $Value
        if ($fixtureState.FailAfterPathWrite) { $fixtureState.FailAfterPathWrite = $false; throw 'fixture error after user PATH write' }
    }
    try { . $Action } finally {
        $env:Path = $savedPath
        $env:LOCALAPPDATA = $savedLocalAppData
        $env:APPDATA = $savedAppData
        $script:CrudeFontKey = $oldFontKey
        [Microsoft.Win32.Registry]::CurrentUser.DeleteSubKeyTree($fontKey, $false)
    }
}

function Assert-NoStaging([string] $InstallDir) {
    Assert-Equal @([IO.Directory]::GetDirectories($InstallDir, '.crude-install-*')).Count 0 'Installer staging directories must be removed'
}

function Test-RealRelease([string] $Directory, [string] $Tag) {
    . $installer
    Assert-CrudeVersion $Tag
    $directory = (Resolve-Path -LiteralPath $Directory).Path
    $fixture = New-Fixture -Tag $Tag
    [IO.File]::Copy((Join-Path $directory $fixture.Asset), $fixture.Archive, $true)
    [IO.File]::Copy((Join-Path $directory 'SHA256SUMS'), (Join-Path $fixture.Directory 'SHA256SUMS'), $true)
    $install = Join-Path $fixture.Directory 'real release install'
    # Exercise the native load for the actual packaged faces. Track only this
    # fixture's references, and do not broadcast a desktop font change for it.
    $loadedFonts = New-Object 'System.Collections.Generic.List[string]'
    $loadFont = ${function:Add-CrudeFontResource}
    function Add-CrudeFontResource([string] $Path) {
        if (-not (& $loadFont $Path)) { return $false }
        $loadedFonts.Add($Path)
        return $true
    }
    function Publish-CrudeFontChange { }
    function Invoke-CrudeDownloadAttempt([Uri] $Uri, [string] $Destination, [long] $MaximumBytes, [int] $TimeoutSeconds = 120) {
        $url = $Uri.AbsoluteUri
        switch -CaseSensitive ($url) {
            "https://api.github.com/repos/opencrude/crude/releases/tags/$Tag" { $name = 'release.json' }
            "https://github.com/opencrude/crude/releases/download/$Tag/SHA256SUMS" { $name = 'SHA256SUMS' }
            "https://github.com/opencrude/crude/releases/download/$Tag/$($fixture.Asset)" { $name = $fixture.Asset }
            default { throw "Unexpected real-release fixture request: $url" }
        }
        $source = Join-Path $fixture.Directory $name
        Assert-True ((Get-Item -LiteralPath $source).Length -le $MaximumBytes) 'Release fixture must respect download limits'
        [IO.File]::Copy($source, $Destination, $true)
    }
    $fontSteps = New-Object 'System.Collections.Generic.List[string]'
    $writeStep = ${function:Write-CrudeStep}
    function Write-CrudeStep([string] $Mark, [string] $Name, [string] $Detail) {
        if ($Name -eq 'Font') { $fontSteps.Add($Detail) }
        & $writeStep $Mark $Name $Detail
    }
    $oldUser = Get-CrudeUserPath
    $oldMachine = [Environment]::GetEnvironmentVariable('Path', [EnvironmentVariableTarget]::Machine)
    $oldProcess = $env:Path
    $oldCrudeHome = $env:CRUDE_HOME
    $oldLocalAppData = $env:LOCALAPPDATA
    $oldFontKey = $script:CrudeFontKey
    $fontKey = 'Software\CrudeInstallerFonts-' + [Guid]::NewGuid().ToString('N')
    $env:CRUDE_HOME = Join-Path $fixture.Directory 'isolated profile'
    $env:LOCALAPPDATA = Join-Path $fixture.Directory 'isolated local app data'
    $script:CrudeFontKey = $fontKey
    try {
        [void] [IO.Directory]::CreateDirectory((Join-Path $env:CRUDE_HOME '.crude'))
        $marker = Join-Path $env:CRUDE_HOME '.crude/preserved.txt'
        [IO.File]::WriteAllText($marker, 'application data must survive install/update')
        Install-Crude -Yes -NoGui -Version $Tag -InstallDir $install -NoPath
        Assert-True ($fontSteps.Count -eq 1 -and $fontSteps[0] -eq 'Crude RTL is installed for right-to-left text') 'The first install must confirm font activation without a repeat'
        $binary = Join-Path $install 'crude.exe'
        $version = Get-CrudeCandidateVersion $binary
        Assert-True ($version -cmatch ('\Acrude ' + [Regex]::Escape($Tag) + ' \([a-f0-9]{40}; [0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z; windows/amd64\)\r?\n?\z')) 'Installed real release must report the requested version and native platform'
        foreach ($required in @('LICENSE-APACHE', 'LICENSE-MIT', 'README.md')) {
            Assert-True ([IO.File]::Exists((Join-Path $install $required))) "Real release must install '$required'"
        }
        Assert-True ([IO.Directory]::GetFiles((Join-Path $install 'licenses'), '*', [IO.SearchOption]::AllDirectories).Length -gt 0) 'Real release must install third-party notices'
        $installedHash = Get-TestHash $binary
        $sentinelTime = [DateTime]::UtcNow.AddDays(-2)
        [IO.File]::SetLastWriteTimeUtc($binary, $sentinelTime)
        Install-Crude -Yes -NoGui -Version $Tag -InstallDir $install -NoPath
        Assert-Equal (Get-Item -LiteralPath $binary).LastWriteTimeUtc $sentinelTime 'Identical real release must not replace installed executable'
        Assert-Equal (Get-TestHash $binary) $installedHash 'Repeat installation must preserve verified executable bytes'
        Assert-Equal (Get-CrudeUserPath) $oldUser 'Real-release NoPath must not persist user PATH'
        Assert-Equal ([Environment]::GetEnvironmentVariable('Path', [EnvironmentVariableTarget]::Machine)) $oldMachine 'Real-release installation must not change machine PATH'
        Assert-Equal $env:Path $oldProcess 'Real-release NoPath must not change process PATH'
        Assert-Equal ([IO.File]::ReadAllText($marker)) 'application data must survive install/update' 'Real-release installation must not touch Crude application data'
        $registered = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($fontKey)
        Assert-True ($null -ne $registered) 'NoGui must register the packaged Crude RTL fonts'
        try {
            foreach ($face in @('CrudeRTL-Regular', 'CrudeRTL-Bold')) {
                $font = $registered.GetValue("$face (TrueType)")
                Assert-Equal ([IO.Path]::GetDirectoryName($font)) (Join-Path $env:LOCALAPPDATA 'Microsoft\Windows\Fonts') 'Crude RTL registration must point to the user fonts folder'
                Assert-Equal (Get-TestHash $font) (Get-TestHash (Join-Path $PSScriptRoot "../assets/fonts/$face.ttf")) 'Installed Crude RTL face must match the release source'
            }
        } finally { $registered.Dispose() }
        Assert-NoStaging $install
    } finally {
        foreach ($font in $loadedFonts) { Remove-CrudeFontResource $font }
        $env:CRUDE_HOME = $oldCrudeHome
        $env:LOCALAPPDATA = $oldLocalAppData
        $script:CrudeFontKey = $oldFontKey
        [Microsoft.Win32.Registry]::CurrentUser.DeleteSubKeyTree($fontKey, $false)
    }
}

try {
    Test-Case 'public installer parameters' {
        $parseErrors = $null
        $ast = [Management.Automation.Language.Parser]::ParseFile($installer, [ref] $null, [ref] $parseErrors)
        Assert-Equal @($parseErrors).Count 0 'PowerShell source must parse'
        $names = @($ast.ParamBlock.Parameters | ForEach-Object { $_.Name.VariablePath.UserPath })
        Assert-Equal ($names -join ',') 'Version,Repository,InstallDir,NoPath,Yes,Gui,NoGui,Stop,NoStop,From' 'No HTTP or checksum bypass parameters are exposed; -From still checks SHA256SUMS'
        Assert-True (-not (Test-Path -LiteralPath (Join-Path (Split-Path $installer -Parent) 'install.bat'))) 'The installer is one script; no batch wrapper is shipped'
    }

    # Hosted Windows runners can be elevated. Exercise the real check first,
    # then model both token states for the offline user-only fixtures. Only
    # the OS role query is substituted; the refusal and the download stay real.
    $siteCommand = Join-Path (Split-Path $PSScriptRoot -Parent) 'site/windows.ps1'
    $latestInstaller = 'https://github.com/opencrude/crude/releases/latest/download/install.ps1'
    if ($nativeWindows) {
        $roleQuery = '$principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)'
        $elevated = ([Security.Principal.WindowsPrincipal] [Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
        Test-Case 'the installer checks the current Windows token' {
            . $installer
            if ($elevated) { Assert-Fails { Assert-CrudeUserSession } 'without Run as administrator' }
            else { Assert-CrudeUserSession }
        }
        Test-Case 'an administrator window stops before download or installation' {
            $reason = 'without Run as administrator'
            function Invoke-WebRequest { throw 'Unexpected installer download' }
            foreach ($source in @($siteCommand, $installer)) {
                $scriptText = [IO.File]::ReadAllText($source)
                Assert-True ($scriptText.Contains($roleQuery)) 'The Windows user check is missing'
                $admin = [scriptblock]::Create($scriptText.Replace($roleQuery, '$true'))
                if ($source -eq $siteCommand) {
                    $result = & $admin 6>&1 | Out-String
                    Assert-True ($result -match $reason -and $LASTEXITCODE -eq 1) 'The site command must refuse elevation'
                } else {
                    . $admin
                    Assert-Fails { Install-Crude -Yes -NoGui -InstallDir (Join-Path $root 'admin') } $reason
                    Assert-True (-not (Test-Path -LiteralPath (Join-Path $root 'admin'))) 'An elevated run created installer state'
                }
            }
        }
        if ($elevated) {
            foreach ($source in @($siteCommand, $installer)) {
                $fixturePath = Join-Path $root ([IO.Path]::GetFileName($source))
                [IO.File]::WriteAllText($fixturePath, [IO.File]::ReadAllText($source).Replace($roleQuery, '$false'))
                if ($source -eq $siteCommand) { $siteCommand = $fixturePath } else { $installer = $fixturePath }
            }
        }
    }

    Test-Case 'the site command runs the complete latest installer with its options' {
        $stub = [IO.File]::ReadAllText($siteCommand)
        Assert-True ($stub -cnotmatch '[^\x00-\x7F]') 'Windows PowerShell 5.1 decodes the served command as Latin-1, so it must stay ASCII'
        $mark = [string] [char] 0x00B7
        $text = 'param([switch] $Yes, [string] $Version) "ran Yes=$Yes Version=$Version mark=' + $mark + '"'
        $served = [byte[]] ([Text.Encoding]::UTF8.GetPreamble() + [Text.Encoding]::UTF8.GetBytes($text))
        $script:siteRequests = New-Object 'System.Collections.Generic.List[string]'
        function Invoke-WebRequest {
            [CmdletBinding()]
            param([string] $Uri, [switch] $UseBasicParsing, [int] $TimeoutSec)
            $script:siteRequests.Add($Uri)
            return [pscustomobject] @{ RawContentStream = New-Object IO.MemoryStream (, $served) }
        }
        Assert-Equal (Invoke-Expression $stub) "ran Yes=False Version= mark=$mark" 'irm | iex must run the latest installer, decoded as UTF-8'
        Assert-Equal (& ([scriptblock]::Create($stub)) -Yes -Version v1.2.3) "ran Yes=True Version=v1.2.3 mark=$mark" 'Options must reach the installer'
        Assert-Equal ($script:siteRequests -join ' ') "$latestInstaller $latestInstaller" 'Each run must download the installer of the latest release once'
    }

    Test-Case 'the site command tries a failed download three times, then states the next step' {
        $shell = (Get-Process -Id $PID).Path
        # The child types the site command at a prompt, like irm ... | iex.
        $probe = @"
`$attempts = 0
function Invoke-WebRequest {
    [CmdletBinding()]
    param([string] `$Uri, [switch] `$UseBasicParsing, [int] `$TimeoutSec)
    `$script:attempts++
    throw 'The network is down.'
}
function Start-Sleep { param(`$Seconds) }
Invoke-Expression ([IO.File]::ReadAllText('$siteCommand'))
"attempts=`$attempts exit=`$LASTEXITCODE"
'window still open'
"@
        $output = Invoke-TestChild $shell $probe
        Assert-True ($output -match 'Could not download the Crude installer\. Check your connection to GitHub, then run the install command again\.') "A failed download must state the next step: $output"
        Assert-True ($output -match 'attempts=3 exit=1') "A failed download must be tried three times and set the exit code: $output"
        Assert-True ($output -match 'window still open') "A failed download must not close the PowerShell window: $output"
        Assert-PlainFailure $output
    }

    Test-Case 'a failed piped installation keeps the PowerShell window open' {
        $shell = (Get-Process -Id $PID).Path
        $destination = Join-Path $root 'piped-failure'
        # The child runs the site command as typed text, like irm ... | iex at
        # a prompt: exit there would end the whole PowerShell process.
        $probe = @"
function Invoke-WebRequest {
    [CmdletBinding()]
    param([string] `$Uri, [switch] `$UseBasicParsing, [int] `$TimeoutSec)
    [pscustomobject] @{ RawContentStream = New-Object IO.MemoryStream (, [IO.File]::ReadAllBytes('$installer')) }
}
# A strict caller must not change how the installer runs.
Set-StrictMode -Version Latest
& ([scriptblock]::Create([IO.File]::ReadAllText('$siteCommand'))) -InstallDir '$destination' -Version 'not-a-version'
"exit=`$LASTEXITCODE"
'window still open'
"@
        $output = Invoke-TestChild $shell $probe
        Assert-True ($output -match 'Crude installation failed: Invalid version') "A failed piped installation must report its error: $output"
        Assert-True ($output -match 'exit=1') "A failed piped installation must set the exit code: $output"
        Assert-True ($output -match 'window still open') "A failed piped installation must not close the PowerShell window: $output"
        Assert-PlainFailure $output
        Assert-True (-not [IO.Directory]::Exists($destination)) 'A rejected version must not create state'
    }

    Test-Case 'a Constrained Language window states what blocks the install and changes nothing' {
        # Smart App Control and App Control policies run an interactive
        # PowerShell window in Constrained Language mode. The child switches
        # itself into that mode, then runs the site command as typed text,
        # like irm ... | iex, and the installer as a downloaded script file.
        # The mode blocks [scriptblock]::Create, so the file is run directly.
        $shell = (Get-Process -Id $PID).Path
        $destination = Join-Path $root 'constrained-language'
        $probe = @"
`$site = [IO.File]::ReadAllText('$siteCommand')
function Invoke-WebRequest { throw 'The constrained window must not download anything.' }
`$ExecutionContext.SessionState.LanguageMode = 'ConstrainedLanguage'
Invoke-Expression `$site
"site exit=`$LASTEXITCODE"
& '$installer' -InstallDir '$destination' -Yes
"installer exit=`$LASTEXITCODE"
'window still open'
"@
        $output = Invoke-TestChild $shell $probe
        $stated = [regex]::Matches($output, 'Crude cannot be installed from this PowerShell window\. (Smart App Control is on|An App Control policy limits programs)').Count
        Assert-Equal -Actual $stated -Expected 2 -Message "Both the site command and the installer must state the blocker: $output"
        Assert-True ($output -match 'site exit=1') "The site command must set the exit code: $output"
        Assert-True ($output -match 'installer exit=1') "The installer must set the exit code: $output"
        Assert-True ($output -match 'window still open') "The window must stay open: $output"
        Assert-True ($output -notmatch 'connection|network') "A policy block must not be reported as a network problem: $output"
        Assert-PlainFailure $output
        Assert-True (-not [IO.Directory]::Exists($destination)) 'A blocked window must not create state'
    }

    Test-Case 'a crude.exe that Windows does not start is reported plainly with its cause' {
        # The real probe starts the downloaded file. Text is not a program, so
        # Windows refuses to start it, as a blocking policy does.
        $probeDir = Join-Path $root 'blocked-candidate'
        [void] [IO.Directory]::CreateDirectory($probeDir)
        $probeFile = Join-Path $probeDir 'crude.exe'
        [IO.File]::WriteAllText($probeFile, 'not a program')
        $reason = & {
            . $installer
            try { [void] (Get-CrudeCandidateVersion $probeFile); return '' } catch { return $_.Exception.Message }
        }
        Assert-True ($reason -match '^Windows did not let the new crude\.exe start \(') "The refusal must name the program and the cause: $reason"
        # Not a program is not a policy block: the next step is a new download.
        Assert-True ($reason -match 'The download may be damaged\. Run the install command again\.') "The refusal must give the next step for its cause: $reason"
        Assert-True ($reason -notmatch 'Smart App Control|App Control policy') "A damaged file must not be blamed on a policy: $reason"
        Assert-True ($reason -notmatch 'Exception calling') "The refusal must not show the .NET call: $reason"
    }

    Test-Case 'an unexpected installer error keeps its details in a log for a bug report' {
        Invoke-InstallFixture (New-Fixture) {
            $log = Join-Path ([IO.Path]::GetTempPath()) 'crude-install-error.log'
            if ([IO.File]::Exists($log)) { [IO.File]::Delete($log) }
            # A missing value, called like an object: the defect class behind
            # "You cannot call a method on a null-valued expression".
            function Confirm-CrudeWindow { $missing = $null; return $missing.Trim() }
            $reason = $null
            try { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } catch { $reason = $_.Exception.Message }
            Assert-True ($reason -match 'unexpected error') "An unexpected error must be named as one: $reason"
            Assert-True ($reason -match [regex]::Escape($log)) "The message must name the log: $reason"
            Assert-True ([IO.File]::Exists($log)) 'The log must exist'
            $text = [IO.File]::ReadAllText($log)
            Assert-True ($text -match 'Stack:' -and $text -match 'Confirm-CrudeWindow') "The log must hold the failing position: $text"
            Assert-True ($reason -match 'Nothing was changed') "An early failure must say that nothing changed: $reason"
            [IO.File]::Delete($log)
        }
    }

    Test-Case 'a caller in strict mode installs like any other caller' {
        Invoke-InstallFixture (New-Fixture) {
            # Profiles and modules can turn strict mode on for the whole
            # session, and a piped run inherits it.
            Set-StrictMode -Version Latest
            Install-Crude -Yes -Gui -InstallDir $install -NoPath
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'A strict caller must get the release'
            Assert-NoStaging $install
        }
    }

    Test-Case 'release files from a folder need no download and keep the checksum' {
        Invoke-InstallFixture (New-Fixture) {
            $fixture = $fixtureState.Fixture
            $fixtureState.DownloadsFail = $true
            Install-Crude -Yes -NoGui -InstallDir $install -NoPath -Version $fixture.Tag -From $fixture.Directory
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'The folder release must install'
            Assert-Equal $fixtureState.Attempts 0 'A folder release must not download'
            Assert-NoStaging $install
            Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath -From $fixture.Directory } '-From needs -Version'
            [IO.File]::WriteAllText((Join-Path $fixture.Directory 'SHA256SUMS'), ('0' * 64) + "  $($fixture.Asset)`n")
            Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath -Version $fixture.Tag -From $fixture.Directory } 'checksum|SHA-256|does not match'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'A bad checksum changes nothing'
        }
    }

    Test-Case 'release lookup failure names the version and tells the user where to check' {
        Invoke-InstallFixture (New-Fixture) {
            function Get-CrudeDownload { throw 'fixture connection closed' }
            Assert-Fails {
                Install-Crude -Yes -NoGui -InstallDir $install -NoPath -Version $fixture.Tag
            } "Could not read release '$($fixture.Tag)' for 'opencrude/crude'\. Check its Releases page on GitHub\."
            Assert-True (-not [IO.File]::Exists((Join-Path $install 'crude.exe'))) 'A failed release lookup must not install a program'
        }
    }

    Test-Case 'noninteractive installation and update never require -Yes' {
        Invoke-InstallFixture (New-Fixture) {
            function Test-CrudeInteractive { return $false }
            function Read-Host { throw 'Noninteractive installation must never prompt' }
            $output = ((Install-Crude -NoGui -InstallDir $install -NoPath *>&1 | ForEach-Object { $_.ToString() }) -join "`n")
            Assert-True ($output -match 'active development') 'An unattended install must still show the warning'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'An unattended install must not need -Yes'
            $fixtureState.Fixture = New-Fixture -Tag v2.3.4
            Install-Crude -NoGui -InstallDir $install -NoPath
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v2.3.4' 'An unattended update must not need -Yes'
        }
    }

    Test-Case 'interactive consent asks once and accepts y or yes in any letter case' {
        Invoke-InstallFixture (New-Fixture) {
            function Test-CrudeInteractive { return $true }
            $answer = 'no'
            function Read-Host { return $answer }
            foreach ($decline in @('no', 'N', 'nope', '')) {
                $answer = $decline
                Assert-Fails { Install-Crude -InstallDir $install -NoPath } 'did not accept the warning'
            }
            Assert-Equal $fixtureState.Attempts 0 'Rejected consent must not download'
            foreach ($accept in @('y', 'Y', 'yes', 'YES')) {
                $answer = $accept
                Install-Crude -InstallDir $install -NoPath
                Assert-True ([IO.File]::Exists((Join-Path $install 'crude.exe'))) "Answer '$accept' must permit interactive install"
                Remove-Item -LiteralPath $install -Recurse -Force
            }
        }
    }

    Test-Case 'reporting is short, states each step and the next command, and changes no setting' {
        Invoke-InstallFixture (New-Fixture) {
            $output = ((Install-Crude -Yes -NoGui -InstallDir $install -NoPath *>&1 | ForEach-Object { $_.ToString() }) -join "`n")
            $next = 'Next: run: ' + [Regex]::Escape((Join-Path $install 'crude.exe'))
            foreach ($required in @('Version v1\.2\.3', 'Program', 'Window', 'Crude v1\.2\.3 is ready', $next, 'Run this installer again to update')) {
                Assert-True ($output -match $required) "Installer output must state '$required'"
            }
            foreach ($absent in @('beta-testing', 'SETUP WARNING', 'Windows Terminal', 'winget', 'truecolor', 'ask Crude itself')) {
                Assert-True ($output -notmatch $absent) "Installer output must not lecture about '$absent'"
            }
            Assert-Equal $fixtureState.UserWrites 0 'A NoPath install must not mutate user settings'
        }
    }

    Test-Case 'a present Git Bash is used without a download or a word' {
        Invoke-InstallFixture (New-Fixture) {
            $output = ((Install-Crude -Yes -NoGui -InstallDir $install -NoPath *>&1 | ForEach-Object { $_.ToString() }) -join "`n")
            Assert-Equal @($fixtureState.Calls | Where-Object { $_ -like '*git-for-windows*' }).Count 0 'A present Git Shell must not be downloaded'
            Assert-Equal $fixtureState.GitUnpackCalls 0 'A present Git Shell must not be unpacked'
            Assert-True ($output -notmatch 'Git Shell') 'A present Git Shell must print nothing'
        }
    }

    Test-Case 'a missing Git Bash is installed for this user, quietly, and reused' {
        Invoke-InstallFixture (New-Fixture) {
            $package = Join-Path $fixtureState.Fixture.Directory 'PortableGit-fixture.7z.exe'
            [IO.File]::WriteAllText($package, 'fixture git shell package')
            $fixtureState.GitPackage = $package
            $fixtureState.GitShell = $null
            $output = ((Install-Crude -Yes -NoGui -InstallDir $install -NoPath *>&1 | ForEach-Object { $_.ToString() }) -join "`n")
            $paths = Get-CrudeGitPaths
            Assert-True ([IO.File]::Exists($paths.Bash)) 'A missing Git Shell must be installed in the user profile'
            Assert-Equal $fixtureState.GitUnpackCalls 1 'The Git Shell package must be unpacked once'
            Assert-True ($output -notmatch 'Git Shell') 'A successful Git Shell install must print nothing'
            Assert-True ($output -notmatch '(?i)uac|administrator|elevat') 'The Git Shell install must not mention elevation'
            Assert-Equal @([IO.Directory]::GetDirectories($paths.Home, '.git-old-*')).Count 0 'No superseded Git Shell copy may remain'
            # The next run finds the shell, so an update never pays for it again.
            $fixtureState.GitShell = $paths.Bash
            Install-Crude -Yes -NoGui -InstallDir $install -NoPath
            Assert-Equal $fixtureState.GitUnpackCalls 1 'A later update must reuse the installed Git Shell'
        }
    }

    Test-Case 'a failed Git Bash download keeps the program and states the next step once' {
        Invoke-InstallFixture (New-Fixture) {
            $package = Join-Path $fixtureState.Fixture.Directory 'PortableGit-fixture.7z.exe'
            [IO.File]::WriteAllText($package, 'fixture git shell package')
            $fixtureState.GitPackage = $package
            $fixtureState.GitShell = $null
            $fixtureState.GitDownloadsFail = $true
            $output = ((Install-Crude -Yes -NoGui -InstallDir $install -NoPath *>&1 | ForEach-Object { $_.ToString() }) -join "`n")
            Assert-True ([IO.File]::Exists((Join-Path $install 'crude.exe'))) 'A failed Git Shell must not undo the program install'
            Assert-True ($output -match 'Git Shell\s+not installed\. Crude works best with Git Bash') 'A failed Git Shell must say Crude works best with Git Bash'
            Assert-True ($output -match 'https://git-scm\.com/download/win') 'A failed Git Shell must name where to get it'
            Assert-True ($output -match 'Crude uses it the next time it starts') 'A failed Git Shell must say when Crude uses it'
            Assert-Equal ([regex]::Matches($output, 'Crude works best with Git Bash').Count) 1 'The Git Shell notice must appear once'
            Assert-Equal @($fixtureState.Calls | Where-Object { $_ -like '*git-for-windows*' }).Count 6 'A flaky Git Shell must stop after three attempts per source'
            Assert-True (-not [IO.Directory]::Exists((Get-CrudeGitPaths).Root)) 'A failed Git Shell must leave no half-written shell'
            Assert-NoStaging $install
        }
    }

    Test-Case 'release files use the API asset path before the published download path' {
    Invoke-InstallFixture (New-Fixture) {
        # The published path is unavailable, yet the install must still finish:
        # resolving the release already proved the API host answers.
        $fixtureState.PrimaryDownloadsFail = $true
        Install-Crude -Yes -NoGui -InstallDir $install -NoPath
        Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'The API asset path must install the verified release'
        Assert-Equal @($fixtureState.Calls | Where-Object { $_ -like 'https://api.github.com/repos/opencrude/crude/releases/assets/*' }).Count 2 'Both release files must come from the API asset path'
        Assert-Equal @($fixtureState.Calls | Where-Object { $_ -like '*/releases/download/*' }).Count 0 'An answering API path must not fall back'
    }
}

Test-Case 'an API asset URL asks for bytes, never for JSON' {
    . $installer
    Assert-Equal (Get-CrudeAccept ([Uri] 'https://api.github.com/repos/opencrude/crude/releases/assets/1001')) 'application/octet-stream' 'An API asset URL must ask for bytes alone, or GitHub answers with metadata'
    Assert-Equal (Get-CrudeAccept ([Uri] 'https://github.com/opencrude/crude/releases/download/v1.2.3/crude_v1.2.3_windows_amd64.zip')) 'application/vnd.github+json, application/octet-stream;q=0.9, */*;q=0.8' 'A download URL keeps the release header'
}

Test-Case 'an unavailable API asset path falls back to the published download path' {
    Invoke-InstallFixture (New-Fixture) {
        $fixtureState.ApiDownloadsFail = $true
        Install-Crude -Yes -NoGui -InstallDir $install -NoPath
        Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'The published download path must still install the verified release'
        Assert-True (@($fixtureState.Calls | Where-Object { $_ -like '*/releases/download/*' }).Count -ge 2) 'Both release files must come from the published download path'
    }
}

Test-Case 'a flaky Git Bash download retries quietly and a bad package is refused' {
        Invoke-InstallFixture (New-Fixture) {
            $package = Join-Path $fixtureState.Fixture.Directory 'PortableGit-fixture.7z.exe'
            [IO.File]::WriteAllText($package, 'fixture git shell package')
            $fixtureState.GitPackage = $package
            $fixtureState.GitShell = $null
            $fixtureState.GitTransientFailures = 1
            $output = ((Install-Crude -Yes -NoGui -InstallDir $install -NoPath *>&1 | ForEach-Object { $_.ToString() }) -join "`n")
            Assert-True ([IO.File]::Exists((Get-CrudeGitPaths).Bash)) 'A transient Git Shell failure must retry and finish'
            Assert-True ($output -notmatch 'Git Shell') 'A Git Shell that recovers must print nothing'
        }
        Invoke-InstallFixture (New-Fixture) {
            $package = Join-Path $fixtureState.Fixture.Directory 'PortableGit-fixture.7z.exe'
            [IO.File]::WriteAllText($package, 'fixture git shell package')
            $fixtureState.GitPackage = $package
            $fixtureState.GitShell = $null
            $fixtureState.GitShaMismatch = $true
            $output = ((Install-Crude -Yes -NoGui -InstallDir $install -NoPath *>&1 | ForEach-Object { $_.ToString() }) -join "`n")
            Assert-Equal $fixtureState.GitUnpackCalls 0 'A Git Shell that fails its checksum must never be unpacked'
            Assert-True (-not [IO.Directory]::Exists((Get-CrudeGitPaths).Root)) 'A refused Git Shell must leave no folder'
            Assert-True ($output -match 'Crude works best with Git Bash') 'A refused Git Shell must still name the next step'
            Assert-True ([IO.File]::Exists((Join-Path $install 'crude.exe'))) 'A refused Git Shell must not undo the program install'
        }
    }

    Test-Case 'the window question is one short line and an installed window stays current' {
        Invoke-InstallFixture (New-Fixture) {
            Assert-Equal (Confirm-CrudeWindow -NoGui) 'skip' '-NoGui must not add the window'
            Assert-Equal (Confirm-CrudeWindow -Gui) 'install' '-Gui must add the window'
            $asked = $null
            $defaultWasYes = $false
            function Test-CrudeInteractive { return $true }
            function Confirm-CrudeQuestion([string] $Question, [bool] $DefaultYes = $false) {
                $script:asked = $Question
                $script:defaultWasYes = $DefaultYes
                return $false
            }
            Assert-Equal (Confirm-CrudeWindow) 'skip' 'A no answer adds nothing'
            Assert-Equal $script:asked 'Do you want the GUI version as well?' 'The question must be one short line'
            Assert-Equal $script:defaultWasYes $true 'The default answer must be yes'
            # An installed window is updated on every run, with no question.
            $paths = Get-CrudeWindowPaths
            [void] [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($paths.Link))
            [IO.File]::WriteAllText($paths.Link, 'shortcut')
            $script:asked = $null
            Assert-Equal (Confirm-CrudeWindow) 'install' 'An installed window must keep itself current'
            Assert-True ($null -eq $script:asked) 'An installed window must not ask again'
        }
    }

    Test-Case 'the window adds one Windows Terminal profile and one menu entry' {
        Invoke-InstallFixture (New-Fixture -ExtraEntries @(@{ Name = 'crude-icon.ico'; Value = 'icon' })) {
            $savedLocalAppData = $env:LOCALAPPDATA
            $savedAppData = $env:APPDATA
            $env:LOCALAPPDATA = Join-Path $fixtureState.Fixture.Directory 'window profile'
            $env:APPDATA = Join-Path $fixtureState.Fixture.Directory 'window appdata'
            try {
                # Windows can load a face before its family list is refreshed.
                $fixtureState.FontRtlLoads = $true
                $paths = Get-CrudeWindowPaths
                Install-Crude -Yes -Gui -InstallDir $install -NoPath
                $userFonts = Join-Path $env:LOCALAPPDATA 'Microsoft\Windows\Fonts'
                $registry = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($script:CrudeFontKey)
                Assert-True ($null -ne $registry) 'A first GUI install must register a font'
                try { $registered = $registry.GetValue('CrudeRTL-Regular (TrueType)') } finally { $registry.Dispose() }
                Assert-Equal ([IO.Path]::GetDirectoryName($registered)) $userFonts 'Crude RTL must be registered where Windows loads it'
                Assert-Equal ([IO.File]::ReadAllText($registered)) "rtl font $($fixtureState.Fixture.Tag)" 'The registration must select the complete packaged face'
                Assert-Equal ([IO.File]::ReadAllText((Join-Path $userFonts 'CrudeRTL-LICENSE-Vazir-Code.txt'))) 'Vazir Code license' 'Crude RTL must install the Vazir Code license alongside the faces'
                Assert-Equal ([IO.File]::ReadAllText($paths.Icon)) 'icon' 'A first GUI install must use the published package icon'

                Assert-True ([IO.File]::Exists($paths.Fragment)) 'The window must add a Windows Terminal profile'
                $terminalProfile = @(([IO.File]::ReadAllText($paths.Fragment) | ConvertFrom-Json).profiles)[0]
                Assert-Equal $terminalProfile.name 'Crude' 'The profile must be named Crude'
                Assert-Equal $terminalProfile.elevate $false 'The profile must run as the user'
                Assert-Equal $terminalProfile.commandline ('"' + (Join-Path $install 'crude.exe') + '"') 'The profile must start the installed program'
                Assert-Equal $terminalProfile.guid $paths.Guid 'The profile must keep one identity across updates'
                Assert-Equal $terminalProfile.font.face 'JetBrainsMono NF, Crude RTL' 'The profile must use the Nerd Font Windows can draw, then Crude RTL for right-to-left scripts'
                Assert-Equal $terminalProfile.icon (Join-Path $env:LOCALAPPDATA 'Crude/crude.ico') 'The profile must carry the Crude icon'
                Assert-Equal $terminalProfile.startingDirectory '%USERPROFILE%' 'The profile must start in the user folder'

                $shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($paths.Link)
                Assert-Equal $shortcut.TargetPath $fixtureState.Terminal 'The Start menu must open Windows Terminal'
                Assert-Equal $shortcut.Arguments ('-w -1 --maximized new-tab -p "' + $paths.Guid + '" -- "' + (Join-Path $install 'crude.exe') + '"') 'The Start menu must open one maximized Crude window, even before the profile is read'
                Assert-Equal $shortcut.IconLocation ((Join-Path $env:LOCALAPPDATA 'Crude/crude.ico') + ',0') 'The Start menu entry must use the Crude icon'
                Assert-Equal $fixtureState.Attempts 3 'A window that runs in Windows Terminal downloads only release metadata, checksum and archive'
            } finally {
                $env:LOCALAPPDATA = $savedLocalAppData
                $env:APPDATA = $savedAppData
            }
        }
    }

    Test-Case 'Crude RTL updates without overwriting a face held open by the terminal' {
        Invoke-InstallFixture (New-Fixture) {
            $paths = Get-CrudeWindowPaths
            $payload = Join-Path $fixtureState.Fixture.Directory 'payload'
            [void] [IO.Directory]::CreateDirectory((Join-Path $payload 'fonts'))
            $next = Join-Path $payload 'fonts/CrudeRTL-Regular.ttf'
            [IO.File]::WriteAllText($next, 'new Persian face')

            $legacy = Join-Path $paths.Root 'rtl-fonts\CrudeRTL-Regular.ttf'
            $old = Join-Path $paths.UserFontFolder 'CrudeRTL-Regular.ttf'
            foreach ($file in @($legacy, $old)) {
                [void] [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($file))
                [IO.File]::WriteAllText($file, 'previous face')
            }
            $registered = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($script:CrudeFontKey)
            $held = [IO.File]::Open($old, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
            try {
                $registered.SetValue('CrudeRTL-Regular (TrueType)', $legacy)
                $registered.SetValue('Crude RTL Regular (TrueType)', $old)
                $registered.SetValue('Other Font (TrueType)', 'C:\Other.ttf')
                $fixtureState.FontRtlPresent = $true

                Assert-True (Install-CrudeRtlFont $paths $payload) 'The update must succeed while the prior face is open'
                $current = $registered.GetValue('CrudeRTL-Regular (TrueType)')
                Assert-True ($current -ne $old -and $current -ne $legacy) 'The update must publish the new file at its own path'
                Assert-Equal (Get-TestHash $current) (Get-TestHash $next) 'The registration must select the exact new face'
                Assert-Equal ([IO.File]::ReadAllText($old)) 'previous face' 'Open terminals must keep their previous font bytes'
                Assert-True ($null -eq $registered.GetValue('Crude RTL Regular (TrueType)')) 'Remove the duplicate registration for the old owned face'
                Assert-Equal $registered.GetValue('Other Font (TrueType)') 'C:\Other.ttf' 'Do not change another font'

                Assert-True (Install-CrudeRtlFont $paths $payload) 'Repeat installation must succeed'
                Assert-Equal $registered.GetValue('CrudeRTL-Regular (TrueType)') $current 'Same bytes must keep the same registration'
                $registered.SetValue('CrudeRTL-Regular (TrueType)', 'C:\Other\CrudeRTL-Regular.ttf')
                Assert-True (-not (Install-CrudeRtlFont $paths $payload)) 'Do not take over a registration from another path'
                Assert-Equal $registered.GetValue('CrudeRTL-Regular (TrueType)') 'C:\Other\CrudeRTL-Regular.ttf' 'Preserve the user-selected file'
            } finally {
                $held.Dispose()
                $registered.Dispose()
            }
        }
    }

    Test-Case 'the profile keeps both families before the fallback is available' {
        Invoke-InstallFixture (New-Fixture) {
            $savedLocalAppData = $env:LOCALAPPDATA
            $savedAppData = $env:APPDATA
            $env:LOCALAPPDATA = Join-Path $fixtureState.Fixture.Directory 'window profile'
            $env:APPDATA = Join-Path $fixtureState.Fixture.Directory 'window appdata'
            try {
                $payload = Join-Path $fixtureState.Fixture.Directory 'payload'
                [void] [IO.Directory]::CreateDirectory($payload)
                $paths = Get-CrudeWindowPaths
                Install-CrudeWindow -InstallDir $install -Payload $payload -WorkDir $fixtureState.Fixture.Directory -Plan 'install'
                $terminalProfile = @(([IO.File]::ReadAllText($paths.Fragment) | ConvertFrom-Json).profiles)[0]
                Assert-Equal $terminalProfile.font.face 'JetBrainsMono NF, Crude RTL' 'The fallback stays configured while Windows refreshes its list'
                Assert-Equal $terminalProfile.font.size 12 'Crude must use its own font size'
                Assert-Equal $fixtureState.FontRegistrations 0 'Nothing is registered without a font file'
            } finally {
                $env:LOCALAPPDATA = $savedLocalAppData
                $env:APPDATA = $savedAppData
            }
        }
    }

    Test-Case 'fonts are registered where Windows reads per-user fonts' {
        . $installer
        Assert-Equal $script:CrudeFontKey 'Software\Microsoft\Windows NT\CurrentVersion\Fonts' 'Per-user fonts live under Windows NT\CurrentVersion\Fonts'
    }

    Test-Case 'the window installs verified Nerd Font faces without tar or changes to existing fonts' {
        Invoke-InstallFixture (New-Fixture) {
            $fixtureState.FontPresent = $false
            $paths = Get-CrudeWindowPaths
            $faces = @('JetBrainsMonoNerdFont-Regular.ttf', 'JetBrainsMonoNerdFont-Bold.ttf', 'JetBrainsMonoNerdFont-Italic.ttf', 'JetBrainsMonoNerdFont-BoldItalic.ttf')
            $names = @('OFL.txt') + $faces
            Assert-Equal (@($paths.FontSHA256.Keys) -join ',') ($names -join ',') 'Only the four faces the window needs and the license are downloaded'
            $work = Join-Path $fixtureState.Fixture.Directory 'font setup'
            $source = Join-Path $work 'source'
            [void] [IO.Directory]::CreateDirectory($source)
            foreach ($name in $names) {
                $file = Join-Path $source $name
                [IO.File]::WriteAllText($file, "verified $name")
                $paths.FontSHA256[$name] = (Get-TestHash $file).ToLowerInvariant()
            }
            function Invoke-CrudeDownloadAttempt([Uri] $Uri, [string] $Destination, [long] $MaximumBytes, [int] $TimeoutSeconds) {
                $fixtureState.Attempts++
                $name = $Uri.Segments[-1]
                Assert-Equal $Uri.AbsoluteUri "$($paths.FontSource)/$name" 'Each face must come from the pinned source'
                [IO.File]::Copy((Join-Path $source $name), $Destination, $true)
            }
            $lastFace = Join-Path $source $faces[-1]
            [IO.File]::WriteAllText($lastFace, 'wrong bytes')
            Install-CrudeWindowFonts $paths $work
            Assert-Equal $fixtureState.FontRegistrations 0 'A bad face must not register a partial family'
            Assert-True (-not [IO.Directory]::Exists($paths.UserFontFolder)) 'No face may be published if the set fails verification'

            [IO.File]::WriteAllText($lastFace, "verified $($faces[-1])")
            Install-CrudeWindowFonts $paths $work
            $fonts = Join-Path $env:LOCALAPPDATA 'Microsoft\Windows\Fonts'
            Assert-Equal $fixtureState.RegisteredFolder $fonts 'The faces must be registered in the Windows user fonts folder'
            Assert-Equal ($fixtureState.RegisteredNames -join ',') ($faces -join ',') 'Only the downloaded Nerd Font faces are registered'
            foreach ($name in $faces) {
                Assert-Equal (Get-TestHash (Join-Path $fonts $name)) (Get-TestHash (Join-Path $source $name)) "The installed face must match '$name'"
            }
            Assert-True ([IO.File]::Exists((Join-Path $fonts 'JetBrainsMonoNerdFont-OFL.txt'))) 'The font license must be retained'

            $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($script:CrudeFontKey)
            try { $key.SetValue('JetBrainsMonoNerdFont-Regular (TrueType)', (Join-Path $fonts $faces[0])) } finally { $key.Dispose() }
            Write-CrudeWindowProfile $paths $install
            $terminalProfile = @(([IO.File]::ReadAllText($paths.Fragment) | ConvertFrom-Json).profiles)[0]
            Assert-Equal $terminalProfile.font.face 'JetBrainsMono NF, Crude RTL' 'Fresh registration must survive a stale font cache'
            $fixtureState.FontPresent = $true
            Install-CrudeWindowFonts $paths $work
            Assert-Equal $fixtureState.Attempts (2 * $names.Count) 'An existing Nerd Font needs no new download'
            Assert-Equal $fixtureState.FontRegistrations 1 'An existing Nerd Font is not registered again'
        }
    }

    Test-Case 'a missing Windows Terminal states the next step and adds nothing' {
        Invoke-InstallFixture (New-Fixture) {
            $savedLocalAppData = $env:LOCALAPPDATA
            $savedAppData = $env:APPDATA
            $env:LOCALAPPDATA = Join-Path $fixtureState.Fixture.Directory 'no terminal'
            $env:APPDATA = Join-Path $fixtureState.Fixture.Directory 'no terminal appdata'
            try {
                $fixtureState.Terminal = $null
                $payload = Join-Path $fixtureState.Fixture.Directory 'payload'
                [void] [IO.Directory]::CreateDirectory($payload)
                $paths = Get-CrudeWindowPaths
                $output = ((Install-CrudeWindow -InstallDir $install -Payload $payload -WorkDir $fixtureState.Fixture.Directory -Plan 'install' *>&1 | ForEach-Object { $_.ToString() }) -join "`n")
                Assert-True ($output -match 'needs Windows Terminal') 'A missing terminal must be stated'
                Assert-True ($output -match 'winget install --id Microsoft\.WindowsTerminal') 'A missing terminal must name the exact next step'
                Assert-True ($output -notmatch '(?i)wezterm|download') 'A missing terminal must not fall back to another terminal'
                Assert-True (-not [IO.File]::Exists($paths.Link)) 'No menu entry may appear without a terminal'
                Assert-True (-not [IO.File]::Exists($paths.Fragment)) 'No profile may appear without a terminal'
            } finally {
                $env:LOCALAPPDATA = $savedLocalAppData
                $env:APPDATA = $savedAppData
            }
        }
    }

    Test-Case 'an update removes a window terminal this folder no longer uses' {
        Invoke-InstallFixture (New-Fixture) {
            $savedLocalAppData = $env:LOCALAPPDATA
            $savedAppData = $env:APPDATA
            $env:LOCALAPPDATA = Join-Path $fixtureState.Fixture.Directory 'legacy profile'
            $env:APPDATA = Join-Path $fixtureState.Fixture.Directory 'legacy appdata'
            try {
                $paths = Get-CrudeWindowPaths
                $old = Join-Path $paths.Root "wezterm-$($paths.Version)"
                $oldProgram = Join-Path $old 'WezTerm-windows-x/wezterm-gui.exe'
                [void] [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($oldProgram))
                [IO.File]::WriteAllText($oldProgram, 'old window')
                [IO.File]::WriteAllText((Join-Path $paths.Root 'wezterm.lua'), 'stale configuration')
                $fonts = Join-Path $paths.Root 'fonts'
                [void] [IO.Directory]::CreateDirectory($fonts)
                [IO.File]::WriteAllText((Join-Path $fonts 'JetBrainsMonoNerdFont-Regular.ttf'), 'font')
                [void] [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($paths.Link))
                $shell = New-Object -ComObject WScript.Shell
                $link = $shell.CreateShortcut($paths.Link)
                $link.TargetPath = $oldProgram
                $link.Save()

                Assert-Equal (Confirm-CrudeWindow) 'install' 'An installed window must keep itself current'
                Assert-True (@(Get-CrudeWindowLegacyPrograms $paths).Count -ge 1) 'A terminal in the window folder must be part of what an update stops'

                $payload = Join-Path $fixtureState.Fixture.Directory 'payload'
                [void] [IO.Directory]::CreateDirectory($payload)
                [IO.File]::WriteAllText((Join-Path $payload 'crude-icon.ico'), 'icon')
                Install-CrudeWindow -InstallDir $install -Payload $payload -WorkDir $fixtureState.Fixture.Directory -Plan 'install'

                Assert-True (-not [IO.Directory]::Exists($old)) 'An update must remove a terminal in the window folder'
                Assert-True (-not [IO.File]::Exists((Join-Path $paths.Root 'wezterm.lua'))) 'An update must remove an unused configuration'
                $shortcut = $shell.CreateShortcut($paths.Link)
                Assert-Equal $shortcut.TargetPath $fixtureState.Terminal 'The menu entry must open Windows Terminal'
                Assert-True ([IO.File]::Exists((Join-Path $fonts 'JetBrainsMonoNerdFont-Regular.ttf'))) 'A font inside Crude must not be removed with the terminal'
            } finally {
                $env:LOCALAPPDATA = $savedLocalAppData
                $env:APPDATA = $savedAppData
            }
        }
    }

    Test-Case 'redirected real script continues without -Yes on Windows' {
        if ($nativeWindows) {
            $shell = (Get-Process -Id $PID).Path
            $destination = Join-Path $root 'no-consent-entry'
            # Windows PowerShell turns native stderr into ErrorRecords. Capture
            # it without letting the intentional nonzero child exit abort tests.
            # An invalid version stops the run after the warning and before HTTP.
            $savedPreference = $ErrorActionPreference
            try {
                $ErrorActionPreference = 'Continue'
                $output = & $shell -NoLogo -NoProfile -NonInteractive -File $installer -InstallDir $destination -Version 'not-a-version' 2>&1 | ConvertTo-ChildText | Out-String
            } finally { $ErrorActionPreference = $savedPreference }
            Assert-True ($output -match 'active development') 'Unattended script must show the warning'
            Assert-True ($output -notmatch '\-Yes') 'Unattended script must not ask for -Yes'
            Assert-True ($output -match 'Invalid version') 'Unattended script must continue past the warning'
            Assert-True ($LASTEXITCODE -ne 0) 'A failed script file must report failure with its exit code'
            Assert-PlainFailure $output
            Assert-True (-not [IO.Directory]::Exists($destination)) 'A rejected version must not create state'
        } else {
            . $installer
            Assert-True (-not (Test-CrudeInteractive)) 'Redirected portable test process must not be considered interactive'
        }
    }

    Test-Case 'stable latest install, licenses, user/process PATH, and same-version idempotence' {
        Invoke-InstallFixture (New-Fixture) {
            $oldUser = $fixtureState.UserPath
            $oldProcess = $env:Path
            Install-Crude -Yes -NoGui -InstallDir $install
            Assert-Equal $fixtureState.Calls[0] 'https://api.github.com/repos/opencrude/crude/releases/latest' 'Stable must resolve GitHub latest'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'The release executable must be installed'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'licenses/third-party/NOTICE.txt'))) 'third-party notice v1.2.3' 'Third-party notices must be installed'
            Assert-Equal $fixtureState.UserPath ($oldUser + ';' + $install) 'User PATH must preserve its original value'
            Assert-Equal $env:Path ($oldProcess + ';' + $install) 'Process PATH must preserve machine and user entries'
            Assert-Equal $fixtureState.UserWrites 1 'User PATH must be persisted once'
            $binary = Get-Item -LiteralPath (Join-Path $install 'crude.exe')
            $sentinelTime = [DateTime]::UtcNow.AddDays(-3)
            $binary.LastWriteTimeUtc = $sentinelTime
            [IO.File]::WriteAllText((Join-Path $install 'unrelated.txt'), 'keep me')
            Install-Crude -Yes -NoGui -InstallDir $install
            Assert-Equal (Get-Item -LiteralPath $binary.FullName).LastWriteTimeUtc $sentinelTime 'Identical executable must not be replaced'
            Assert-Equal $fixtureState.UserWrites 1 'Repeated install must not duplicate or rewrite PATH'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'unrelated.txt'))) 'keep me' 'Unrelated files must survive'
            Assert-NoStaging $install
        }
    }

    Test-Case 'default per-user install directory and NoPath' {
        Invoke-InstallFixture (New-Fixture) {
            $oldUser = $fixtureState.UserPath
            $oldProcess = $env:Path
            Install-Crude -Yes -NoGui -NoPath
            $default = Join-Path $env:LOCALAPPDATA 'Crude/bin'
            Assert-True ([IO.File]::Exists((Join-Path $default 'crude.exe'))) 'Default must be LOCALAPPDATA/Crude/bin'
            Assert-Equal $fixtureState.UserPath $oldUser 'NoPath must preserve user PATH'
            Assert-Equal $env:Path $oldProcess 'NoPath must preserve current process PATH'
            Assert-Equal $fixtureState.UserWrites 0 'NoPath must not call user environment storage'
        }
    }

    Test-Case 'repeat script updates to a newly published stable version' {
        Invoke-InstallFixture (New-Fixture) {
            Install-Crude -Yes -NoGui -InstallDir $install
            $fixtureState.Fixture = New-Fixture -Tag v2.3.4
            Install-Crude -Yes -NoGui -InstallDir $install
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v2.3.4' 'Repeat install must update the executable'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'LICENSE-MIT'))) 'MIT license v2.3.4' 'Update must replace notices too'
            Assert-Equal $fixtureState.UserWrites 1 'Update must preserve idempotent user PATH'
            Assert-NoStaging $install
        }
    }

    Test-Case 'explicit prerelease version and repository override' {
        Invoke-InstallFixture (New-Fixture -Tag v1.2.3-rc.1 -Repository 'example/fork') {
            Install-Crude -Yes -NoGui -Version v1.2.3-rc.1 -Repository example/fork -InstallDir $install -NoPath
            Assert-Equal $fixtureState.Calls[0] 'https://api.github.com/repos/example/fork/releases/tags/v1.2.3-rc.1' 'Pinned release must resolve its exact tag'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3-rc.1' 'Explicit prerelease must install'
        }
    }

    Test-Case 'strict SemVer and repository validation happens before downloads' {
        Invoke-InstallFixture (New-Fixture) {
            foreach ($bad in @('1.2.3', 'v01.2.3', 'v1.2', 'v1.2.3+build', 'v1.2.3-01', 'v1.2.3-rc..1', '../tag')) {
                Assert-Fails { Install-Crude -Yes -NoGui -Version $bad -InstallDir $install -NoPath } 'Invalid version'
            }
            foreach ($bad in @('https://github.com/owner/repo', 'owner/repo/path', '../repo', 'owner/repo?x=1')) {
                Assert-Fails { Install-Crude -Yes -NoGui -Repository $bad -InstallDir $install -NoPath } 'Repository must'
            }
            Assert-Equal $fixtureState.Attempts 0 'Invalid arguments must not reach HTTP'
            Assert-True (-not [IO.Directory]::Exists($install)) 'Invalid arguments must not create installation state'
        }
    }

    Test-Case 'latest prerelease, draft, and tag mismatches fail closed' {
        Invoke-InstallFixture (New-Fixture -Tag v1.2.3-rc.1) {
            Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } 'must be stable'
            $fixtureState.Fixture.Metadata.draft = $true
            Save-FixtureMetadata $fixtureState.Fixture
            Assert-Fails { Install-Crude -Yes -NoGui -Version v1.2.3-rc.1 -InstallDir $install -NoPath } 'stable and published'
            $fixtureState.Fixture.Metadata.draft = $false
            $fixtureState.Fixture.Metadata.tag_name = 'v9.9.9'
            Save-FixtureMetadata $fixtureState.Fixture
            Assert-Fails { Install-Crude -Yes -NoGui -Version v1.2.3-rc.1 -InstallDir $install -NoPath } 'not the requested'
            Assert-True (-not [IO.File]::Exists((Join-Path $install 'crude.exe'))) 'Rejected releases must not install'
        }
    }

    Test-Case 'missing, duplicated, and redirected release assets fail before candidate execution' {
        foreach ($mutation in @('missing-binary', 'missing-checksum', 'duplicate', 'wrong-url')) {
            Invoke-InstallFixture (New-Fixture) {
                $fixture = $fixtureState.Fixture
                switch ($mutation) {
                    'missing-binary' { $fixture.Metadata.assets = @($fixture.Metadata.assets[1]) }
                    'missing-checksum' { $fixture.Metadata.assets = @($fixture.Metadata.assets[0]) }
                    'duplicate' { $fixture.Metadata.assets += $fixture.Metadata.assets[0] }
                    'wrong-url' { $fixture.Metadata.assets[0].browser_download_url = 'http://example.invalid/payload.zip' }
                }
                Save-FixtureMetadata $fixture
                Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } 'exactly one|unexpected download URL'
                Assert-Equal $fixtureState.ProbeCalls 0 'Invalid assets must not execute'
                Assert-Equal $fixtureState.Attempts 1 'Invalid assets must not download payloads'
            }
        }
    }

    Test-Case 'checksum mismatch, duplicate record, and missing record preserve old installation' {
        foreach ($mutation in @('mismatch', 'duplicate', 'missing', 'malformed')) {
            Invoke-InstallFixture (New-Fixture) {
                Install-Crude -Yes -NoGui -InstallDir $install -NoPath
                $fixtureState.Fixture = New-Fixture -Tag v2.3.4
                $fixture = $fixtureState.Fixture
                $sums = Join-Path $fixture.Directory 'SHA256SUMS'
                switch ($mutation) {
                    'mismatch' { [IO.File]::AppendAllText($fixture.Archive, 'modified after checksum') }
                    'duplicate' { [IO.File]::AppendAllText($sums, [IO.File]::ReadAllText($sums)) }
                    'missing' { [IO.File]::WriteAllText($sums, (('0' * 64) + '  another.zip')) }
                    'malformed' { [IO.File]::WriteAllText($sums, 'not a SHA-256 checksum') }
                }
                Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } 'checksum mismatch|exactly one checksum|invalid checksum record'
                Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'Checksum failure must keep old executable'
                Assert-Equal $fixtureState.ProbeCalls 1 'Checksum failure must not execute new candidate'
                Assert-NoStaging $install
            }
        }
    }

    Test-Case 'archive traversal, absolute paths, ADS, devices, duplicate paths, and links are rejected' {
        $entries = @(
            @{ Name = '../escaped.txt'; Value = 'bad' },
            @{ Name = 'licenses/../../escaped.txt'; Value = 'bad' },
            @{ Name = '..\escaped.txt'; Value = 'bad' },
            @{ Name = '/escaped.txt'; Value = 'bad' },
            @{ Name = 'C:\escaped.txt'; Value = 'bad' },
            @{ Name = 'licenses/NOTICE:stream'; Value = 'bad' },
            @{ Name = 'licenses/NUL.txt'; Value = 'bad' },
            @{ Name = 'licenses/trailing. '; Value = 'bad' },
            @{ Name = 'CRUDE.EXE'; Value = 'bad' },
            @{ Name = 'licenses/link'; Value = '../crude.exe'; Mode = -1577123840 }
        )
        foreach ($entry in $entries) {
            Invoke-InstallFixture (New-Fixture -ExtraEntries @($entry)) {
                Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } 'Unsafe archive path|Duplicate archive path|links or special files'
                Assert-Equal $fixtureState.ProbeCalls 0 'Unsafe archive must not execute'
                Assert-True (-not [IO.File]::Exists((Join-Path $install 'crude.exe'))) 'Unsafe archive must not install'
                Assert-True (-not [IO.File]::Exists((Join-Path $fixtureState.Fixture.Directory 'escaped.txt'))) 'Traversal must not escape extraction'
                Assert-NoStaging $install
            }
        }
    }

    Test-Case 'missing root executable and third-party notices are rejected' {
        foreach ($missing in @('crude.exe', 'licenses/third-party/NOTICE.txt')) {
            Invoke-InstallFixture (New-Fixture) {
                $fixture = $fixtureState.Fixture
                $zip = [IO.Compression.ZipFile]::Open($fixture.Archive, [IO.Compression.ZipArchiveMode]::Update)
                try { $zip.GetEntry($missing).Delete() } finally { $zip.Dispose() }
                $hash = Get-TestHash $fixture.Archive
                [IO.File]::WriteAllText((Join-Path $fixture.Directory 'SHA256SUMS'), "$hash *$($fixture.Asset)`n")
                Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } 'missing root|missing third-party'
                Assert-Equal $fixtureState.ProbeCalls 0 'Incomplete archive must not execute'
            }
        }
    }

    Test-Case 'candidate version, build identity, date, and platform are verified before mutation' {
        $outputs = @(
            "crude v9.9.9 (0123456789abcdef0123456789abcdef01234567; 2026-10-18T12:00:00Z; windows/amd64)`n",
            "crude v1.2.3 (unknown; unknown; windows/amd64)`n",
            "crude v1.2.3 (0123456789abcdef0123456789abcdef01234567; 2026-10-18T12:00:00Z; windows/arm64)`n",
            "crude v1.2.3 (0123456789abcdef0123456789abcdef01234567; 2026-99-18T12:00:00Z; windows/amd64)`n",
            "crude v1.2.3 (0123456789abcdef0123456789abcdef01234567; 2026-10-18T12:00:00Z; windows/amd64)`nextra"
        )
        foreach ($output in $outputs) {
            Invoke-InstallFixture (New-Fixture) {
                [void] [IO.Directory]::CreateDirectory($install)
                [IO.File]::WriteAllText((Join-Path $install 'crude.exe'), 'original executable')
                $fixtureState.Fixture.VersionOutput = $output
                Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install } 'does not identify|invalid release date'
                Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'original executable' 'Candidate failure must leave executable untouched'
                Assert-Equal $fixtureState.UserWrites 0 'Candidate failure must not change PATH'
                Assert-NoStaging $install
            }
        }
    }

    Test-Case 'bounded retries clean partial responses and tell the user where to check' {
        Invoke-InstallFixture (New-Fixture) {
            $fixtureState.DownloadsFail = $true
            Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } '(?s)Could not read the latest release.+Check its Releases page on GitHub\..+Details:.+3 attempts'
            Assert-Equal $fixtureState.Attempts 3 'Network failures must stop after three attempts'
            Assert-Equal $fixtureState.ProbeCalls 0 'Failed download must not execute'
            Assert-NoStaging $install
            $fixtureState.DownloadsFail = $false
            $fixtureState.TransientFailures = 1
            Install-Crude -Yes -NoGui -InstallDir $install -NoPath
            Assert-Equal $fixtureState.Attempts 7 'A transient error must retry once then complete metadata, sums, and archive'
        }
    }

    Test-Case 'HTTP and credential-bearing URLs are rejected without attempting download' {
        Invoke-InstallFixture (New-Fixture) {
            foreach ($uri in @('http://github.com/example/archive.zip', 'https://user:password@github.com/example/archive.zip')) {
                Assert-Fails { Get-CrudeDownload $uri (Join-Path $root 'never-written') } 'absolute HTTPS URLs without embedded credentials'
            }
            Assert-Equal $fixtureState.Attempts 0 'Unsafe URLs must be rejected before transport'
        }
    }

    Test-Case 'held installation lock rejects concurrent installer and releases for retry' {
        Invoke-InstallFixture (New-Fixture) {
            [void] [IO.Directory]::CreateDirectory($install)
            $held = [IO.File]::Open((Join-Path $install '.crude-install.lock'), [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
            try { Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } 'installation lock.+Another installer' } finally { $held.Dispose() }
            Assert-Equal $fixtureState.Attempts 0 'Concurrent installer must not reach network'
            Install-Crude -Yes -NoGui -InstallDir $install -NoPath
            Assert-True ([IO.File]::Exists((Join-Path $install 'crude.exe'))) 'Retry must succeed after lock release'
        }
    }

    Test-Case 'interrupted staging is preserved and requires inspection' {
        Invoke-InstallFixture (New-Fixture) {
            $unfinished = Join-Path $install '.crude-install-interrupted'
            [void] [IO.Directory]::CreateDirectory($unfinished)
            [IO.File]::WriteAllText((Join-Path $unfinished 'old.backup'), 'original work')
            Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } 'interrupted installation needs inspection'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $unfinished 'old.backup'))) 'original work' 'Recovery evidence must not be deleted'
            Assert-Equal $fixtureState.Attempts 0 'Unfinished transaction must fail before downloads'
        }
    }

    Test-Case 'PATH failure rolls back replaced executable, notices, and partial PATH writes' {
        foreach ($afterWrite in @($false, $true)) {
            Invoke-InstallFixture (New-Fixture) {
                Install-Crude -Yes -NoGui -InstallDir $install -NoPath
                $oldUser = $fixtureState.UserPath
                $oldProcess = $env:Path
                $fixtureState.Fixture = New-Fixture -Tag v2.3.4
                $fixtureState.PathWriteFailure = -not $afterWrite
                $fixtureState.FailAfterPathWrite = $afterWrite
                Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install } 'fixture .+PATH'
                Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'PATH failure must roll back executable'
                Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'LICENSE-APACHE'))) 'Apache license v1.2.3' 'PATH failure must roll back notices'
                Assert-Equal $fixtureState.UserPath $oldUser 'PATH failure must restore original user PATH'
                Assert-Equal $env:Path $oldProcess 'PATH failure must keep original process PATH'
                Assert-NoStaging $install
            }
        }
    }

    Test-Case 'PATH failure removes first-install files but preserves unrelated work' {
        Invoke-InstallFixture (New-Fixture) {
            [void] [IO.Directory]::CreateDirectory($install)
            [IO.File]::WriteAllText((Join-Path $install 'keep.txt'), 'unrelated')
            $fixtureState.PathWriteFailure = $true
            Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install } 'fixture user PATH access denied'
            Assert-True (-not [IO.File]::Exists((Join-Path $install 'crude.exe'))) 'Failed first install must remove newly installed binary'
            Assert-True (-not [IO.Directory]::Exists((Join-Path $install 'licenses'))) 'Failed first install must remove newly created notice directories'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'keep.txt'))) 'unrelated' 'Rollback must not delete unrelated files'
            Assert-NoStaging $install
        }
    }

    Test-Case 'file replacement failure rolls back earlier notices and keeps binary' {
        Invoke-InstallFixture (New-Fixture) {
            Install-Crude -Yes -NoGui -InstallDir $install -NoPath
            $fixtureState.Fixture = New-Fixture -Tag v2.3.4
            $realSetFiles = ${function:Set-CrudeFiles}
            function Set-CrudeFiles($Transaction) {
                $binaryChange = @($Transaction.Changes | Where-Object { $_.Target.EndsWith('crude.exe') })[0]
                [IO.File]::Delete($binaryChange.Source)
                & $realSetFiles $Transaction
            }
            Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } 'Crude put back the previous files and PATH'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'Failed final replacement must leave original binary'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'LICENSE-MIT'))) 'MIT license v1.2.3' 'Earlier replacement must be rolled back'
            Assert-NoStaging $install
        }
    }

    Test-Case 'rollback refuses later work and retains backups for manual recovery' {
        Invoke-InstallFixture (New-Fixture) {
            Install-Crude -Yes -NoGui -InstallDir $install -NoPath
            $fixtureState.Fixture = New-Fixture -Tag v2.3.4
            function Set-CrudeUserPath([string] $Value) {
                [IO.File]::WriteAllText((Join-Path $install 'crude.exe'), 'later independent edit')
                throw 'fixture error after independent file edit'
            }
            Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install } 'Rollback needs attention.+Backups and transaction details are retained'
            Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'later independent edit' 'Rollback must preserve later changes'
            $retained = @([IO.Directory]::GetDirectories($install, '.crude-install-*'))
            Assert-Equal $retained.Count 1 'Failed rollback must retain transaction directory'
            Assert-True ([IO.File]::Exists((Join-Path $retained[0] 'transaction.json'))) 'Retained transaction must include audit details'
            $journal = [IO.File]::ReadAllText((Join-Path $retained[0] 'transaction.json')) | ConvertFrom-Json
            Assert-Equal $journal.Path.OldUser $fixtureState.UserPath 'Recovery journal must retain exact raw user PATH preimage'
            Assert-Equal $journal.Path.UserKind ([int] [Microsoft.Win32.RegistryValueKind]::ExpandString) 'Recovery journal must retain PATH registry value kind'
            $backups = @([IO.Directory]::GetFiles($retained[0], '*.backup'))
            Assert-Equal $backups.Count 1 'Original binary backup must survive failed rollback'
            Assert-Equal ([IO.File]::ReadAllText($backups[0])) 'fixture executable v1.2.3' 'Backup must retain exact previous executable'
        }
    }

    Test-Case 'PATH normalization is exact, case-insensitive, and preserves long raw values' {
        . $installer
        Assert-Equal (Add-CrudePathEntry 'C:\Other;"c:/apps/crude/bin/";C:\After' 'C:\Apps\Crude\bin') 'C:\Other;"c:/apps/crude/bin/";C:\After' 'Existing normalized entry must not change'
        Assert-Equal (Add-CrudePathEntry 'C:\Apps\Crude\bin-extra' 'C:\Apps\Crude\bin') 'C:\Apps\Crude\bin-extra;C:\Apps\Crude\bin' 'Substring must not count as membership'
        $long = ('C:\Keep;' * 600) + '%USERPROFILE%\custom'
        Assert-Equal (Add-CrudePathEntry $long 'C:\Apps\Crude\bin') ($long + ';C:\Apps\Crude\bin') 'PATH must not be truncated or expanded'
        Assert-Equal (Add-CrudePathEntry $null 'C:\Apps\Crude\bin') 'C:\Apps\Crude\bin' 'Empty user PATH must be supported'
    }

    if ($nativeWindows) {
        if ($ReleaseDir) {
            Test-Case 'real release ZIP/SHA native version, installation, and idempotent repeat' { Test-RealRelease $ReleaseDir $ReleaseVersion }
        }
        Test-Case 'native architecture detection rejects ARM64 and x86' {
            . $installer
            Assert-CrudePlatform
            function Get-CrudeArchitecture { return 'Arm64' }
            Assert-Fails { Assert-CrudePlatform } 'Unsupported Windows architecture.+only'
            function Get-CrudeArchitecture { return 'X86' }
            Assert-Fails { Assert-CrudePlatform } 'Unsupported Windows architecture.+only'
        }

        Test-Case 'architecture detection without a runtime answer uses the environment' {
            # A user saw "You cannot call a method on a null-valued expression"
            # before the first line of output, where only this check runs. The
            # child maps the runtime type name to a type without OSArchitecture,
            # so the runtime gives no answer; strict mode matches Install-Crude.
            $shell = (Get-Process -Id $PID).Path
            $probe = @"
Add-Type -TypeDefinition 'public static class CrudeNoArchitecture { public static int Other { get { return 0; } } }'
[psobject].Assembly.GetType('System.Management.Automation.TypeAccelerators')::Add('System.Runtime.InteropServices.RuntimeInformation', [CrudeNoArchitecture])
. '$installer'
Set-StrictMode -Version Latest
`$ErrorActionPreference = 'Stop'
"resolved=`$('System.Runtime.InteropServices.RuntimeInformation' -as [type])"
"architecture=`$(Get-CrudeArchitecture)"
Assert-CrudePlatform
'platform accepted'
"@
            $output = Invoke-TestChild $shell $probe
            Assert-True ($output -match 'resolved=CrudeNoArchitecture') "The child must resolve the stand-in type: $output"
            Assert-True ($output -match 'architecture=AMD64') "The environment must answer: $output"
            Assert-True ($output -match 'platform accepted') "An x64 machine must be accepted: $output"
            Assert-True ($output -notmatch 'null-valued') "No null error may reach the user: $output"
        }

        Test-Case 'native executable version probe and verified installation' {
            Invoke-InstallFixture (New-Fixture) {
                # The built-in .NET Framework compiler emits a runnable EXE for
                # both Windows PowerShell and PowerShell 7 fixture execution.
                $compiler = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
                Assert-True ([IO.File]::Exists($compiler)) 'Windows .NET Framework C# fixture compiler must be available'
                $fixture = $fixtureState.Fixture
                $source = Join-Path $fixture.Directory 'VersionFixture.cs'
                $nativeExe = Join-Path $fixture.Directory 'VersionFixture.exe'
                [IO.File]::WriteAllText($source, @'
using System;
class VersionFixture {
    static int Main(string[] args) {
        if (args.Length != 1 || args[0] != "--version") return 42;
        Console.WriteLine("crude v1.2.3 (0123456789abcdef0123456789abcdef01234567; 2026-10-18T12:00:00Z; windows/amd64)");
        return 0;
    }
}
'@)
                & $compiler /nologo /target:exe "/out:$nativeExe" $source
                Assert-Equal $LASTEXITCODE 0 'Native --version fixture must compile'
                $zip = [IO.Compression.ZipFile]::Open($fixture.Archive, [IO.Compression.ZipArchiveMode]::Update)
                try {
                    $zip.GetEntry('crude.exe').Delete()
                    [void] [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip, $nativeExe, 'crude.exe')
                } finally { $zip.Dispose() }
                $hash = Get-TestHash $fixture.Archive
                [IO.File]::WriteAllText((Join-Path $fixture.Directory 'SHA256SUMS'), "$hash  $($fixture.Asset)`n")
                # Reload only the actual native probe, retaining the fixture HTTP
                # and user PATH boundaries. The install function still uses all
                # real verification, extraction, and replacement steps.
                $probeAst = [Management.Automation.Language.Parser]::ParseFile($installer, [ref] $null, [ref] $null)
                $probe = $probeAst.Find({ param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq 'Get-CrudeCandidateVersion' }, $false)
                . ([scriptblock]::Create($probe.Extent.Text))
                Install-Crude -Yes -NoGui -Version v1.2.3 -InstallDir $install -NoPath
                Assert-Equal (Get-CrudeCandidateVersion (Join-Path $install 'crude.exe')) $fixture.VersionOutput.Replace("`n", "`r`n") 'Installed native binary must report the verified version'
            }
        }

        Test-Case 'native update beside a running Crude leaves no folder that blocks the next update' {
            Invoke-InstallFixture (New-Fixture) {
                # Windows lets an update rename a running program but not delete
                # it. The old program stays in the finished update's folder until
                # that Crude closes; the next update must not call it unfinished.
                $compiler = Join-Path $env:WINDIR 'Microsoft.NET\Framework64\v4.0.30319\csc.exe'
                Assert-True ([IO.File]::Exists($compiler)) 'Windows .NET Framework C# fixture compiler must be available'
                $source = Join-Path $fixtureState.Fixture.Directory 'Running.cs'
                $runningExe = Join-Path $fixtureState.Fixture.Directory 'Running.exe'
                [IO.File]::WriteAllText($source, 'class Running { static void Main() { System.Threading.Thread.Sleep(60000); } }')
                & $compiler /nologo /target:exe "/out:$runningExe" $source
                Assert-Equal $LASTEXITCODE 0 'Running fixture must compile'
                Install-Crude -Yes -NoGui -InstallDir $install -NoPath
                [IO.File]::Copy($runningExe, (Join-Path $install 'crude.exe'), $true)
                $process = Start-Process -FilePath (Join-Path $install 'crude.exe') -PassThru -WindowStyle Hidden
                try {
                    $fixtureState.Fixture = New-Fixture -Tag v2.3.4
                    Install-Crude -Yes -NoGui -NoStop -InstallDir $install -NoPath
                    Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v2.3.4' 'The update must replace the running program'
                    foreach ($left in @([IO.Directory]::GetDirectories($install, '.crude-install-*'))) {
                        Assert-True ([IO.File]::Exists((Join-Path $left 'finished'))) 'A finished update folder carries its mark'
                    }
                    $fixtureState.Fixture = New-Fixture -Tag v3.4.5
                    Install-Crude -Yes -NoGui -NoStop -InstallDir $install -NoPath
                    Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v3.4.5' 'The next update must not wait for the old program'
                } finally {
                    Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
                    $process.WaitForExit(10000) | Out-Null
                }
                $fixtureState.Fixture = New-Fixture -Tag v4.5.6
                Install-Crude -Yes -NoGui -InstallDir $install -NoPath
                Assert-NoStaging $install
            }
        }

        Test-Case 'native locked binary failure is actionable and rolls back notices' {
            Invoke-InstallFixture (New-Fixture) {
                Install-Crude -Yes -NoGui -InstallDir $install -NoPath
                $fixtureState.Fixture = New-Fixture -Tag v2.3.4
                $held = [IO.File]::Open((Join-Path $install 'crude.exe'), [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
                try {
                    Assert-Fails { Install-Crude -Yes -NoGui -InstallDir $install -NoPath } 'running or access is denied, close Crude and run this installer again, or add -Stop'
                    Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v1.2.3' 'Locked binary must be preserved'
                    Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'LICENSE-MIT'))) 'MIT license v1.2.3' 'Notices must roll back when binary is locked'
                } finally { $held.Dispose() }
                Install-Crude -Yes -NoGui -InstallDir $install -NoPath
                Assert-Equal ([IO.File]::ReadAllText((Join-Path $install 'crude.exe'))) 'fixture executable v2.3.4' 'Retry after closing lock must update'
            }
        }
    } else {
        Test-Case 'non-Windows entry point rejects unsupported platform without downloads' {
            . $installer
            Assert-Fails { Install-Crude -Yes -NoGui -InstallDir (Join-Path $root 'unsupported') } 'supports Windows x64.+only'
            Assert-True (-not [IO.Directory]::Exists((Join-Path $root 'unsupported'))) 'Unsupported platform must not create install state'
        }
        Write-Host 'SKIP native Windows architecture/EXE/locked-binary checks (run this script on Windows PowerShell 5.1 and PowerShell 7).'
    }
} finally {
    $env:Path = $originalProcessPath
    $env:LOCALAPPDATA = $originalLocalAppData
    [IO.Directory]::Delete($root, $true)
}

Write-Host "$script:passed passed; $script:failed failed."
if ($script:failed) { exit 1 }
