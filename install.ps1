#requires -Version 5.1
<#
.SYNOPSIS
Installs or updates the Windows x64 release of Crude. No elevation is needed.
.EXAMPLE
.\install.ps1
.EXAMPLE
.\install.ps1 -Yes -Gui
.NOTES
Only public GitHub releases are supported. No Go, Zig, or source checkout is needed.
-From DIR uses the release files in DIR and needs -Version. Crude's automatic
update uses it after it downloaded and checked those files.
-Gui adds a window that opens Crude, with its own terminal and font. The same
command updates Crude and the window together.
Dot-sourcing defines the installer functions without starting an installation.
#>
[CmdletBinding()]
param(
    [string] $Version,
    [string] $Repository = 'opencrude/crude',
    [string] $InstallDir,
    [switch] $NoPath,
    [switch] $Yes,
    [switch] $Gui,
    [switch] $NoGui,
    [switch] $Stop,
    [switch] $NoStop,
    [string] $From
)

function Mark([string] $Name) {
    switch ($Name) {
        'check' { return [string] [char] 0x2713 }
        'dot' { return [string] [char] 0x00B7 }
        default { return '!' }
    }
}

function Write-CrudeStep([string] $Mark, [string] $Name, [string] $Detail) {
    Write-Host ('  {0} {1,-9} {2}' -f $Mark, $Name, $Detail)
}

function Get-CrudeReason([Exception] $Exception) {
    # PowerShell wraps a failed .NET call as 'Exception calling "X" with "N"
    # argument(s): ...'. The person installing needs the cause, not the call.
    while ($Exception -is [Management.Automation.MethodInvocationException] -and $Exception.InnerException) {
        $Exception = $Exception.InnerException
    }
    return $Exception.Message
}

function Get-CrudeSmartAppControl {
    # 'On', 'Evaluation' or 'Off'. Only cmdlets and property reads, so the
    # answer also works where Windows limits PowerShell to Constrained
    # Language mode.
    $policy = Get-ItemProperty -LiteralPath 'HKLM:\SYSTEM\CurrentControlSet\Control\CI\Policy' -Name 'VerifiedAndReputablePolicyState' -ErrorAction SilentlyContinue
    if ($null -eq $policy) { return 'Off' }
    switch ($policy.VerifiedAndReputablePolicyState) {
        1 { return 'On' }
        2 { return 'Evaluation' }
        default { return 'Off' }
    }
}

function Get-CrudeBlockedText {
    # The cause and the next step when Windows does not let crude.exe run.
    if ((Get-CrudeSmartAppControl) -eq 'On') {
        return "Smart App Control is on. It blocks programs that are not signed by a known publisher, and Crude is not signed yet. Use a signed release or ask your administrator about approved software."
    }
    return 'An App Control policy limits programs and PowerShell on this computer. Ask the administrator of this computer to allow Crude, then run the install command again.'
}

function Get-CrudeStartFailure([Exception] $Exception) {
    # Smart App Control, App Control policies and antivirus stop a program
    # before it runs. Windows names each with its own error code.
    $reason = Get-CrudeReason $Exception
    $inner = $Exception
    while ($inner -and $inner -isnot [ComponentModel.Win32Exception]) { $inner = $inner.InnerException }
    $code = if ($inner) { $inner.NativeErrorCode } else { 0 }
    if ($code -eq 206) { return 'The installation path is too long. Choose a shorter folder with -InstallDir.' }
    if ($code -eq 5) { return 'Windows denied access to the new crude.exe. Check the folder permissions or choose another folder with -InstallDir.' }
    if ($code -eq 1260 -or ($code -ge 4550 -and $code -le 4599)) {
        return "Windows did not let the new crude.exe start ($reason). $(Get-CrudeBlockedText)"
    }
    if ($code -eq 225 -or $code -eq 226) {
        return "Windows did not let the new crude.exe start ($reason). Your antivirus stopped it. Check its protection history, then run the install command again."
    }
    return "Windows did not let the new crude.exe start ($reason). The download may be damaged. Run the install command again."
}

function Write-CrudeFailureLog($Record) {
    # A script error that Crude did not expect (for example a missing value)
    # needs the installer's own position to be fixed. Keep it in a file for a
    # bug report; the person installing sees one plain sentence.
    try {
        $path = Join-Path ([IO.Path]::GetTempPath()) 'crude-install-error.log'
        $lines = @(
            "Time: $([DateTime]::UtcNow.ToString('o'))",
            "PowerShell: $($PSVersionTable.PSVersion) $($PSVersionTable.PSEdition)",
            "Language mode: $($ExecutionContext.SessionState.LanguageMode)",
            "Smart App Control: $(Get-CrudeSmartAppControl)",
            "Location: $((Get-Location).Path)",
            "Error: $($Record.Exception.GetType().FullName): $($Record.Exception.Message)",
            "Error ID: $($Record.FullyQualifiedErrorId)",
            "Position: $($Record.InvocationInfo.PositionMessage)",
            'Stack:',
            [string] $Record.ScriptStackTrace
        )
        [IO.File]::WriteAllText($path, ($lines -join [Environment]::NewLine))
        return $path
    } catch { return $null }
}

function Test-CrudeUnexpectedError($Record) {
    # A sentence the installer throws on purpose is the message itself. Any
    # other PowerShell runtime error is a defect in the installer.
    $exception = $Record.Exception
    return ($exception -is [Management.Automation.RuntimeException]) -and -not $exception.WasThrownFromThrowStatement
}

function Test-CrudeInteractive {
    try {
        if (-not [Environment]::UserInteractive -or $Host.Name -ne 'ConsoleHost' -or [Console]::IsInputRedirected -or [Console]::IsOutputRedirected) { return $false }
        foreach ($argument in [Environment]::GetCommandLineArgs()) {
            if ($argument -match '^[-/]noni') { return $false }
        }
        return $true
    } catch { return $false }
}

function Confirm-CrudeWarning([switch] $Accepted) {
    Write-Host 'Crude is in active development. It changes files and runs commands.'
    Write-Host 'Bugs and agent mistakes can lose work. Commit and back up important work.'
    Write-Host ''
    # Only a person at a terminal is asked. An unattended install continues;
    # -Yes only skips the question.
    if ($Accepted -or -not (Test-CrudeInteractive)) { return }
    $answer = Read-Host 'Install anyway? [y/N]'
    if ($answer -notmatch '^(?i)y(es)?$') {
        throw 'You did not accept the warning. Nothing was installed.'
    }
}

function Confirm-CrudeQuestion([string] $Question, [bool] $DefaultYes = $false) {
    if (-not (Test-CrudeInteractive)) { return $false }
    $hint = if ($DefaultYes) { '[Y/n]' } else { '[y/N]' }
    $answer = Read-Host "$Question $hint"
    if (-not $answer) { return $DefaultYes }
    return [bool] ($answer -match '^(?i)y(es)?$')
}

function Get-CrudeArchitecture {
    # The runtime answer is right under emulation. A PowerShell that resolves
    # the type without this property gives no answer, so the environment
    # decides, and a missing answer never stops the install with a null error.
    $runtimeInfo = 'System.Runtime.InteropServices.RuntimeInformation' -as [type]
    if ($runtimeInfo) {
        $architecture = try { [string] $runtimeInfo::OSArchitecture } catch { '' }
        if ($architecture) { return $architecture }
    }
    $architecture = [Environment]::GetEnvironmentVariable('PROCESSOR_ARCHITECTURE', [EnvironmentVariableTarget]::Machine)
    if (-not $architecture) { $architecture = $env:PROCESSOR_ARCHITEW6432 }
    if (-not $architecture) { $architecture = $env:PROCESSOR_ARCHITECTURE }
    return $architecture
}

function Assert-CrudeUserSession {
    if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) { return }
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    try {
        $principal = New-Object Security.Principal.WindowsPrincipal($identity)
        if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
            throw 'Open PowerShell without Run as administrator. Run the install command there. Nothing was installed.'
        }
    } finally { $identity.Dispose() }
}

function Assert-CrudePlatform {
    if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) {
        throw 'Unsupported platform. This installer supports Windows x64 (AMD64) only; use install.sh on Linux.'
    }
    $architecture = Get-CrudeArchitecture
    if (-not [Environment]::Is64BitOperatingSystem -or $architecture -inotmatch '^(AMD64|X64)$') {
        throw "Unsupported Windows architecture '$architecture'. Crude releases support Windows x64 (AMD64) only, not ARM64 or 32-bit Windows."
    }
}

function Assert-CrudeVersion([string] $Tag) {
    if ($Tag -cnotmatch '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$') {
        throw "Invalid version '$Tag'. Expected vMAJOR.MINOR.PATCH with an optional SemVer prerelease (for example v1.2.3-rc.1)."
    }
    if ($Matches[4]) {
        foreach ($part in $Matches[4].Split('.')) {
            if ($part -cmatch '^0[0-9]+$') { throw "Invalid version '$Tag': numeric prerelease identifiers cannot have leading zeroes." }
        }
    }
}

function Assert-CrudeHttps([Uri] $Uri) {
    if (-not $Uri.IsAbsoluteUri -or $Uri.Scheme -cne 'https' -or $Uri.UserInfo) {
        throw 'Downloads and redirects must use absolute HTTPS URLs without embedded credentials.'
    }
}

function Get-CrudeAccept([Uri] $Uri) {
    # The GitHub API picks the representation from Accept, and a JSON entry
    # outranks an octet-stream entry with a quality weight below 1, so an asset
    # URL must ask for bytes alone. A download URL ignores this header.
    if ($Uri.AbsolutePath -like '*/releases/assets/*') { return 'application/octet-stream' }
    return 'application/vnd.github+json, application/octet-stream;q=0.9, */*;q=0.8'
}

function Invoke-CrudeDownloadAttempt([Uri] $Uri, [string] $Destination, [long] $MaximumBytes, [int] $TimeoutSeconds = 120) {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $limit = $TimeoutSeconds * 1000
    for ($redirect = 0; $redirect -le 5; $redirect++) {
        Assert-CrudeHttps $Uri
        $remaining = $limit - [int] $clock.ElapsedMilliseconds
        if ($remaining -le 0) { throw "Download exceeded the $TimeoutSeconds-second attempt limit." }
        $request = [Net.HttpWebRequest] [Net.WebRequest]::Create($Uri)
        $request.Method = 'GET'
        $request.UserAgent = 'Crude-Release-Installer'
        $request.Accept = Get-CrudeAccept $Uri
        $request.AllowAutoRedirect = $false
        $request.Timeout = [Math]::Min(30000, $remaining)
        $request.ReadWriteTimeout = [Math]::Min(30000, $remaining)
        $response = $null
        $inputStream = $null
        $outputStream = $null
        try {
            $response = [Net.HttpWebResponse] $request.GetResponse()
            $status = [int] $response.StatusCode
            if ($status -in @(301, 302, 303, 307, 308)) {
                if ($redirect -eq 5 -or -not $response.Headers['Location']) { throw 'Too many redirects or missing redirect location.' }
                $Uri = [Uri]::new($Uri, $response.Headers['Location'])
                Assert-CrudeHttps $Uri
                continue
            }
            if ($status -ne 200) { throw "Unexpected HTTP status $status." }
            if ($response.ContentLength -gt $MaximumBytes) { throw 'Download is larger than the permitted release asset size.' }
            $inputStream = $response.GetResponseStream()
            $outputStream = [IO.File]::Open($Destination, [IO.FileMode]::Create, [IO.FileAccess]::Write, [IO.FileShare]::None)
            $buffer = New-Object byte[] 65536
            [long] $total = 0
            while ($true) {
                $remaining = $limit - [int] $clock.ElapsedMilliseconds
                if ($remaining -le 0) { throw "Download exceeded the $TimeoutSeconds-second attempt limit." }
                if ($inputStream.CanTimeout) { $inputStream.ReadTimeout = [Math]::Min(30000, $remaining) }
                $read = $inputStream.Read($buffer, 0, $buffer.Length)
                if ($read -eq 0) { break }
                $total += $read
                if ($total -gt $MaximumBytes -or $clock.ElapsedMilliseconds -gt $limit) {
                    throw "Download exceeded the size or $TimeoutSeconds-second attempt limit."
                }
                $outputStream.Write($buffer, 0, $read)
            }
            if ($response.ContentLength -ge 0 -and $total -ne $response.ContentLength) { throw 'The download ended before the complete response was received.' }
            $outputStream.Flush($true)
            return
        } finally {
            if ($outputStream) { $outputStream.Dispose() }
            if ($inputStream) { $inputStream.Dispose() }
            if ($response) { $response.Dispose() }
            $request.Abort()
        }
    }
}

function Get-CrudeDownload([Uri] $Uri, [string] $Destination, [long] $MaximumBytes = 536870912, [int] $TimeoutSeconds = 120) {
    Assert-CrudeHttps $Uri
    for ($attempt = 1; $attempt -le 3; $attempt++) {
        try {
            Invoke-CrudeDownloadAttempt $Uri $Destination $MaximumBytes $TimeoutSeconds
            return
        } catch {
            if ([IO.File]::Exists($Destination)) { [IO.File]::Delete($Destination) }
            if ($attempt -eq 3) { throw "Could not download $Uri after 3 attempts: $(Get-CrudeReason $_.Exception)" }
            Start-Sleep -Seconds $attempt
        }
    }
}

function Get-CrudeRelease([string] $Repository, [string] $Version, [string] $WorkDir) {
    $endpoint = 'latest'
    if ($Version) { $endpoint = "tags/$Version" }
    $metadata = Join-Path $WorkDir 'release.json'
    try {
        Get-CrudeDownload "https://api.github.com/repos/$Repository/releases/$endpoint" $metadata 4194304
    } catch {
        $requested = if ($Version) { "release '$Version'" } else { 'the latest release' }
        throw "Could not read $requested for '$Repository'. Check its Releases page on GitHub.`nDetails: $(Get-CrudeReason $_.Exception)"
    }
    try { $release = [IO.File]::ReadAllText($metadata) | ConvertFrom-Json -ErrorAction Stop } catch { throw 'Could not read the release information from GitHub.' }
    if (-not $release -or -not $release.tag_name) { throw 'GitHub did not return a release version. Check the Releases page for a published version.' }
    $tag = [string] $release.tag_name
    Assert-CrudeVersion $tag
    if ($Version -and $tag -cne $Version) { throw "GitHub returned tag '$tag', not the requested '$Version'." }
    if ($release.draft -or (-not $Version -and ($release.prerelease -or $tag.Contains('-')))) {
        throw 'The latest public release must be stable and published. Use -Version to select a published prerelease explicitly.'
    }
    $assetName = "crude_${tag}_windows_amd64.zip"
    $baseUrl = "https://github.com/$Repository/releases/download/$tag"
    $assetUrls = @{}
    foreach ($name in @($assetName, 'SHA256SUMS')) {
        $assets = @($release.assets | Where-Object { $_.name -ceq $name })
        if ($assets.Count -ne 1) { throw "Release '$tag' must contain exactly one '$name' asset; found $($assets.Count)." }
        if ($assets[0].browser_download_url -cne "$baseUrl/$name") { throw "Release asset '$name' has an unexpected download URL." }
        # The public download path can fail while the API asset path still
        # serves the same bytes. Keep it as a second source for this exact name.
        if (([string] $assets[0].url) -cmatch '^https://api\.github\.com/repos/[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*/releases/assets/[0-9]+$') {
            $assetUrls[$name] = [string] $assets[0].url
        }
    }
    return [pscustomobject] @{ Tag = $tag; AssetName = $assetName; BaseUrl = $baseUrl; AssetUrls = $assetUrls; From = $null }
}

function Get-CrudeLocalRelease([string] $Version, [string] $From) {
    # The caller already downloaded and checked these files. The checksum in
    # the folder still decides what is accepted.
    if (-not $Version) { throw '-From needs -Version.' }
    if (-not [IO.Path]::IsPathRooted($From) -or -not [IO.Directory]::Exists($From)) { throw '-From needs the full path of a folder.' }
    return [pscustomobject] @{ Tag = $Version; AssetName = "crude_${Version}_windows_amd64.zip"; BaseUrl = $null; AssetUrls = @{}; From = $From }
}

function Get-CrudeReleaseFile($Release, [string] $Name, [string] $Destination, [long] $MaximumBytes) {
    if ($Release.From) {
        $source = Join-Path $Release.From $Name
        if (-not [IO.File]::Exists($source)) { throw "The folder '$($Release.From)' has no '$Name'." }
        [IO.File]::Copy($source, $Destination, $true)
        return
    }
    # Resolving the release already proved that api.github.com answers, and the
    # published download path can fail on a network that carries every other
    # GitHub request. So try the API asset first and keep the published path as
    # the second source. The pinned checksum still decides what is accepted.
    $sources = @()
    if ($Release.AssetUrls -and $Release.AssetUrls.ContainsKey($Name)) { $sources += $Release.AssetUrls[$Name] }
    $sources += "$($Release.BaseUrl)/$Name"
    $failure = $null
    foreach ($source in $sources) {
        try {
            Get-CrudeDownload $source $Destination $MaximumBytes
            return
        } catch {
            $failure = Get-CrudeReason $_.Exception
            if ([IO.File]::Exists($Destination)) { [IO.File]::Delete($Destination) }
        }
    }
    throw $failure
}

function Get-CrudeHash([string] $Path) {
    # Windows PowerShell 5.1 can be present without the module that carries
    # Get-FileHash, so hash the bytes with the runtime itself.
    $stream = [IO.File]::Open($Path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    try {
        $sha = [System.Security.Cryptography.SHA256]::Create()
        try { return ([BitConverter]::ToString($sha.ComputeHash($stream)) -replace '-', '').ToLowerInvariant() }
        finally { $sha.Dispose() }
    } finally { $stream.Dispose() }
}

function Assert-CrudeChecksum([string] $Archive, [string] $Checksums, [string] $AssetName) {
    $entries = New-Object 'System.Collections.Generic.List[string]'
    foreach ($line in [IO.File]::ReadAllLines($Checksums)) {
        if (-not $line.Trim()) { continue }
        if ($line -cnotmatch '^([0-9A-Fa-f]{64}) [ *](.+)$') { throw 'SHA256SUMS contains an invalid checksum record.' }
        if ($Matches[2] -ceq $AssetName) { $entries.Add($Matches[1].ToLowerInvariant()) }
    }
    if ($entries.Count -ne 1) { throw "SHA256SUMS must contain exactly one checksum for '$AssetName'; found $($entries.Count)." }
    if ((Get-CrudeHash $Archive) -cne $entries[0]) { throw "SHA-256 checksum mismatch for '$AssetName'. Nothing has been installed." }
}

function Expand-CrudeArchive([string] $Archive, [string] $Destination) {
    Add-Type -AssemblyName System.IO.Compression -ErrorAction Stop
    Add-Type -AssemblyName System.IO.Compression.FileSystem -ErrorAction Stop
    $zip = [IO.Compression.ZipFile]::OpenRead($Archive)
    try {
        $seen = New-Object 'System.Collections.Generic.HashSet[string]' ([StringComparer]::OrdinalIgnoreCase)
        $files = New-Object 'System.Collections.Generic.List[string]'
        [long] $totalSize = 0
        if ($zip.Entries.Count -gt 4096) { throw 'Release archive has too many entries.' }
        foreach ($entry in $zip.Entries) {
            $name = $entry.FullName.Replace('\', '/')
            $isDirectory = $name.EndsWith('/')
            if ($isDirectory) { $name = $name.Substring(0, $name.Length - 1) }
            if (-not $name -or $name.StartsWith('/') -or $name -match '[\x00-\x1f\x7f<>:"|?*]') { throw "Unsafe archive path '$($entry.FullName)'." }
            foreach ($part in $name.Split('/')) {
                if (-not $part -or $part -in @('.', '..') -or $part.EndsWith('.') -or $part.EndsWith(' ') -or $part -match '^(CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)') {
                    throw "Unsafe archive path '$($entry.FullName)'."
                }
            }
            if (-not $seen.Add($name)) { throw "Duplicate archive path '$name'." }
            $mode = ($entry.ExternalAttributes -shr 16) -band 61440
            if ($mode -notin @(0, 16384, 32768) -or ($entry.ExternalAttributes -band 1024)) { throw "Archive links or special files are not allowed: '$name'." }
            if ($name -cnotin @('crude.exe', 'LICENSE-MIT', 'LICENSE-APACHE', 'README.md', 'crude-icon.png', 'crude-icon.svg', 'crude-icon.ico', 'licenses', 'fonts') -and -not $name.StartsWith('licenses/', [StringComparison]::Ordinal) -and -not $name.StartsWith('fonts/', [StringComparison]::Ordinal)) {
                throw "Unexpected release archive path '$name'."
            }
            $folder = $name -ceq 'licenses' -or $name.StartsWith('licenses/') -or $name -ceq 'fonts' -or $name.StartsWith('fonts/')
            if (($isDirectory -and ($entry.Length -ne 0 -or -not $folder)) -or (-not $isDirectory -and $name -cin @('licenses', 'fonts'))) {
                throw "Invalid release archive directory '$name'."
            }
            $totalSize += $entry.Length
            if ($totalSize -gt 1073741824) { throw 'Expanded release archive exceeds 1 GiB.' }
            if (-not $isDirectory) { $files.Add($name) }
        }
        foreach ($required in @('crude.exe', 'LICENSE-MIT', 'LICENSE-APACHE', 'README.md')) {
            if (-not $files.Contains($required)) { throw "Release archive is missing root '$required'." }
        }
        if (@($files | Where-Object { $_.StartsWith('licenses/') }).Count -eq 0) { throw 'Release archive is missing third-party licenses/ notices.' }
        [void] [IO.Directory]::CreateDirectory($Destination)
        $root = [IO.Path]::GetFullPath($Destination) + [IO.Path]::DirectorySeparatorChar
        foreach ($entry in $zip.Entries) {
            $relative = $entry.FullName.Replace('\', '/').Replace('/', [IO.Path]::DirectorySeparatorChar)
            $target = [IO.Path]::GetFullPath((Join-Path $Destination $relative))
            if (-not $target.StartsWith($root, [StringComparison]::OrdinalIgnoreCase)) { throw 'Archive path escapes the extraction directory.' }
            if ($relative.EndsWith([string] [IO.Path]::DirectorySeparatorChar)) { [void] [IO.Directory]::CreateDirectory($target); continue }
            [void] [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($target))
            $source = $entry.Open()
            $output = $null
            try {
                $output = [IO.File]::Open($target, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
                $buffer = New-Object byte[] 65536
                [long] $written = 0
                while (($read = $source.Read($buffer, 0, $buffer.Length)) -gt 0) {
                    $written += $read
                    if ($written -gt $entry.Length) { throw "Archive entry expands beyond its declared size: '$relative'." }
                    $output.Write($buffer, 0, $read)
                }
                if ($written -ne $entry.Length) { throw "Truncated archive entry: '$relative'." }
            } finally {
                if ($output) { $output.Dispose() }
                $source.Dispose()
            }
        }
        return $files.ToArray()
    } finally { $zip.Dispose() }
}

# GDI and ProcessStartInfo still limit file names even with an extended path.
# Keep the full name for file operations and permanent font registrations.
function Get-CrudeNativePath([string] $Path) {
    if ($Path.Length -ge 260 -and $Path -match '^[A-Za-z]:\\') {
        if (-not ('CrudeShortPath' -as [type])) {
            Add-Type -Name CrudeShortPath -Namespace '' -MemberDefinition @'
[DllImport("kernel32.dll", CharSet = CharSet.Unicode)] public static extern uint GetShortPathNameW(string path, System.Text.StringBuilder result, uint length);
'@
        }
        $short = New-Object Text.StringBuilder 260
        $count = [CrudeShortPath]::GetShortPathNameW(('\\?\' + $Path), $short, 260)
        if ($count -eq 0 -or $count -ge 260) { throw 'The installation path is too long. Choose a shorter folder with -InstallDir.' }
        $Path = $short.ToString()
    }
    return $Path
}

function Get-CrudeCandidateVersion([string] $Executable) {
    $start = New-Object Diagnostics.ProcessStartInfo
    $start.FileName = Get-CrudeNativePath $Executable
    $start.Arguments = '--version'
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $process = New-Object Diagnostics.Process
    $process.StartInfo = $start
    try {
        try { $started = $process.Start() } catch {
            throw (Get-CrudeStartFailure $_.Exception)
        }
        if (-not $started) { throw 'Could not start the release candidate for --version verification.' }
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        if (-not $process.WaitForExit(10000)) {
            # Only the newly downloaded --version probe is ours to terminate.
            $process.Kill()
            [void] $process.WaitForExit(5000)
            throw 'The release candidate did not answer --version within 10 seconds.'
        }
        if (-not $stdout.Wait(5000) -or -not $stderr.Wait(5000)) { throw 'The release candidate did not close its --version output streams.' }
        if ($process.ExitCode -ne 0 -or $stderr.GetAwaiter().GetResult()) { throw 'The release candidate failed --version verification.' }
        return $stdout.GetAwaiter().GetResult()
    } finally { $process.Dispose() }
}

function Assert-CrudeCandidate([string] $Executable, [string] $Tag) {
    $output = Get-CrudeCandidateVersion $Executable
    $pattern = '\Acrude ' + [Regex]::Escape($Tag) + ' \([0-9A-Fa-f]{40}; (?<date>[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z); windows/amd64\)\r?\n?\z'
    if ($output -cnotmatch $pattern) { throw "The release candidate's --version does not identify crude $Tag (commit; date; windows/amd64)." }
    try { [void] [DateTime]::ParseExact($Matches['date'], "yyyy-MM-dd'T'HH:mm:ss'Z'", [Globalization.CultureInfo]::InvariantCulture) } catch { throw 'The release candidate has an invalid release date.' }
}

function Assert-CrudeNotReparsePoint([string] $Path) {
    while ($Path) {
        $item = Get-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
        if ($item -and ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { throw "Refusing to replace a symbolic link or junction: '$Path'." }
        $Path = [IO.Path]::GetDirectoryName($Path)
    }
}

function New-CrudeFileTransaction([string] $Payload, [string] $InstallDir, [string[]] $Files, [string] $WorkDir) {
    $transaction = [pscustomobject] @{
        Changes = New-Object 'System.Collections.Generic.List[object]'
        Directories = New-Object 'System.Collections.Generic.List[string]'
    }
    $ordered = @($Files | Where-Object { $_ -cne 'crude.exe' } | Sort-Object) + @('crude.exe')
    foreach ($relative in $ordered) {
        $relative = $relative.Replace('/', [IO.Path]::DirectorySeparatorChar)
        $target = Join-Path $InstallDir $relative
        Assert-CrudeNotReparsePoint $target
        if ([IO.Directory]::Exists($target)) { throw "An installation file conflicts with an existing directory: '$target'." }
        $parent = [IO.Path]::GetDirectoryName($target)
        while ($parent -and $parent.Length -ge $InstallDir.Length) {
            Assert-CrudeNotReparsePoint $parent
            if ([IO.File]::Exists($parent)) { throw "An installation directory conflicts with an existing file: '$parent'." }
            $parent = [IO.Path]::GetDirectoryName($parent)
        }
        $source = Join-Path $Payload $relative
        $newHash = Get-CrudeHash $source
        $oldHash = $null
        if ([IO.File]::Exists($target)) { $oldHash = Get-CrudeHash $target }
        if ($oldHash -ceq $newHash) { continue }
        $transaction.Changes.Add([pscustomobject] @{
            Source = $source; Target = $target; OldHash = $oldHash; NewHash = $newHash
            Backup = Join-Path $WorkDir ([Guid]::NewGuid().ToString('N') + '.backup'); Applied = $false
        })
    }
    return $transaction
}

function Set-CrudeFiles($Transaction) {
    foreach ($change in $Transaction.Changes) {
        $missing = New-Object 'System.Collections.Generic.List[string]'
        $parent = [IO.Path]::GetDirectoryName($change.Target)
        while (-not [IO.Directory]::Exists($parent)) { $missing.Add($parent); $parent = [IO.Path]::GetDirectoryName($parent) }
        for ($i = $missing.Count - 1; $i -ge 0; $i--) {
            [void] [IO.Directory]::CreateDirectory($missing[$i])
            $Transaction.Directories.Add($missing[$i])
        }
        Assert-CrudeNotReparsePoint $change.Target
        if ($change.OldHash) {
            if ((Get-CrudeHash $change.Target) -cne $change.OldHash) { throw "Installation file changed during the update: '$($change.Target)'." }
            [IO.File]::Replace($change.Source, $change.Target, $change.Backup)
        } else {
            [IO.File]::Move($change.Source, $change.Target)
        }
        $change.Applied = $true
    }
}

function Undo-CrudeFiles($Transaction) {
    $failures = New-Object 'System.Collections.Generic.List[string]'
    for ($i = $Transaction.Changes.Count - 1; $i -ge 0; $i--) {
        $change = $Transaction.Changes[$i]
        if (-not $change.Applied) { continue }
        try {
            Assert-CrudeNotReparsePoint $change.Target
            if ((Get-CrudeHash $change.Target) -cne $change.NewHash) { throw 'File changed after installation; refusing to overwrite later work.' }
            if ($change.OldHash) {
                # A real path avoids PowerShell binding $null to an empty string
                # for File.Replace's backup operand on some runtimes.
                [IO.File]::Replace($change.Backup, $change.Target, ($change.Backup + '.replaced'))
            } else { [IO.File]::Delete($change.Target) }
            $change.Applied = $false
        } catch { $failures.Add("$($change.Target): $(Get-CrudeReason $_.Exception)") }
    }
    for ($i = $Transaction.Directories.Count - 1; $i -ge 0; $i--) {
        $directory = $Transaction.Directories[$i]
        if ([IO.Directory]::Exists($directory) -and [IO.Directory]::GetFileSystemEntries($directory).Length -eq 0) { [IO.Directory]::Delete($directory) }
    }
    if ($failures.Count) { throw ($failures -join '; ') }
}

function Get-CrudeUserPath {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $false)
    if (-not $key) { return $null }
    try {
        # Environment.GetEnvironmentVariable expands REG_EXPAND_SZ on PS5.1;
        # read raw so %USERPROFILE% and other user-owned tokens survive intact.
        $value = $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        if ($null -ne $value -and $value -isnot [string]) { throw 'User PATH must be a string registry value.' }
        return $value
    } finally { $key.Dispose() }
}

function Get-CrudeUserPathKind {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $false)
    if (-not $key) { return [Microsoft.Win32.RegistryValueKind]::String }
    try {
        if ($key.GetValueNames() -icontains 'Path') {
            $kind = $key.GetValueKind('Path')
            if ($kind -notin @([Microsoft.Win32.RegistryValueKind]::String, [Microsoft.Win32.RegistryValueKind]::ExpandString)) { throw 'User PATH must be REG_SZ or REG_EXPAND_SZ.' }
            return $kind
        }
        return [Microsoft.Win32.RegistryValueKind]::String
    } finally { $key.Dispose() }
}

function Set-CrudeUserPath([AllowNull()] [string] $Value, [Microsoft.Win32.RegistryValueKind] $Kind) {
    # The Environment API handles persistence and the environment-change notice.
    [Environment]::SetEnvironmentVariable('Path', $Value, [EnvironmentVariableTarget]::User)
    if ($Value -and $Kind -eq [Microsoft.Win32.RegistryValueKind]::ExpandString) {
        $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
        try {
            if ($key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames) -cne $Value) { throw 'User PATH changed before restoring its expandable value kind.' }
            # SetEnvironmentVariable writes REG_SZ. Restore the existing kind so
            # Windows still expands the raw tokens in future terminal processes.
            $key.SetValue('Path', $Value, $Kind)
        } finally { if ($key) { $key.Dispose() } }
    }
}

function Add-CrudePathEntry([AllowNull()] [string] $Path, [string] $Directory) {
    $wanted = $Directory.Replace('/', '\').TrimEnd('\')
    foreach ($entry in ($Path -split ';')) {
        $normalized = [Environment]::ExpandEnvironmentVariables($entry.Trim().Trim('"')).Replace('/', '\').TrimEnd('\')
        if ([string]::Equals($normalized, $wanted, [StringComparison]::OrdinalIgnoreCase)) { return $Path }
    }
    if (-not $Path) { return $Directory }
    if ($Path.EndsWith(';')) { return $Path + $Directory }
    return $Path + ';' + $Directory
}

function New-CrudePathTransaction([string] $InstallDir) {
    $user = Get-CrudeUserPath
    return [pscustomobject] @{
        OldUser = $user; NewUser = Add-CrudePathEntry $user $InstallDir; UserKind = Get-CrudeUserPathKind; UserAttempted = $false
        OldProcess = $env:Path; NewProcess = Add-CrudePathEntry $env:Path $InstallDir; ProcessAttempted = $false
    }
}

function Set-CrudePath($Transaction) {
    if ($Transaction.NewUser -cne $Transaction.OldUser) {
        if ((Get-CrudeUserPath) -cne $Transaction.OldUser -or (Get-CrudeUserPathKind) -ne $Transaction.UserKind) { throw 'User PATH changed during installation; retry without overwriting that change.' }
        $Transaction.UserAttempted = $true
        Set-CrudeUserPath $Transaction.NewUser $Transaction.UserKind
    }
    if ($Transaction.NewProcess -cne $Transaction.OldProcess) {
        if ($env:Path -cne $Transaction.OldProcess) { throw 'Process PATH changed during installation.' }
        $Transaction.ProcessAttempted = $true
        $env:Path = $Transaction.NewProcess
    }
}

function Undo-CrudePath($Transaction) {
    if ($Transaction.ProcessAttempted) {
        if ($env:Path -ceq $Transaction.NewProcess) { $env:Path = $Transaction.OldProcess } elseif ($env:Path -cne $Transaction.OldProcess) { throw 'Process PATH changed; refusing to overwrite later work.' }
    }
    if ($Transaction.UserAttempted) {
        $current = Get-CrudeUserPath
        if ($current -ceq $Transaction.NewUser) { Set-CrudeUserPath $Transaction.OldUser $Transaction.UserKind } elseif ($current -cne $Transaction.OldUser) { throw 'User PATH changed; refusing to overwrite later work.' }
    }
}

function Get-CrudeInstalledProcesses([string[]] $Executables) {
    # Only processes that run this installation block the update. A window shows
    # the same program, so it is covered by the same check.
    $paths = @{}
    foreach ($executable in $Executables) {
        if ($executable) { $paths[[IO.Path]::GetFullPath($executable)] = $true }
    }
    $list = New-Object 'System.Collections.Generic.List[object]'
    $names = @($paths.Keys | ForEach-Object { [IO.Path]::GetFileName($_) } | Sort-Object -Unique)
    if (-not $names.Count) { return $list.ToArray() }
    $filter = ($names | ForEach-Object { "Name = '$_'" }) -join ' OR '
    try {
        foreach ($process in (Get-CimInstance -ClassName Win32_Process -Filter $filter -ErrorAction Stop)) {
            if ($process.ExecutablePath -and $paths.ContainsKey([IO.Path]::GetFullPath($process.ExecutablePath))) {
                $list.Add($process)
            }
        }
    } catch {
        # Windows can refuse process discovery. The file transaction then reports
        # a locked program instead of stopping anything silently.
    }
    return $list.ToArray()
}

function Confirm-CrudeStop([string[]] $Executables, [switch] $Stop, [switch] $NoStop) {
    # The answer comes before the download; the program is signalled only after
    # the new one is verified.
    $running = @(Get-CrudeInstalledProcesses $Executables)
    if (-not $running.Count) { return 'none' }
    if ($NoStop) { return 'keep' }
    if (-not $Stop) {
        $question = "Crude is running ($($running.Count) processes). Stop it now? Open sessions and windows end. Unsaved editor text stays in History"
        if (-not (Confirm-CrudeQuestion $question $false)) {
            throw 'Crude is still running. Close it and run this installer again, or add -Stop.'
        }
    }
    return 'go'
}

function Stop-CrudeProcess([string[]] $Executables, [switch] $Force) {
    $running = @(Get-CrudeInstalledProcesses $Executables)
    if (-not $running.Count) { return }
    $ids = @($running | ForEach-Object { [int] $_.ProcessId })
    foreach ($id in $ids) { Stop-Process -Id $id -ErrorAction SilentlyContinue }
    $deadline = [DateTime]::UtcNow.AddSeconds(10)
    while ([DateTime]::UtcNow -lt $deadline -and @($ids | Where-Object { Get-Process -Id $_ -ErrorAction SilentlyContinue }).Count) {
        Start-Sleep -Milliseconds 250
    }
    $left = @($ids | Where-Object { Get-Process -Id $_ -ErrorAction SilentlyContinue })
    if ($left.Count) {
        if (-not $Force -and -not (Confirm-CrudeQuestion 'Crude did not stop. Force it to stop? Unsaved work in open files can be lost' $false)) {
            throw 'Crude is still running. Nothing was installed.'
        }
        foreach ($id in $left) { Stop-Process -Id $id -Force -ErrorAction SilentlyContinue }
        Start-Sleep -Seconds 1
        $left = @($ids | Where-Object { Get-Process -Id $_ -ErrorAction SilentlyContinue })
        if ($left.Count) { throw 'Crude is still running. Nothing was installed.' }
    }
    Write-CrudeStep (Mark 'check') 'Stop' 'Crude is closed'
}

function Get-CrudeGitPaths {
    # Git Bash is what makes an agent command fast and reliable on Windows.
    # A copy installed for this user only needs no elevation and no PATH entry.
    $crudeHome = Join-Path $env:LOCALAPPDATA 'Crude'
    $root = Join-Path $crudeHome 'git'
    return [pscustomobject] @{
        Home = $crudeHome
        Root = $root
        ReleaseUrl = 'https://github.com/git-for-windows/git/releases/download/v2.56.0.windows.4'
        Asset = 'PortableGit-2.56.0.4-64-bit.7z.exe'
        # The API asset path is tried first because resolving a Crude release has
        # already proved that api.github.com answers. The pinned checksum still
        # decides what is accepted.
        AssetApi = 'https://api.github.com/repos/git-for-windows/git/releases/assets/677312658'
        Sha256 = 'b1f3e52216e2ed6882d1bebfd4d3fdf319bec40d2edbbf9fd26ec4fd3fce7ed1'
        Bash = Join-Path $root 'bin\bash.exe'
    }
}

function Get-CrudeGitShell {
    # The user's own Git Bash is used first, exactly as Crude finds it.
    # System32\bash.exe starts WSL, so a PATH bash is never used.
    $bases = @($env:ProgramFiles, $env:ProgramW6432, ${env:ProgramFiles(x86)}, (Join-Path $env:LOCALAPPDATA 'Programs'))
    foreach ($base in $bases) {
        if (-not $base) { continue }
        $candidate = Join-Path $base 'Git\bin\bash.exe'
        if ([IO.File]::Exists($candidate)) { return $candidate }
    }
    $git = Get-Command git.exe -ErrorAction SilentlyContinue
    if ($git -and $git.Source) {
        $candidate = Join-Path (Split-Path (Split-Path $git.Source -Parent) -Parent) 'bin\bash.exe'
        if ([IO.File]::Exists($candidate)) { return $candidate }
    }
    $paths = Get-CrudeGitPaths
    if ([IO.File]::Exists($paths.Bash)) { return $paths.Bash }
    return $null
}

function Expand-CrudeGitShell([string] $Setup, [string] $Destination) {
    # The pinned package is a 7-Zip self-extractor. -o names the folder and -y
    # answers every prompt, so it unpacks without a window and without a click.
    [void] [IO.Directory]::CreateDirectory($Destination)
    $start = New-Object Diagnostics.ProcessStartInfo
    $start.FileName = $Setup
    $start.Arguments = '-o"' + $Destination + '" -y'
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $process = New-Object Diagnostics.Process
    $process.StartInfo = $start
    try {
        if (-not $process.Start()) { throw 'The Git Shell package did not start.' }
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        if (-not $process.WaitForExit(300000)) {
            $process.Kill()
            [void] $process.WaitForExit(5000)
            throw 'The Git Shell package did not finish unpacking in five minutes.'
        }
        if ($process.ExitCode -ne 0) { throw 'The Git Shell package could not unpack.' }
        [void] $stdout.Wait(5000)
        [void] $stderr.Wait(5000)
    } finally { $process.Dispose() }
    if (-not [IO.File]::Exists((Join-Path $Destination 'bin\bash.exe'))) {
        throw 'The Git Shell package is missing bin\bash.exe.'
    }
}

function Assert-CrudeGitShell([string] $Bash) {
    $start = New-Object Diagnostics.ProcessStartInfo
    $start.FileName = $Bash
    $start.Arguments = '--version'
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $process = New-Object Diagnostics.Process
    $process.StartInfo = $start
    try {
        if (-not $process.Start()) { throw 'The new Git Shell did not start.' }
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        if (-not $process.WaitForExit(30000)) {
            $process.Kill()
            [void] $process.WaitForExit(5000)
            throw 'The new Git Shell did not answer in 30 seconds.'
        }
        if ($process.ExitCode -ne 0) { throw 'The new Git Shell failed its start check.' }
        if (-not $stdout.Wait(5000) -or -not $stderr.Wait(5000)) { throw 'The new Git Shell did not close its output.' }
        if ($stdout.GetAwaiter().GetResult() -notmatch 'GNU bash') { throw 'The new Git Shell is not GNU bash.' }
    } finally { $process.Dispose() }
}

function Install-CrudeGitShell([string] $WorkDir) {
    # A shell that is already present needs no work and no words.
    if (Get-CrudeGitShell) { return 'present' }
    $paths = Get-CrudeGitPaths
    $unpack = Join-Path $paths.Home ('.git-' + [Guid]::NewGuid().ToString('N'))
    $previous = Join-Path $paths.Home ('.git-old-' + [Guid]::NewGuid().ToString('N'))
    try {
        [void] [IO.Directory]::CreateDirectory($paths.Home)
        $setup = Join-Path $WorkDir $paths.Asset
        # This package is larger than a Crude release, so it gets a longer
        # bounded attempt. It is still three attempts per source, and the
        # public path can fail while the API asset path still works.
        $failure = $null
        $downloaded = $false
        foreach ($source in @($paths.AssetApi, "$($paths.ReleaseUrl)/$($paths.Asset)")) {
            try {
                Get-CrudeDownload $source $setup 268435456 600
                $downloaded = $true
                break
            } catch {
                $failure = Get-CrudeReason $_.Exception
                if ([IO.File]::Exists($setup)) { [IO.File]::Delete($setup) }
            }
        }
        if (-not $downloaded) { throw $failure }
        if ((Get-CrudeHash $setup) -cne $paths.Sha256) { throw 'The downloaded Git Shell does not match its pinned checksum.' }
        Expand-CrudeGitShell $setup $unpack
        Assert-CrudeGitShell (Join-Path $unpack 'bin\bash.exe')
        # Put the new copy in place in one move, so a failure never leaves a
        # half-written shell that Crude would find on its next start.
        if ([IO.Directory]::Exists($paths.Root)) { [IO.Directory]::Move($paths.Root, $previous) }
        try {
            [IO.Directory]::Move($unpack, $paths.Root)
        } catch {
            if ([IO.Directory]::Exists($previous) -and -not [IO.Directory]::Exists($paths.Root)) { [IO.Directory]::Move($previous, $paths.Root) }
            throw
        }
        if ([IO.Directory]::Exists($previous)) { try { [IO.Directory]::Delete($previous, $true) } catch { } }
        return 'installed'
    } catch {
        return 'missing'
    } finally {
        if ([IO.Directory]::Exists($unpack)) { try { [IO.Directory]::Delete($unpack, $true) } catch { } }
    }
}

function Get-CrudeWindowPaths {
    $windowHome = Join-Path $env:LOCALAPPDATA 'Crude'
    return [pscustomobject] @{
        Home = $windowHome
        Root = Join-Path $windowHome 'window'
        # Windows Terminal reads one JSON fragment per application.
        Fragment = Join-Path $env:LOCALAPPDATA 'Microsoft\Windows Terminal\Fragments\Crude\crude.json'
        # A fixed identity keeps the menu entry and the profile pointing at the
        # same thing across updates.
        Guid = '{9f2b6c53-6a1e-4c31-9f0a-2b7d5c8e4a11}'
        # Nerd Fonts v3.5.1: the four styles the window uses, plus their license.
        FontSource = 'https://raw.githubusercontent.com/ryanoasis/nerd-fonts/b894ea7803af6aade63d60a4381e006098ec9c4d/patched-fonts/JetBrainsMono/Ligatures'
        FontSHA256 = [ordered] @{
            'OFL.txt' = '30f0c136e3c88e422d0791acd97238870f9054a9729bc34cf2ff0d4ed8cac4ad'
            'JetBrainsMonoNerdFont-Regular.ttf' = '1c680e8cde9fcf8b88a5605ce8d1fb94dd3fb15841f7ca7bf4c55664855e5611'
            'JetBrainsMonoNerdFont-Bold.ttf' = 'e490660ad75e0b152c93b1604c2ea1a4ea675f1b8a3fe0d005b1998568f99f1f'
            'JetBrainsMonoNerdFont-Italic.ttf' = '71d5466cc3ab31bee38b4e2c5cc99c2b41a749c4973ed4579b814ec992b0738e'
            'JetBrainsMonoNerdFont-BoldItalic.ttf' = '19a2e3af8ccf99954941ea07e0a29df27574500f12016d86d6c4c059b825ffe1'
        }
        UserFontFolder = Join-Path $env:LOCALAPPDATA 'Microsoft\Windows\Fonts'
        # The families the window asks for, in this order.
        FontFamilies = @('JetBrainsMono NF', 'JetBrainsMono Nerd Font')
        FontFaces = 'JetBrainsMonoNerdFont-*.ttf'
        ProfileFace = 'JetBrainsMono NF, Crude RTL'
        ProfileSize = 12
        RtlFamily = 'Crude RTL'
        Icon = Join-Path $windowHome 'crude.ico'
        Link = Join-Path $env:APPDATA 'Microsoft\Windows\Start Menu\Programs\Crude.lnk'
    }
}

function Get-CrudeWindowsTerminal {
    # The terminal Crude opens in. The execution alias keeps working across
    # terminal updates, so it is also what the menu entry points at.
    if ($env:LOCALAPPDATA) {
        $alias = Join-Path $env:LOCALAPPDATA 'Microsoft\WindowsApps\wt.exe'
        if ([IO.File]::Exists($alias)) { return $alias }
    }
    $command = Get-Command 'wt.exe' -ErrorAction SilentlyContinue
    if ($command -and $command.Source -and [IO.File]::Exists($command.Source)) { return $command.Source }
    return $null
}

function Confirm-CrudeWindow([switch] $Gui, [switch] $NoGui) {
    # The answer comes before the program download, so the question never waits
    # behind it.
    if ($NoGui) { return 'skip' }
    if ($Gui) { return 'install' }
    $paths = Get-CrudeWindowPaths
    if ([IO.File]::Exists($paths.Link)) { return 'install' }
    if (-not (Test-CrudeInteractive)) { return 'skip' }
    if (Confirm-CrudeQuestion 'Do you want the GUI version as well?' $true) { return 'install' }
    return 'skip'
}

function Get-CrudeFontFamily([string[]] $Families) {
    # Which of these families Windows can draw, and whether Windows answered at
    # all. A font this machine already has is used as it is; the window never
    # replaces or re-registers one.
    try {
        Add-Type -AssemblyName System.Drawing -ErrorAction Stop
        $collection = New-Object System.Drawing.Text.InstalledFontCollection
        try { $available = @($collection.Families | ForEach-Object { $_.Name }) } finally { $collection.Dispose() }
    } catch {
        return [pscustomobject] @{ Known = $false; Name = $null }
    }
    foreach ($family in $Families) {
        if ($available -contains $family) { return [pscustomobject] @{ Known = $true; Name = $family } }
    }
    return [pscustomobject] @{ Known = $true; Name = $null }
}

function Test-CrudeFontAvailable($Paths) {
    $lookup = Get-CrudeFontFamily $Paths.FontFamilies
    if ($lookup.Name) { return $true }
    # A single file (often a bold face) is not an installed family. The
    # publisher never overwrites an existing file or another registration.
    return $false
}

function Get-CrudeWindowFont($Paths) {
    $lookup = Get-CrudeFontFamily $Paths.FontFamilies
    if ($lookup.Name) { return $lookup.Name }
    # GDI can cache the old list until the next sign-in. The pinned regular
    # face and its exact per-user registration are independent evidence.
    $name = 'JetBrainsMonoNerdFont-Regular.ttf'
    $file = Join-Path $Paths.UserFontFolder $name
    if (-not [IO.File]::Exists($file) -or (Get-CrudeHash $file) -cne $Paths.FontSHA256[$name]) { return $null }
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($script:CrudeFontKey)
    if (-not $key) { return $null }
    try {
        if ($key.GetValue('JetBrainsMonoNerdFont-Regular (TrueType)') -ieq $file) { return 'JetBrainsMono NF' }
    } finally { $key.Dispose() }
    return $null
}

function Add-CrudeFontRegistration([string] $Folder, [string[]] $Names = $null) {
    # Register only these verified faces. Leave other registrations intact.
    $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($script:CrudeFontKey)
    if (-not $key) { throw 'the per-user font list could not be opened' }
    $registered = 0
    $loaded = $false
    try {
        foreach ($font in @(Get-ChildItem -LiteralPath $Folder -Filter '*.ttf' -File)) {
            if ($Names -and $Names -notcontains $font.Name) { continue }
            $name = $font.BaseName + ' (TrueType)'
            $current = $key.GetValue($name, $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            if ($null -ne $current -and -not [string]::Equals([string] $current, $font.FullName, [StringComparison]::OrdinalIgnoreCase)) {
                # Another copy of this face is registered. It is not ours to change.
                continue
            }
            if ($null -eq $current) { $registered++ }
            $key.SetValue($name, $font.FullName, [Microsoft.Win32.RegistryValueKind]::String)
            $loaded = (Add-CrudeFontResource $font.FullName) -or $loaded
        }
    } finally { $key.Dispose() }
    # One message announces every face: the Nerd Font has about a hundred,
    # and each wait can last two seconds.
    if ($loaded) { Publish-CrudeFontChange }
    return $registered
}

# Windows lists per-user fonts under this key; programs that start later
# load them from there.
$script:CrudeFontKey = 'Software\Microsoft\Windows NT\CurrentVersion\Fonts'

function Add-CrudeFontResource([string] $Path) {
    # Makes the face usable for this process without restarting Windows. A
    # failure here is not an install failure: Windows reads the per-user list
    # at the next sign-in.
    try {
        if (-not ('CrudeFontNative' -as [type])) {
            Add-Type -Name CrudeFontNative -Namespace '' -MemberDefinition @'
[DllImport("gdi32.dll", CharSet = CharSet.Unicode)] public static extern int AddFontResourceW(string file);
[DllImport("gdi32.dll", CharSet = CharSet.Unicode)] public static extern bool RemoveFontResourceW(string file);
[DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern System.IntPtr SendMessageTimeoutW(System.IntPtr window, uint message, System.UIntPtr wParam, System.IntPtr lParam, uint flags, uint timeout, out System.UIntPtr result);
'@
        }
        return [CrudeFontNative]::AddFontResourceW((Get-CrudeNativePath $Path)) -gt 0
    } catch { return $false }
}

function Remove-CrudeFontResource([string] $Path) {
    try {
        if ('CrudeFontNative' -as [type]) { [void] [CrudeFontNative]::RemoveFontResourceW((Get-CrudeNativePath $Path)) }
    } catch { }
}

function Publish-CrudeFontChange {
    # Programs that are already running, such as Windows Terminal, learn about
    # new fonts only from the font change message. One message covers every
    # face added since the last one.
    if (-not ('CrudeFontNative' -as [type])) { return }
    try {
        $result = [UIntPtr]::Zero
        # HWND_BROADCAST, WM_FONTCHANGE, SMTO_ABORTIFHUNG, two seconds.
        [void] [CrudeFontNative]::SendMessageTimeoutW([IntPtr] 0xffff, 0x001D, [UIntPtr]::Zero, [IntPtr]::Zero, 2, 2000, [ref] $result)
    } catch { }
}

function Install-CrudeWindowFonts($Paths, [string] $WorkDir) {
    if (Test-CrudeFontAvailable $Paths) { return }
    if (Get-CrudeWindowFont $Paths) { return }
    # Older Windows tar builds cannot read XZ. Verify the individual files
    # before writing to the user's font folder. Never replace an existing face.
    $stage = Join-Path $WorkDir 'window-fonts'
    $fonts = $Paths.UserFontFolder
    $moved = @{}
    try {
        [void] [IO.Directory]::CreateDirectory($stage)
        foreach ($name in $Paths.FontSHA256.Keys) {
            $file = Join-Path $stage $name
            Get-CrudeDownload "$($Paths.FontSource)/$name" $file 4194304
            if ((Get-CrudeHash $file) -cne $Paths.FontSHA256[$name]) { throw 'Nerd Font checksum mismatch.' }
        }
        [void] [IO.Directory]::CreateDirectory($fonts)
        foreach ($name in $Paths.FontSHA256.Keys) {
            $targetName = if ($name -ceq 'OFL.txt') { 'JetBrainsMonoNerdFont-OFL.txt' } else { $name }
            $target = Join-Path $fonts $targetName
            if ([IO.File]::Exists($target) -and (Get-CrudeHash $target) -ceq $Paths.FontSHA256[$name]) { continue }
            Assert-CrudeNotReparsePoint $target
            [IO.File]::Move((Join-Path $stage $name), $target)
            $moved[$target] = $Paths.FontSHA256[$name]
        }
    } catch {
        foreach ($target in $moved.Keys) {
            try { if ((Get-CrudeHash $target) -ceq $moved[$target]) { [IO.File]::Delete($target) } } catch { }
        }
        Write-CrudeStep (Mark 'warn') 'Font' 'Nerd Font not installed. Run the installer again to add it.'
        return
    }
    $faces = @($Paths.FontSHA256.Keys | Where-Object { $_ -like '*.ttf' })
    try { [void] (Add-CrudeFontRegistration $fonts $faces) } catch {
        Write-CrudeStep (Mark 'warn') 'Font' 'Could not register the Nerd Font. Icons may look wrong.'
    }
}

function Remove-CrudeFontRegistration([string] $Folder) {
    # Delete the per-user font values that point into this folder. Every other
    # value is left alone.
    if (-not $Folder) { return }
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($script:CrudeFontKey, $true)
    if (-not $key) { return }
    $root = [IO.Path]::GetFullPath($Folder)
    try {
        foreach ($name in @($key.GetValueNames())) {
            $value = $key.GetValue($name, $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            if ($value -isnot [string] -or -not $value) { continue }
            try { $full = [IO.Path]::GetFullPath($value) } catch { continue }
            if ($full.StartsWith($root, [StringComparison]::OrdinalIgnoreCase)) {
                try { $key.DeleteValue($name, $false) } catch { }
            }
        }
    } finally { $key.Dispose() }
}

function Get-CrudeWindowLegacyPrograms($Paths) {
    # Terminal programs that a window in this folder runs. A window holding one
    # of these cannot be replaced, so an update closes it with the program. A
    # terminal the user installed elsewhere is never in this list.
    $found = New-Object 'System.Collections.Generic.List[string]'
    if (-not [IO.Directory]::Exists($Paths.Root)) { return $found.ToArray() }
    foreach ($program in @(Get-ChildItem -LiteralPath $Paths.Root -Recurse -File -ErrorAction SilentlyContinue |
            Where-Object { $_.Name -in @('wezterm-gui.exe', 'wezterm.exe', 'crude-window.exe') })) {
        $found.Add($program.FullName)
    }
    return $found.ToArray()
}

function Remove-CrudeWindowLegacy($Paths) {
    # Remove a terminal, a configuration and font values that a window in this
    # folder does not use: its own terminal folder, wezterm.lua, the tools
    # folder, and a menu entry that opens them. Nothing outside Crude's own
    # folder is touched, and no font the user installed is removed.
    if (-not [IO.Directory]::Exists($Paths.Root)) { return }
    $legacy = @(Get-ChildItem -LiteralPath $Paths.Root -Directory -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -like 'wezterm-*' -or $_.Name -like '.unpack-*' -or $_.Name -like '.previous-*' -or $_.Name -eq 'tools' })
    $lua = Join-Path $Paths.Root 'wezterm.lua'
    if (-not $legacy.Count -and -not [IO.File]::Exists($lua) -and -not [IO.File]::Exists("$lua.new")) { return }
    # A menu entry that opens a removed program would stay behind.
    if ([IO.File]::Exists($Paths.Link)) {
        $target = ''
        try {
            $shell = New-Object -ComObject WScript.Shell
            try { $target = $shell.CreateShortcut($Paths.Link).TargetPath } finally { [void] [Runtime.InteropServices.Marshal]::ReleaseComObject($shell) }
        } catch { $target = '' }
        if ($target) {
            try {
                if ([IO.Path]::GetFullPath($target).StartsWith([IO.Path]::GetFullPath($Paths.Root), [StringComparison]::OrdinalIgnoreCase)) {
                    [IO.File]::Delete($Paths.Link)
                }
            } catch { }
        }
    }
    Remove-CrudeFontRegistration (Join-Path $Paths.Root 'fonts')
    foreach ($entry in $legacy) {
        try { [IO.Directory]::Delete($entry.FullName, $true) } catch { }
    }
    foreach ($stale in @($lua, "$lua.new")) {
        if ([IO.File]::Exists($stale)) { try { [IO.File]::Delete($stale) } catch { } }
    }
    $fonts = Join-Path $Paths.Root 'fonts'
    if ([IO.Directory]::Exists($fonts) -and -not @(Get-ChildItem -LiteralPath $fonts -File -ErrorAction SilentlyContinue).Count) {
        try { [IO.Directory]::Delete($fonts, $true) } catch { }
    }
}

function Test-CrudeRtlFontPath($Paths, [string] $Stem, [string] $Path) {
    # Only upgrade registrations belonging to a path Crude has used for this
    # exact face. A user-selected copy in any other folder stays unchanged.
    if ($Path -ieq (Join-Path $Paths.Root "rtl-fonts\$Stem.ttf")) { return $true }
    $parent = [IO.Path]::GetDirectoryName($Path)
    return ($parent -ieq $Paths.UserFontFolder -and
        [IO.Path]::GetFileName($Path) -match ('^' + [Regex]::Escape($Stem) + '(-[a-f0-9]{12})?\.ttf$'))
}

function Install-CrudeRtlFont($Paths, [string] $InstallDir) {
    # Windows can keep a loaded font file open across an update. Stage new
    # bytes at a new path, then switch the stable per-face registrations. Old
    # files stay readable for applications still using them.
    $source = Join-Path $InstallDir 'fonts'
    $fonts = $Paths.UserFontFolder
    $faces = @(foreach ($style in @('Regular', 'Bold')) {
        $stem = "CrudeRTL-$style"
        $file = Join-Path $source "$stem.ttf"
        if ([IO.File]::Exists($file)) {
            @{ Stem = $stem; Source = $file; Name = "$stem (TrueType)"; Alias = "Crude RTL $style (TrueType)" }
        }
    })
    if (-not $faces.Count) { return $false }
    $key = $null
    $changes = [ordered] @{}
    $applied = New-Object 'System.Collections.Generic.List[string]'
    try {
        [void] [IO.Directory]::CreateDirectory($fonts)
        $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($script:CrudeFontKey)
        if (-not $key) { return $false }
        foreach ($face in $faces) {
            $hash = Get-CrudeHash $face.Source
            $face.Path = Join-Path $fonts "$($face.Stem)-$($hash.Substring(0, 12)).ttf"
            Assert-CrudeNotReparsePoint $face.Path
            $previous = $key.GetValue($face.Name)
            $alias = $key.GetValue($face.Alias)
            if ($null -ne $previous -and -not (Test-CrudeRtlFontPath $Paths $face.Stem $previous)) { return $false }
            if ($previous -ine $face.Path) {
                $changes[$face.Name] = @{ Before = $previous; After = $face.Path }
            }
            if ($alias -and (Test-CrudeRtlFontPath $Paths $face.Stem $alias)) {
                $changes[$face.Alias] = @{ Before = $alias; After = $null }
            }
            if (-not [IO.File]::Exists($face.Path)) {
                $pending = "$($face.Path).$([Guid]::NewGuid().ToString('N')).tmp"
                try {
                    [IO.File]::Copy($face.Source, $pending)
                    if ((Get-CrudeHash $pending) -cne $hash) { return $false }
                    [IO.File]::Move($pending, $face.Path)
                } finally { [IO.File]::Delete($pending) }
            }
            if ((Get-CrudeHash $face.Path) -cne $hash) { return $false }
        }
        foreach ($notice in @('LICENSE-DejaVu', 'LICENSE-Vazir-Code')) {
            $license = Join-Path $source $notice
            if ([IO.File]::Exists($license)) {
                Copy-Item -LiteralPath $license -Destination (Join-Path $fonts "CrudeRTL-$notice.txt") -Force -ErrorAction Stop
            }
        }
        foreach ($name in $changes.Keys) {
            $change = $changes[$name]
            if ($key.GetValue($name) -cne $change.Before) { throw 'Font registration changed during install.' }
            if ($null -eq $change.After) { $key.DeleteValue($name) }
            else { $key.SetValue($name, $change.After, [Microsoft.Win32.RegistryValueKind]::String) }
            $applied.Add($name)
        }
    } catch {
        foreach ($name in $applied) {
            $change = $changes[$name]
            if ($key.GetValue($name) -cne $change.After) { continue }
            if ($null -eq $change.Before) { $key.DeleteValue($name, $false) }
            else { $key.SetValue($name, $change.Before, [Microsoft.Win32.RegistryValueKind]::String) }
        }
        return $false
    } finally { if ($key) { $key.Dispose() } }
    if (-not $changes.Count -and (Get-CrudeFontFamily @($Paths.RtlFamily)).Name) { return $true }
    $loaded = 0
    foreach ($face in $faces) {
        if (Add-CrudeFontResource $face.Path) { $loaded++ }
    }
    # The installed-family list can still contain the pre-install snapshot.
    # The native result for each verified face is authoritative on this path.
    if ($loaded -ne $faces.Count) { return $false }
    $pathsInUse = @($faces | ForEach-Object { $_.Path })
    foreach ($change in $changes.Values) {
        if ($change.Before -and $change.Before -notin $pathsInUse) { Remove-CrudeFontResource $change.Before }
    }
    Publish-CrudeFontChange
    return $true
}

function Write-CrudeWindowProfile($Paths, [string] $InstallDir) {
    # One JSON fragment in the user's Fragments folder: Windows Terminal reads
    # it at start, so the profile appears without editing the user's settings.
    $terminalProfile = [ordered] @{
        guid = $Paths.Guid
        name = 'Crude'
        commandline = ('"' + (Join-Path $InstallDir 'crude.exe') + '"')
        elevate = $false
        startingDirectory = '%USERPROFILE%'
        # Keep the pane when Crude fails, so the message stays readable.
        closeOnExit = 'graceful'
    }
    if ([IO.File]::Exists($Paths.Icon)) { $terminalProfile.icon = $Paths.Icon }
    # Keep the configured order even before the terminal refreshes its font list.
    $terminalProfile.font = [ordered] @{ face = $Paths.ProfileFace; size = $Paths.ProfileSize }
    $fragment = [ordered] @{ profiles = @($terminalProfile) }

    [void] [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($Paths.Fragment))
    $pending = $Paths.Fragment + '.new'
    $bytes = (New-Object System.Text.UTF8Encoding($false)).GetBytes(($fragment | ConvertTo-Json -Depth 6))
    $stream = [IO.File]::Open($pending, [IO.FileMode]::Create, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try {
        $stream.Write($bytes, 0, $bytes.Length)
        $stream.Flush($true)
    } finally { $stream.Dispose() }
    # Replace in one step, so Windows Terminal never reads half a fragment.
    if (-not [IO.File]::Exists($Paths.Fragment)) {
        [IO.File]::Move($pending, $Paths.Fragment)
    } else {
        try {
            [IO.File]::Replace($pending, $Paths.Fragment, [NullString]::Value)
        } catch [PlatformNotSupportedException] {
            [IO.File]::Delete($Paths.Fragment)
            [IO.File]::Move($pending, $Paths.Fragment)
        }
    }
}

function Write-CrudeWindowLink($Paths, [string] $Terminal, [string] $InstallDir) {
    # The menu entry opens one maximized Crude window and carries the Crude icon,
    # because the entry belongs to Crude and not to the terminal. The program is
    # named on the command line as well as in the profile: a terminal that has
    # not read the profile yet then still opens Crude.
    [void] [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($Paths.Link))
    $program = Join-Path $InstallDir 'crude.exe'
    $shell = New-Object -ComObject WScript.Shell
    try {
        $link = $shell.CreateShortcut($Paths.Link)
        $link.TargetPath = $Terminal
        $link.Arguments = '-w -1 --maximized new-tab -p "' + $Paths.Guid + '" -- "' + $program + '"'
        $link.WorkingDirectory = $HOME
        $link.Description = 'Editor, terminals and AI agents in one window'
        if ([IO.File]::Exists($Paths.Icon)) { $link.IconLocation = "$($Paths.Icon),0" }
        $link.Save()
    } finally {
        [void] [Runtime.InteropServices.Marshal]::ReleaseComObject($shell)
    }
}

function Install-CrudeWindow([string] $InstallDir, [string] $Payload, [string] $WorkDir, [string] $Plan) {
    $paths = Get-CrudeWindowPaths
    if ($Plan -ne 'install') {
        if ([IO.File]::Exists($paths.Link)) {
            Write-CrudeStep (Mark 'dot') 'Window' 'not updated. Run this installer with -Gui to update it'
        } else {
            Write-CrudeStep (Mark 'dot') 'Window' 'not added. Run this installer with -Gui to add it'
        }
        return
    }
    # A window problem never undoes the program install; report the cause and stop.
    try {
        $terminal = Get-CrudeWindowsTerminal
        if (-not $terminal) {
            # The window needs the terminal Windows already provides. Crude does
            # not install one of its own.
            Write-CrudeStep (Mark 'warn') 'Window' 'needs Windows Terminal, which is not installed'
            Write-Host '              Install it, then run this installer again:'
            Write-Host '              winget install --id Microsoft.WindowsTerminal'
            return
        }
        Remove-CrudeWindowLegacy $paths
        [void] [IO.Directory]::CreateDirectory($paths.Root)
        $iconSource = Join-Path $Payload 'crude-icon.ico'
        if ([IO.File]::Exists($iconSource)) { Copy-Item -LiteralPath $iconSource -Destination $paths.Icon -Force }
        Install-CrudeWindowFonts $paths $WorkDir
        Write-CrudeWindowProfile $paths $InstallDir
        Write-CrudeWindowLink $paths $terminal $InstallDir
        Write-CrudeStep (Mark 'check') 'Window' 'Crude is in the Start menu and in Windows Terminal'
        if (Get-Process -Name 'WindowsTerminal' -ErrorAction SilentlyContinue) {
            # A running terminal keeps the profiles it read when it started.
            Write-CrudeStep (Mark 'dot') 'Profile' 'Windows Terminal reads new profiles when it starts. Run Reload settings, then open Crude'
        }
    } catch {
        Write-CrudeStep (Mark 'warn') 'Window' "the window was not installed: $(Get-CrudeReason $_.Exception)"
    }
}

function Remove-CrudeFinishedWork([string] $Directory) {
    # Delete what Windows releases. The 'finished' mark goes last, so a folder
    # that still holds the old program of a running Crude keeps it.
    foreach ($file in @([IO.Directory]::GetFiles($Directory, '*', [IO.SearchOption]::AllDirectories))) {
        if ([IO.Path]::GetFileName($file) -ceq 'finished' -and [IO.Path]::GetDirectoryName($file) -eq $Directory) { continue }
        try { [IO.File]::Delete($file) } catch { }
    }
    foreach ($folder in @([IO.Directory]::GetDirectories($Directory, '*', [IO.SearchOption]::AllDirectories) | Sort-Object Length -Descending)) {
        try { [IO.Directory]::Delete($folder) } catch { }
    }
    if (@([IO.Directory]::GetFileSystemEntries($Directory)).Count -le 1) {
        try { [IO.Directory]::Delete($Directory, $true) } catch { }
    }
}

function Install-Crude([string] $Version, [string] $Repository = 'opencrude/crude', [string] $InstallDir,
    [switch] $NoPath, [switch] $Yes, [switch] $Gui, [switch] $NoGui, [switch] $Stop, [switch] $NoStop, [string] $From) {
    $ErrorActionPreference = 'Stop'
    # A piped run inherits the caller's strict mode, so choose one here. The
    # strictest mode also turns a misspelled name into a clear failure.
    Set-StrictMode -Version Latest
    Assert-CrudePlatform
    Assert-CrudeUserSession
    Confirm-CrudeWarning -Accepted:$Yes
    if ($Repository -cnotmatch '^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$') { throw 'Repository must be a public GitHub owner/repository name.' }
    if ($Version) { Assert-CrudeVersion $Version }
    if (-not $InstallDir) {
        if (-not $env:LOCALAPPDATA) { throw 'LOCALAPPDATA is unavailable; specify -InstallDir explicitly.' }
        $InstallDir = Join-Path $env:LOCALAPPDATA 'Crude\bin'
    }
    $InstallDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($InstallDir)
    $InstallDir = [IO.Path]::GetFullPath($InstallDir).TrimEnd([IO.Path]::DirectorySeparatorChar, [IO.Path]::AltDirectorySeparatorChar)
    if ($InstallDir -match '[;\r\n]' -or -not $InstallDir -or $InstallDir -eq [IO.Path]::GetPathRoot($InstallDir).TrimEnd('\', '/')) { throw 'Choose a non-root installation directory without semicolons or line breaks.' }
    Assert-CrudeNotReparsePoint $InstallDir
    [void] [IO.Directory]::CreateDirectory($InstallDir)
    $lockPath = Join-Path $InstallDir '.crude-install.lock'
    Assert-CrudeNotReparsePoint $lockPath
    try { $lock = [IO.File]::Open($lockPath, [IO.FileMode]::OpenOrCreate, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None) } catch {
        throw "Cannot acquire the installation lock in '$InstallDir'. Another installer may be running, or the directory is not writable. Wait for it to finish, or choose a writable -InstallDir, then retry."
    }
    $work = Join-Path $InstallDir ('.crude-install-' + [Guid]::NewGuid().ToString('N'))
    $files = $null
    $path = $null
    $retainWork = $false
    $cleanupWork = $false
    $changed = $false
    $oldTls = [Net.ServicePointManager]::SecurityProtocol
    try {
        [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
        # A finished update can leave its folder while Windows still runs the old
        # program from it. Such a folder holds the 'finished' mark: remove what
        # Windows releases now. Any other folder is an unfinished update.
        foreach ($finished in @([IO.Directory]::GetDirectories($InstallDir, '.crude-install-*'))) {
            if ([IO.File]::Exists((Join-Path $finished 'finished'))) { Remove-CrudeFinishedWork $finished }
        }
        $unfinished = @([IO.Directory]::GetDirectories($InstallDir, '.crude-install-*') |
            Where-Object { -not [IO.File]::Exists((Join-Path $_ 'finished')) })
        if ($unfinished.Count) { throw "An interrupted installation needs inspection before retrying. Preserve and inspect its transaction.json and backups in '$($unfinished -join "', '")'; restore affected files or remove verified unused staging directories manually. Nothing was changed." }
        [void] [IO.Directory]::CreateDirectory($work)
        # State the version first, then ask the two questions, so a question
        # never waits behind a large download.
        if ($From) { $release = Get-CrudeLocalRelease $Version $From } else { $release = Get-CrudeRelease $Repository $Version $work }
        Write-Host "Version $($release.Tag) $(Mark 'dot') windows/amd64"
        # Stop this program, and any terminal program a window in Crude's folder
        # runs, before the update replaces them.
        $programs = @((Join-Path $InstallDir 'crude.exe')) + @(Get-CrudeWindowLegacyPrograms (Get-CrudeWindowPaths))
        $stopPlan = Confirm-CrudeStop $programs -Stop:$Stop -NoStop:$NoStop
        $windowPlan = Confirm-CrudeWindow -Gui:$Gui -NoGui:$NoGui
        $archive = Join-Path $work $release.AssetName
        $checksums = Join-Path $work 'SHA256SUMS'
        Get-CrudeReleaseFile $release 'SHA256SUMS' $checksums 4194304
        Get-CrudeReleaseFile $release $release.AssetName $archive 536870912
        Assert-CrudeChecksum $archive $checksums $release.AssetName
        $payload = Join-Path $work 'payload'
        $relativeFiles = @(Expand-CrudeArchive $archive $payload)
        Assert-CrudeCandidate (Join-Path $payload 'crude.exe') $release.Tag
        Write-CrudeStep (Mark 'check') 'Download' 'SHA-256 matches'
        if ($stopPlan -eq 'keep') {
            Write-CrudeStep (Mark 'dot') 'Running' 'Crude stays open on the old version. It changes at the next start'
        } elseif ($stopPlan -eq 'go') {
            Stop-CrudeProcess $programs -Force:$Stop
        }
        $files = New-CrudeFileTransaction $payload $InstallDir $relativeFiles $work
        if (-not $NoPath) { $path = New-CrudePathTransaction $InstallDir }
        # Persist immutable preimages before replacing anything. If interrupted,
        # leave these details and the original-file backups for manual recovery.
        $journal = @{ Repository = $Repository; Version = $release.Tag; Files = $files.Changes.ToArray(); Path = $path } | ConvertTo-Json -Depth 6
        $journalFile = [IO.File]::Open((Join-Path $work 'transaction.json'), [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
        try {
            $bytes = [Text.Encoding]::UTF8.GetBytes($journal)
            $journalFile.Write($bytes, 0, $bytes.Length)
            $journalFile.Flush($true)
        } finally { $journalFile.Dispose() }
        $changed = $true
        Set-CrudeFiles $files
        if ($path) { Set-CrudePath $path }
        Write-CrudeStep (Mark 'check') 'Program' (Join-Path $InstallDir 'crude.exe')
        if ((Install-CrudeGitShell -WorkDir $work) -eq 'missing') {
            Write-CrudeStep (Mark 'warn') 'Git Shell' 'not installed. Crude works best with Git Bash.'
            Write-Host '              Get Git for Windows from https://git-scm.com/download/win.'
            Write-Host '              Crude uses it the next time it starts.'
        }
        $windowPaths = Get-CrudeWindowPaths
        # Set-CrudeFiles moves new and replaced assets out of the unpacked
        # directory. Read the published copies on first install and on repeat.
        $rtlFont = Install-CrudeRtlFont $windowPaths $InstallDir
        if ($rtlFont) {
            Write-CrudeStep (Mark 'check') 'Font' 'Crude RTL is installed for right-to-left text'
        } else {
            Write-CrudeStep (Mark 'warn') 'Font' 'Crude RTL did not load. Right-to-left text may look wrong.'
        }
        Install-CrudeWindow -InstallDir $InstallDir -Payload $InstallDir -WorkDir $work -Plan $windowPlan
        Write-Host ''
        Write-Host "Crude $($release.Tag) is ready."
        if ($NoPath) {
            Write-Host ('Next: run: ' + (Join-Path $InstallDir 'crude.exe'))
            Write-Host 'PATH was not changed. Add the install folder to PATH to run crude by name.'
        } else {
            Write-Host 'Next: open a new terminal window, then run: crude'
        }
        Write-Host 'Run this installer again to update. Your sessions and settings were not changed.'
        # The update is complete. A folder that Windows cannot delete yet,
        # because it holds the old program of a running Crude, keeps this mark;
        # the next run removes it and never treats it as unfinished.
        [IO.File]::WriteAllText((Join-Path $work 'finished'), $release.Tag)
        $cleanupWork = $true
    } catch {
        $failure = Get-CrudeReason $_.Exception
        if (Test-CrudeUnexpectedError $_) {
            $log = Write-CrudeFailureLog $_
            if ($log) { $failure = "$failure The installer stopped on an unexpected error. Details for a bug report are in '$log'." }
        }
        $rollbackFailures = New-Object 'System.Collections.Generic.List[string]'
        if ($path) { try { Undo-CrudePath $path } catch { $rollbackFailures.Add((Get-CrudeReason $_.Exception)) } }
        if ($files) { try { Undo-CrudeFiles $files } catch { $rollbackFailures.Add((Get-CrudeReason $_.Exception)) } }
        if ($rollbackFailures.Count) {
            $retainWork = $true
            throw "$failure Rollback needs attention: $($rollbackFailures -join '; '). Backups and transaction details are retained in '$work'; do not delete them."
        }
        $cleanupWork = $true
        if (-not $changed) { throw "$failure Nothing was changed." }
        throw "$failure Crude put back the previous files and PATH. If Crude is running or access is denied, close Crude and run this installer again, or add -Stop."
    } finally {
        [Net.ServicePointManager]::SecurityProtocol = $oldTls
        if ($cleanupWork -and -not $retainWork -and [IO.Directory]::Exists($work)) {
            if ([IO.File]::Exists((Join-Path $work 'finished'))) {
                # The old program of a running Crude stays until that Crude closes.
                Remove-CrudeFinishedWork $work
            } else {
                try { [IO.Directory]::Delete($work, $true) } catch { Write-Warning "Could not remove installer staging directory '$work': $(Get-CrudeReason $_.Exception)" }
            }
        }
        # Keep the empty lock file: deleting it after closing would race a new owner.
        $lock.Dispose()
    }
}

if ($MyInvocation.InvocationName -ne '.' -and $ExecutionContext.SessionState.LanguageMode -ne 'FullLanguage') {
    # Windows runs this PowerShell in Constrained Language mode, because Smart
    # App Control or an App Control policy is on. The installer needs .NET
    # calls that this mode blocks, and an unsigned crude.exe would not start.
    Write-Information "Crude cannot be installed from this PowerShell window. $(Get-CrudeBlockedText)" -InformationAction Continue
    $global:LASTEXITCODE = 1
    if ($PSCommandPath) { exit 1 }
    return
}

if ($MyInvocation.InvocationName -ne '.') {
    try {
        Install-Crude -Version $Version -Repository $Repository -InstallDir $InstallDir -NoPath:$NoPath -Yes:$Yes -Gui:$Gui -NoGui:$NoGui -Stop:$Stop -NoStop:$NoStop -From $From
        # A piped run reports its result the same way a script file does.
        if (-not $PSCommandPath) { $global:LASTEXITCODE = 0 }
    } catch {
        # Show the cause and the next step as plain text. A PowerShell error
        # record adds the installer's own source line, which does not help.
        $message = "Crude installation failed: $(Get-CrudeReason $_.Exception)"
        if (Test-CrudeUnexpectedError $_) {
            $log = Write-CrudeFailureLog $_
            if ($log) { $message = "$message The installer stopped on an unexpected error. Details for a bug report are in '$log'." }
        }
        try { $Host.UI.WriteErrorLine($message) } catch { Write-Information $message -InformationAction Continue }
        # A piped run (irm ... | iex) has no script file of its own. There,
        # exit would close the PowerShell window before the message is read,
        # so the run only sets the exit code and the window stays open.
        if ($PSCommandPath) { exit 1 }
        $global:LASTEXITCODE = 1
    }
}
