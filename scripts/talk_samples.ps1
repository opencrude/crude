# Produce only synthetic WAVs for TestLiveRecordedTalk. No device or network.
param([Parameter(Mandatory)][string]$OutDir)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Speech
$null = New-Item -ItemType Directory -Path $OutDir
$voices = [System.Speech.Synthesis.SpeechSynthesizer]::new()
try {
    $names = @($voices.GetInstalledVoices() | Where-Object {
        $_.Enabled -and $_.VoiceInfo.Culture.TwoLetterISOLanguageName -eq 'en'
    } | ForEach-Object { $_.VoiceInfo.Name })
    if (!$names.Count) { throw 'Install an English speech voice first.' }
    $n = 0
    foreach ($corpus in 'talk', 'holdout') {
        $file = Join-Path $PSScriptRoot "../agent/voice/testdata/$corpus.json"
        foreach ($case in (Get-Content -Raw -Encoding UTF8 $file | ConvertFrom-Json)) {
            # This generator has English voices only. Supply other WAVs separately.
            if ($case.speech -match '[^\x00-\x7f]' -or $case.id -eq 'code-switch') { continue }
            $voices.SelectVoice($names[$n % $names.Count])
            $voices.Rate = ($n % 4) - 1
            $voices.SetOutputToWaveFile((Join-Path $OutDir ($case.id + '.wav')))
            $voices.Speak($case.speech)
            $voices.SetOutputToNull()
            $n++
        }
    }
    Write-Output "Wrote $n English clips."
} finally { $voices.Dispose() }
