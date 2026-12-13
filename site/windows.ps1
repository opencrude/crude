# Install or update Crude on Windows x64:
#
#   irm https://opencrude.github.io/windows.ps1 | iex
#
# This runs the installer of the latest published release,
# https://github.com/opencrude/crude/releases/latest/download/install.ps1
#
& {
    if ($ExecutionContext.SessionState.LanguageMode -ne 'FullLanguage') {
        # Smart App Control or an App Control policy runs this window in
        # Constrained Language mode. The download below would fail with a
        # misleading network message, so say what is in the way instead.
        # Only cmdlets and property reads work in this mode.
        $policy = Get-ItemProperty -LiteralPath 'HKLM:\SYSTEM\CurrentControlSet\Control\CI\Policy' -Name 'VerifiedAndReputablePolicyState' -ErrorAction SilentlyContinue
        if ($null -ne $policy -and $policy.VerifiedAndReputablePolicyState -eq 1) {
            Write-Information 'Crude cannot be installed from this PowerShell window. Smart App Control is on. It blocks programs that are not signed by a known publisher, and Crude is not signed yet. Use a signed release or ask your administrator about approved software.' -InformationAction Continue
        } else {
            Write-Information 'Crude cannot be installed from this PowerShell window. An App Control policy limits programs and PowerShell on this computer. Ask the administrator of this computer to allow Crude, then run the install command again.' -InformationAction Continue
        }
        $global:LASTEXITCODE = 1
        return
    }
    if ([Environment]::OSVersion.Platform -eq [PlatformID]::Win32NT) {
        $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
        try {
            $principal = New-Object Security.Principal.WindowsPrincipal($identity)
            if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
                Write-Information 'Open PowerShell without Run as administrator. Run the install command there.' -InformationAction Continue
                $global:LASTEXITCODE = 1
                return
            }
        } finally { $identity.Dispose() }
    }
    $url = 'https://github.com/opencrude/crude/releases/latest/download/install.ps1'
    $installer = ''
    $ProgressPreference = 'SilentlyContinue'
    $tls = [Net.ServicePointManager]::SecurityProtocol
    try {
        # Windows PowerShell 5.1 can start with TLS 1.0, which GitHub refuses.
        [Net.ServicePointManager]::SecurityProtocol = $tls -bor [Net.SecurityProtocolType]::Tls12
        for ($attempt = 1; $attempt -le 3 -and -not $installer; $attempt++) {
            if ($attempt -gt 1) { Start-Sleep -Seconds (2 * ($attempt - 1)) }
            try {
                $response = Invoke-WebRequest -Uri $url -UseBasicParsing -TimeoutSec 60 -ErrorAction Stop
                # Decode the bytes as UTF-8 on every PowerShell version.
                $installer = [Text.Encoding]::UTF8.GetString($response.RawContentStream.ToArray()).TrimStart([char] 0xFEFF)
            } catch {
                $installer = ''
            }
        }
    } finally {
        [Net.ServicePointManager]::SecurityProtocol = $tls
    }
    if (-not $installer) {
        # Plain text, not an error record: the record would add this script's
        # own source line. The exit code tells a calling script what happened.
        $Host.UI.WriteErrorLine('Could not download the Crude installer. Check your connection to GitHub, then run the install command again.')
        $global:LASTEXITCODE = 1
        return
    }
    & ([scriptblock]::Create($installer)) @args
} @args
