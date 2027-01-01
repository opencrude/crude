# Launch Crude in one dedicated Windows Terminal window, drive it with
# keyboard/mouse steps, and capture that exact window with NirCmd.
#
# Usage:
#   pwsh scripts/tuishot.ps1 <outdir> [step ...]
#
# Steps mirror scripts/tuishot.sh:
#   key:<key-spec>             key:ctrl+alt+p  key:Down  key:Escape
#   await:<literal line>       wait for CRUDE_CAPTURE_EVIDENCE before more input
#   quit:<key-spec>            final step; require clean product exit
#   type:<literal text>        type:settings
#   click:<col>,<row>[,<btn>]  btn 1=left 2=middle 3=right
#   move:<col>,<row>
#   drop:<col>,<row>           drag a synthetic file through Windows Terminal
#   dragout:<col>,<row>        drag the test fixture's notes.txt into a private OLE receiver
#   tear:<col>,<row>           release a fixture tab outside the capture
#   drag:<c1>,<r1>,<c2>,<r2>
#   dragburst:<c1>,<r1>,<c2>,<r2>,<steps>
#   wheel:<col>,<row>,<n>      positive=down, negative=up
#   hwheel:<col>,<row>,<n>     positive=right, negative=left
#   resize:<cols>x<rows>       resize this same window and capture it
#   sleep:<seconds>
#   mark:<label>               append "<label><TAB><unix ms>" to <outdir>/marks.tsv
#   video:start ... video:stop   record intervening steps to native-window.mp4
#   record:<seconds>            timed MP4 recording (1-120 seconds)
#   shot[:label]
#
# Environment:
#   COLS ROWS PAINT_WAIT STEP_WAIT CRUDE_ARGS CRUDE_CWD CRUDE_BIN
#   WT_PROFILE KEEP_OPEN NIRCMD CRUDE_CAPTURE_EVIDENCE
#   AWAIT_SECONDS (how long await: waits, 30 by default)

[CmdletBinding()]
param(
    [Parameter(Mandatory = $true, Position = 0)]
    [string]$OutDir,

    [Parameter(Position = 1, ValueFromRemainingArguments = $true)]
    [string[]]$Steps = @(),

    [int]$Cols = 160,
    [int]$Rows = 40,
    [int]$WindowX = 0,
    [int]$WindowY = 0,
    [double]$PaintWait = 5,
    [double]$StepWait = 0.7,
    [string]$CrudeArgs = "",
    [string]$CrudeCwd = "",
    [string]$CrudeBin = "",
    [string]$WtProfile = "",
    [switch]$KeepOpen
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version Latest
$ScriptBoundParameters = @{} + $PSBoundParameters

if ($PSVersionTable.PSVersion.Major -lt 7) {
    throw "scripts/tuishot.ps1 requires PowerShell 7+ (pwsh)"
}

function Set-FromEnvironment {
    param(
        [string]$Name,
        [scriptblock]$Convert,
        [string]$ParameterName
    )
    if ($ScriptBoundParameters.ContainsKey($ParameterName)) {
        return
    }
    $value = [Environment]::GetEnvironmentVariable($Name)
    if ([string]::IsNullOrWhiteSpace($value)) {
        return
    }
    & $Convert $value
}

Set-FromEnvironment "COLS" { param($v) $script:Cols = [int]$v } "Cols"
Set-FromEnvironment "ROWS" { param($v) $script:Rows = [int]$v } "Rows"
Set-FromEnvironment "PAINT_WAIT" { param($v) $script:PaintWait = [double]$v } "PaintWait"
Set-FromEnvironment "STEP_WAIT" { param($v) $script:StepWait = [double]$v } "StepWait"
Set-FromEnvironment "CRUDE_ARGS" { param($v) $script:CrudeArgs = $v } "CrudeArgs"
Set-FromEnvironment "CRUDE_CWD" { param($v) $script:CrudeCwd = $v } "CrudeCwd"
Set-FromEnvironment "CRUDE_BIN" { param($v) $script:CrudeBin = $v } "CrudeBin"
Set-FromEnvironment "WT_PROFILE" { param($v) $script:WtProfile = $v } "WtProfile"
if (-not $ScriptBoundParameters.ContainsKey("KeepOpen") -and $env:KEEP_OPEN -eq "1") {
    $KeepOpen = $true
}

if ($Cols -lt 20 -or $Rows -lt 8) {
    throw "COLS and ROWS must describe a usable terminal grid"
}

$Repo = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
if ([string]::IsNullOrWhiteSpace($CrudeCwd)) {
    $CrudeCwd = $Repo
}
$CrudeCwd = (Resolve-Path $CrudeCwd).Path
$OutDir = [IO.Path]::GetFullPath($OutDir)
$Work = Join-Path $env:TEMP "crude-tuishot"
$Log = Join-Path $Work "crude.log"
$Token = [Guid]::NewGuid().ToString("N")
$WindowName = "CrudeShot-$Token"
$Launch = Join-Path $Work "launch-$Token.cmd"
$BuiltBin = Join-Path $Work "crude-shot.exe"
$LockPath = Join-Path $Work "capture.lock"

New-Item -ItemType Directory -Force -Path $Work, $OutDir | Out-Null

$LockStream = $null
$CaptureHwnd = [IntPtr]::Zero
$PreviousDpiContext = [IntPtr]::Zero

if (-not ("CrudeShot.Native" -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.Runtime.InteropServices;

namespace CrudeShot {
    public static class Native {
        private delegate bool EnumWindowsProc(IntPtr hWnd, IntPtr lParam);

        [StructLayout(LayoutKind.Sequential)]
        public struct RECT {
            public int Left;
            public int Top;
            public int Right;
            public int Bottom;
        }

        [StructLayout(LayoutKind.Sequential)]
        public struct POINT {
            public int X;
            public int Y;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct INPUT {
            public uint type;
            public InputUnion U;
        }

        [StructLayout(LayoutKind.Explicit)]
        private struct InputUnion {
            [FieldOffset(0)]
            public KEYBDINPUT ki;
            [FieldOffset(0)]
            public MOUSEINPUT mi;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct KEYBDINPUT {
            public ushort wVk;
            public ushort wScan;
            public uint dwFlags;
            public uint time;
            public IntPtr dwExtraInfo;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct MOUSEINPUT {
            public int dx;
            public int dy;
            public uint mouseData;
            public uint dwFlags;
            public uint time;
            public IntPtr dwExtraInfo;
        }

        private const uint INPUT_KEYBOARD = 1;
        private const uint KEYEVENTF_KEYUP = 0x0002;
        private const uint KEYEVENTF_UNICODE = 0x0004;
        public const uint WM_CLOSE = 0x0010;

        [DllImport("user32.dll")]
        private static extern bool EnumWindows(EnumWindowsProc callback, IntPtr lParam);
        [DllImport("user32.dll")]
        private static extern bool IsWindowVisible(IntPtr hWnd);
        [DllImport("user32.dll")]
        public static extern bool IsWindow(IntPtr hWnd);
        [DllImport("user32.dll")]
        public static extern IntPtr GetForegroundWindow();
        [DllImport("user32.dll")]
        private static extern IntPtr WindowFromPoint(POINT point);
        [DllImport("user32.dll")]
        private static extern IntPtr GetAncestor(IntPtr window, uint flag);
        [DllImport("user32.dll")]
        private static extern bool GetCursorPos(out POINT point);
        public static bool PointerOver(IntPtr window) {
            return GetForegroundWindow() == window && PointerHits(window);
        }
        public static bool PointerHits(IntPtr window) {
            POINT p;
            return GetCursorPos(out p) && GetAncestor(WindowFromPoint(p), 2) == window;
        }
        public static string PointerClass() {
            POINT p;
            var name = new System.Text.StringBuilder(128);
            if (GetCursorPos(out p)) GetClassName(WindowFromPoint(p), name, name.Capacity);
            return name.ToString();
        }
        public static string ReceiverState(IntPtr window) {
            RECT r;
            GetWindowRect(window, out r);
            int cloaked;
            DwmGetWindowAttribute(window,14,out cloaked,4);
            return $"visible={IsWindowVisible(window)} minimized={IsIconic(window)} cloaked={cloaked} rect={r.Left},{r.Top},{r.Right},{r.Bottom}";
        }
        [DllImport("kernel32.dll")]
        private static extern uint GetCurrentThreadId();
        [DllImport("user32.dll")]
        private static extern bool PostThreadMessage(uint id, uint msg, UIntPtr w, IntPtr l);
        // Wake only the capture's own OLE drag loop. It does not process a
        // Forms timer. QueryContinueDrag checks the target before release.
        public static System.Threading.Tasks.Task ReleaseDrop(IntPtr window) {
            uint id = GetCurrentThreadId();
            POINT p;
            if (!GetCursorPos(out p)) throw new InvalidOperationException("No pointer");
            IntPtr coord = (IntPtr)((p.X & 65535) | (p.Y << 16));
            return System.Threading.Tasks.Task.Run(() => {
                for (int i=0; i<4; i++) {
                    System.Threading.Thread.Sleep(60);
                    if (PointerOver(window)) MovePointer(p.X + (i % 2), p.Y);
                    PostThreadMessage(id, 0x0200, (UIntPtr)1, coord);
                }
                System.Threading.Thread.Sleep(350);
                PostThreadMessage(id, 0x0202, UIntPtr.Zero, coord);
            });
        }
        [DllImport("user32.dll")]
        public static extern bool SetForegroundWindow(IntPtr hWnd);
        [DllImport("user32.dll")]
        public static extern bool ShowWindow(IntPtr hWnd, int nCmdShow);
        [DllImport("user32.dll")]
        public static extern bool PostMessage(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);
        [DllImport("user32.dll")]
        public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint processId);
        [DllImport("user32.dll", CharSet = CharSet.Unicode)]
        private static extern int GetWindowText(IntPtr hWnd, System.Text.StringBuilder text, int maxCount);
        [DllImport("user32.dll")]
        private static extern int GetWindowTextLength(IntPtr hWnd);
        [DllImport("user32.dll", SetLastError = true)]
        public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
        [DllImport("user32.dll")]
        private static extern bool GetClientRect(IntPtr hWnd, out RECT rect);
        [DllImport("user32.dll")]
        private static extern bool ClientToScreen(IntPtr hWnd, ref POINT point);
        [DllImport("user32.dll")]
        private static extern int GetSystemMetrics(int index);
        [DllImport("user32.dll")]
        public static extern void mouse_event(uint flags, uint dx, uint dy, int data, UIntPtr extraInfo);
        [DllImport("user32.dll")]
        private static extern uint SendInput(uint count, INPUT[] inputs, int size);
        [DllImport("user32.dll", CharSet = CharSet.Unicode, EntryPoint = "VkKeyScanW")]
        public static extern short VkKeyScanW(char ch);

        public static IntPtr[] VisibleWindows() {
            var result = new List<IntPtr>();
            EnumWindows(delegate (IntPtr hWnd, IntPtr lParam) {
                if (IsWindowVisible(hWnd)) {
                    result.Add(hWnd);
                }
                return true;
            }, IntPtr.Zero);
            return result.ToArray();
        }

        public static uint WindowProcessId(IntPtr hWnd) {
            uint processId;
            GetWindowThreadProcessId(hWnd, out processId);
            return processId;
        }

        public static string WindowTitle(IntPtr hWnd) {
            int length = GetWindowTextLength(hWnd);
            var text = new System.Text.StringBuilder(length + 1);
            GetWindowText(hWnd, text, text.Capacity);
            return text.ToString();
        }

        public static RECT ClientScreenRect(IntPtr hWnd) {
            RECT client;
            if (!GetClientRect(hWnd, out client)) {
                throw new InvalidOperationException("GetClientRect failed");
            }
            var topLeft = new POINT { X = client.Left, Y = client.Top };
            var bottomRight = new POINT { X = client.Right, Y = client.Bottom };
            if (!ClientToScreen(hWnd, ref topLeft) || !ClientToScreen(hWnd, ref bottomRight)) {
                throw new InvalidOperationException("ClientToScreen failed");
            }
            return new RECT {
                Left = topLeft.X,
                Top = topLeft.Y,
                Right = bottomRight.X,
                Bottom = bottomRight.Y
            };
        }

        // A per-window GDI DC is black for DirectComposition (Windows
        // Terminal). Read only the visible client rectangle. Verify it on
        // both sides of each copy before any bytes enter the encoder.
        [DllImport("user32.dll")] static extern IntPtr GetDC(IntPtr window);
        [DllImport("user32.dll")] static extern int ReleaseDC(IntPtr window, IntPtr dc);
        [DllImport("user32.dll")] static extern bool GetWindowRect(IntPtr window, out RECT rect);
        [DllImport("gdi32.dll")] static extern IntPtr CreateCompatibleDC(IntPtr dc);
        [DllImport("gdi32.dll")] static extern IntPtr CreateDIBSection(IntPtr dc, int[] header, uint use, out IntPtr pixels, IntPtr section, uint offset);
        [DllImport("gdi32.dll")] static extern IntPtr SelectObject(IntPtr dc, IntPtr bitmap);
        [DllImport("gdi32.dll")] static extern bool DeleteObject(IntPtr obj);
        [DllImport("gdi32.dll")] static extern bool DeleteDC(IntPtr dc);
        [DllImport("gdi32.dll")] static extern bool BitBlt(IntPtr target, int x, int y, int w, int h, IntPtr source, int left, int top, uint op);
        [DllImport("gdi32.dll")] static extern bool GdiFlush();

        [DllImport("dwmapi.dll")] static extern int DwmGetWindowAttribute(IntPtr h, int attr, out int value, int size);
        [DllImport("user32.dll")] static extern bool IsIconic(IntPtr h);
        [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetClassName(IntPtr h, System.Text.StringBuilder text, int length);
        static void VerifyVideoWindow(IntPtr window, uint pid, RECT bounds) {
            if (GetForegroundWindow() != window || WindowProcessId(window) != pid || !ClientScreenRect(window).Equals(bounds))
                throw new InvalidOperationException("Video window moved, resized or lost focus");
            bool reached = false;
            var blocker = new System.Text.StringBuilder(128);
            EnumWindows((other, _) => {
                if (other == window) { reached = true; return false; }
                RECT r;
                int cloaked;
                if (!IsWindowVisible(other) || IsIconic(other) || (DwmGetWindowAttribute(other,14,out cloaked,4)==0 && cloaked!=0)) return true;
                if (GetWindowRect(other, out r) && (r.Right <= bounds.Left || r.Left >= bounds.Right ||
                    r.Bottom <= bounds.Top || r.Top >= bounds.Bottom || r.Right <= r.Left || r.Bottom <= r.Top)) return true;
                GetClassName(other, blocker, blocker.Capacity);
                return false;
            }, IntPtr.Zero);
            if (!reached) throw new InvalidOperationException("Another window covers the recording: " + blocker);
        }

        public static System.Threading.Tasks.Task Record(IntPtr window, RECT bounds, System.IO.Stream pipe, System.Threading.CancellationToken stop) {
            uint pid = WindowProcessId(window);
            return System.Threading.Tasks.Task.Run(() => {
                var dpi = SetThreadDpiAwarenessContext(new IntPtr(-4));
                int w = bounds.Right - bounds.Left, h = bounds.Bottom - bounds.Top;
                var frame = new byte[checked(w * h * 4)];
                var screen = GetDC(IntPtr.Zero);
                var target = CreateCompatibleDC(screen);
                IntPtr pixels;
                var bitmap = CreateDIBSection(screen, new int[] {40,w,-h,(32 << 16) | 1,0,0,0,0,0,0},0,out pixels,IntPtr.Zero,0);
                var old = SelectObject(target,bitmap);
                try {
                    if (screen == IntPtr.Zero || target == IntPtr.Zero || old == IntPtr.Zero || pixels == IntPtr.Zero)
                        throw new InvalidOperationException("Could not create the video buffer");
                    var clock = System.Diagnostics.Stopwatch.StartNew();
                    for (int i = 0; !stop.IsCancellationRequested; i++) {
                        VerifyVideoWindow(window, pid, bounds);
                        if (!BitBlt(target,0,0,w,h,screen,bounds.Left,bounds.Top,0x00CC0020) || !GdiFlush())
                            throw new InvalidOperationException("Could not capture video pixels");
                        VerifyVideoWindow(window, pid, bounds);
                        Marshal.Copy(pixels, frame, 0, frame.Length);
                        if (i == 0) {
                            bool visible = false;
                            for (int p = 0; p < frame.Length; p += 4) {
                                if (frame[p] > 80 || frame[p+1] > 80 || frame[p+2] > 80) { visible = true; break; }
                            }
                            if (!visible) throw new InvalidOperationException("No visible terminal content");
                        }
                        pipe.Write(frame,0,frame.Length);
                        long now = clock.ElapsedMilliseconds;
                        if (now > 120000) throw new TimeoutException("Recording exceeded 120 seconds");
                        long next = (now * 60 / 1000 + 1) * 1000 / 60;
                        stop.WaitHandle.WaitOne((int)Math.Max(1,next-now));
                    }
                } finally {
                    SelectObject(target,old); DeleteObject(bitmap); DeleteDC(target); ReleaseDC(IntPtr.Zero,screen);
                    SetThreadDpiAwarenessContext(dpi);
                }
            });
        }

        private static INPUT KeyInput(ushort vk, ushort scan, uint flags) {
            return new INPUT {
                type = INPUT_KEYBOARD,
                U = new InputUnion {
                    ki = new KEYBDINPUT {
                        wVk = vk,
                        wScan = scan,
                        dwFlags = flags,
                        time = 0,
                        dwExtraInfo = IntPtr.Zero
                    }
                }
            };
        }

        public static void MovePointer(int x, int y) {
            // SendInput produces actual terminal motion reports; SetCursorPos
            // alone moved the cursor but omitted hover/drag events in Windows
            // Terminal. Absolute virtual-desktop coordinates cover all monitors.
            int left = GetSystemMetrics(76), top = GetSystemMetrics(77);
            int width = GetSystemMetrics(78), height = GetSystemMetrics(79);
            var input = new INPUT {
                type = 0,
                U = new InputUnion {
                    mi = new MOUSEINPUT {
                        dx = (int)(((long)x - left) * 65536 / width),
                        dy = (int)(((long)y - top) * 65536 / height),
                        dwFlags = 0x0001 | 0x8000 | 0x4000 | 0x2000 // MOVE | ABSOLUTE | VIRTUALDESK | MOVE_NOCOALESCE
                    }
                }
            };
            if (SendInput(1, new INPUT[] { input }, Marshal.SizeOf(typeof(INPUT))) != 1) {
                throw new InvalidOperationException("SendInput mouse movement failed");
            }
        }

        // The console has no Windows-key flag. Hold Win across delivery
        // so the reader can see it. Other chords stay atomic.
        public static void SendChord(ushort[] modifiers, ushort key) {
            var inputs = new List<INPUT>();
            foreach (ushort modifier in modifiers) {
                inputs.Add(KeyInput(modifier, 0, 0));
            }
            inputs.Add(KeyInput(key, 0, 0));
            inputs.Add(KeyInput(key, 0, KEYEVENTF_KEYUP));
            var up = new List<INPUT>();
            for (int i = modifiers.Length - 1; i >= 0; i--) {
                up.Add(KeyInput(modifiers[i], 0, KEYEVENTF_KEYUP));
            }
            if (Array.IndexOf(modifiers, (ushort)0x5B) >= 0) {
                try {
                    Send(inputs);
                    System.Threading.Thread.Sleep(80);
                } finally {
                    Send(up);
                }
                return;
            }
            inputs.AddRange(up);
            Send(inputs);
        }

        static void Send(List<INPUT> inputs) {
            INPUT[] array = inputs.ToArray();
            if (SendInput((uint)array.Length, array, Marshal.SizeOf(typeof(INPUT))) != array.Length) {
                throw new InvalidOperationException("SendInput key chord failed");
            }
        }

        public static void SendUnicode(string text) {
            foreach (char ch in text) {
                INPUT[] pair = new INPUT[] {
                    KeyInput(0, ch, KEYEVENTF_UNICODE),
                    KeyInput(0, ch, KEYEVENTF_UNICODE | KEYEVENTF_KEYUP)
                };
                if (SendInput(2, pair, Marshal.SizeOf(typeof(INPUT))) != 2) {
                    throw new InvalidOperationException("SendInput Unicode text failed");
                }
            }
        }
    }
}
'@
}

function Get-WindowsTerminalWindows {
    $windows = @()
    foreach ($handle in [CrudeShot.Native]::VisibleWindows()) {
        $processId = [int][CrudeShot.Native]::WindowProcessId($handle)
        if ($processId -le 0) {
            continue
        }
        $process = Get-Process -Id $processId -ErrorAction SilentlyContinue
        if ($null -eq $process -or $process.ProcessName -ne "WindowsTerminal") {
            continue
        }
        $windows += [pscustomobject]@{
            Handle = $handle
            ProcessId = $processId
            Title = [CrudeShot.Native]::WindowTitle($handle)
        }
    }
    return $windows
}

function Find-Executable {
    param([string]$Explicit, [string]$Name)
    if (-not [string]::IsNullOrWhiteSpace($Explicit)) {
        $resolved = Resolve-Path $Explicit -ErrorAction Stop
        return $resolved.Path
    }
    $command = Get-Command $Name -ErrorAction SilentlyContinue
    if ($null -eq $command) {
        throw "$Name was not found on PATH"
    }
    return $command.Source
}

function Wait-Seconds {
    param([double]$Seconds)
    if ($Seconds -le 0) {
        return
    }
    Start-Sleep -Milliseconds ([Math]::Max(1, [int][Math]::Round($Seconds * 1000)))
}

function Test-CaptureSteps {
    param([string[]]$CaptureSteps)
    if ($env:CRUDE_CAPTURE_EVIDENCE -and (Test-Path -LiteralPath $env:CRUDE_CAPTURE_EVIDENCE) -and
        (Get-Item -LiteralPath $env:CRUDE_CAPTURE_EVIDENCE).Length -gt 0) {
        throw "use an empty or new CRUDE_CAPTURE_EVIDENCE file for this capture"
    }
    $started = $false
    $seen = $false
    for ($i = 0; $i -lt $CaptureSteps.Count; $i++) {
        $step = $CaptureSteps[$i]
        if ($step -like 'resize:*' -and ($started -or $step -notmatch '^resize:[0-9]+x[0-9]+$')) { throw 'resize needs a grid outside a recording' }
        if ($step -eq 'video:start' -or $step -match '^record:') {
            if ($seen) { throw 'only one recording per capture' }
            $seen = $true
            $started = $step -eq 'video:start'
            if (-not $started -and $step -notmatch '^record:([1-9]|[1-9][0-9]|1[01][0-9]|120)$') {
                throw 'record duration must be 1-120 seconds'
            }
        } elseif ($step -eq 'video:stop') {
            if (-not $started) { throw 'video:stop requires video:start' }
            $started = $false
        }
        if ($CaptureSteps[$i] -match '^quit:' -and $i -ne $CaptureSteps.Count - 1) {
            throw "quit must be the final capture step"
        }
        if ($CaptureSteps[$i] -match '^await:' -and -not $env:CRUDE_CAPTURE_EVIDENCE) {
            throw "await requires CRUDE_CAPTURE_EVIDENCE"
        }
    }
    if ($started) { throw "missing video:stop" }
}

function Assert-CaptureRunning {
    param([IntPtr]$WindowHandle, [string]$LogPath)
    if ($WindowHandle -eq [IntPtr]::Zero -or -not [CrudeShot.Native]::IsWindow($WindowHandle)) {
        throw "the dedicated CrudeShot window no longer exists"
    }
    if (Select-String -LiteralPath $LogPath -Pattern '^CRUDE-EXITED ' -Quiet) {
        throw "the captured product exited before the next step"
    }
}

function Wait-CaptureBoundary {
    param([IntPtr]$WindowHandle, [string]$LogPath, [string]$Marker, [switch]$Exit, [int]$TimeoutMilliseconds = 30000)
    if (-not $Exit -and (-not $env:CRUDE_CAPTURE_EVIDENCE -or [string]::IsNullOrEmpty($Marker))) {
        throw "await requires CRUDE_CAPTURE_EVIDENCE and a marker"
    }
    $clock = [Diagnostics.Stopwatch]::StartNew()
    do {
        if ($Exit) {
            $lines = @(Get-Content -LiteralPath $LogPath)
            if ($lines -cmatch '^CRUDE-EXITED ') {
                if ($lines -cnotcontains 'CRUDE-EXITED rc=0') {
                    throw "the captured product did not exit cleanly"
                }
                Write-Host "verified expected clean product exit"
                return
            }
        } else {
            Assert-CaptureRunning -WindowHandle $WindowHandle -LogPath $LogPath
            if ((Test-Path -LiteralPath $env:CRUDE_CAPTURE_EVIDENCE) -and
                @(Get-Content -LiteralPath $env:CRUDE_CAPTURE_EVIDENCE) -ccontains $Marker) {
                Write-Host "verified evidence: $Marker"
                return
            }
        }
        if ($clock.ElapsedMilliseconds -ge $TimeoutMilliseconds) { break }
        Start-Sleep -Milliseconds 50
    } while ($true)
    if ($Exit) { throw "expected clean product exit was not observed" }
    throw "capture did not publish: $Marker"
}

# A notification or a person can take the focus at any time. That is no reason
# to stop: take the window back, and give up only after two minutes.
function Switch-CaptureWindow {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    do {
        if ($CaptureHwnd -eq [IntPtr]::Zero -or -not [CrudeShot.Native]::IsWindow($CaptureHwnd)) {
            throw "the dedicated CrudeShot window no longer exists"
        }
        if ([CrudeShot.Native]::GetForegroundWindow() -eq $CaptureHwnd) { return }
        $handleText = "0x{0:X}" -f $CaptureHwnd.ToInt64()
        & $NirCmd win activate handle $handleText
        [CrudeShot.Native]::ShowWindow($CaptureHwnd, 9) | Out-Null
        [CrudeShot.Native]::SetForegroundWindow($CaptureHwnd) | Out-Null
        for ($attempt = 0; $attempt -lt 20; $attempt++) {
            if ([CrudeShot.Native]::GetForegroundWindow() -eq $CaptureHwnd) {
                return
            }
            Start-Sleep -Milliseconds 50
        }
        Start-Sleep -Milliseconds 1000
    } while ($clock.ElapsedMilliseconds -lt 120000)
    throw "Windows refused to activate the dedicated CrudeShot window for two minutes"
}

function Convert-ToSlug {
    param([string]$Value)
    $slug = [regex]::Replace($Value, "[^a-zA-Z0-9]+", "_").Trim("_")
    if ([string]::IsNullOrWhiteSpace($slug)) {
        return "shot"
    }
    return $slug.Substring(0, [Math]::Min(22, $slug.Length))
}

# Pipe only verified frames. Use wall time so slow frames stay visible.
$VideoProcess = $null
$VideoTask = $null
$VideoCancel = $null
$VideoProgress = Join-Path $Work "video-$Token.progress"
$VideoFile = Join-Path $OutDir "native-window.mp4"
function Start-CaptureVideo {
    if ($script:VideoProcess -or (Test-Path -LiteralPath $VideoFile)) {
        throw "refusing to overwrite native video evidence"
    }
    Switch-CaptureWindow
    $bounds = [CrudeShot.Native]::ClientScreenRect($CaptureHwnd)
    $resolution = "{0}x{1}" -f ($bounds.Right-$bounds.Left), ($bounds.Bottom-$bounds.Top)
    $info = [Diagnostics.ProcessStartInfo]::new()
    $info.FileName = Find-Executable $env:FFMPEG_BIN "ffmpeg.exe"
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $info.RedirectStandardInput = $true
    $info.RedirectStandardError = $true
    foreach ($arg in @('-hide_banner','-loglevel','error','-n','-stats_period','0.1','-progress',$VideoProgress,
        '-f','rawvideo','-pixel_format','bgra','-video_size',$resolution,'-framerate','60','-use_wallclock_as_timestamps','1','-i','pipe:0',
        '-an','-vf','pad=ceil(iw/2)*2:ceil(ih/2)*2','-c:v','libx264','-preset','ultrafast',
        '-crf','15','-threads','2','-pix_fmt','yuv420p','-fps_mode','vfr','-movflags','+faststart',$VideoFile)) {
        $info.ArgumentList.Add($arg)
    }
    $script:VideoProcess = [Diagnostics.Process]::Start($info)
    $script:VideoErrors = $VideoProcess.StandardError.ReadToEndAsync()
    $script:VideoCancel = [Threading.CancellationTokenSource]::new()
    $script:VideoClock = [Diagnostics.Stopwatch]::StartNew()
    $script:VideoTask = [CrudeShot.Native]::Record($CaptureHwnd, $bounds, $VideoProcess.StandardInput.BaseStream, $VideoCancel.Token)
    $timer = [Diagnostics.Stopwatch]::StartNew()
    while ($timer.ElapsedMilliseconds -lt 10000) {
        if ($VideoTask.IsFaulted) { throw $VideoTask.Exception.GetBaseException() }
        if ($VideoProcess.HasExited) { throw "video startup failed: $($VideoErrors.Result)" }
        Assert-CaptureRunning -WindowHandle $CaptureHwnd -LogPath $Log
        if ((Test-Path -LiteralPath $VideoProgress) -and
            (Select-String -LiteralPath $VideoProgress -Pattern '^frame=[1-9]' -Quiet)) { return }
        Start-Sleep -Milliseconds 50
    }
    throw "no frame from the dedicated window in 10 seconds"
}

function Stop-CaptureVideo {
    if (-not $script:VideoProcess) { throw "video:stop requires video:start" }
    if ($VideoProcess.HasExited) { throw "recorder exited before video:stop: $($VideoErrors.Result)" }
    $VideoCancel.Cancel()
    if (-not $VideoTask.Wait(5000)) { throw "video capture did not stop" }
    $VideoCancel.Dispose()
    $script:VideoCancel = $null
    $VideoProcess.StandardInput.Close()
    if (-not $VideoProcess.WaitForExit(10000)) { throw "video finalization timed out" }
    if ($VideoProcess.ExitCode -ne 0 -or -not (Test-Path -LiteralPath $VideoFile) -or
        (Get-Item -LiteralPath $VideoFile).Length -eq 0) { throw "recording failed: $($VideoErrors.Result)" }
    $VideoProcess.Dispose()
    $script:VideoProcess = $null
    Write-Host "saved $VideoFile"
}

$ShotNumber = 0
function Save-Shot {
    param([string]$Label = "shot")
    $script:ShotNumber++
    $fileName = "{0:D2}-{1}.png" -f $script:ShotNumber, (Convert-ToSlug $Label)
    $path = Join-Path $OutDir $fileName
    # A frame counts only when the window had the focus before and after it.
    for ($take = 1; ; $take++) {
        Switch-CaptureWindow
        & $NirCmd savescreenshotwin $path
        for ($attempt = 0; $attempt -lt 40; $attempt++) {
            if ((Test-Path $path) -and (Get-Item $path).Length -gt 0) {
                break
            }
            Start-Sleep -Milliseconds 50
        }
        if ([CrudeShot.Native]::GetForegroundWindow() -eq $CaptureHwnd) { break }
        Remove-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
        if ($take -ge 10) {
            throw "capture discarded because another window became active 10 times"
        }
        Write-Host "retake ${take}: another window became active"
        Start-Sleep -Milliseconds 1000
    }
    if (-not (Test-Path $path) -or (Get-Item $path).Length -eq 0) {
        throw "NirCmd did not produce $path"
    }
    Write-Host "saved $path"
}

# Windows Terminal's client includes profile padding and a scrollbar. Measure
# an actual visible terminal cell instead of stretching a grid across that box.
function Get-CaptureGrid {
    Add-Type -AssemblyName UIAutomationClient
    Add-Type -AssemblyName UIAutomationTypes
    Assert-CaptureRunning -WindowHandle $CaptureHwnd -LogPath $Log
    $window = [Windows.Automation.AutomationElement]::FromHandle($CaptureHwnd)
    $condition = [Windows.Automation.PropertyCondition]::new(
        [Windows.Automation.AutomationElement]::ClassNameProperty, "TermControl")
    $terminal = $window.FindFirst([Windows.Automation.TreeScope]::Descendants, $condition)
    if ($null -eq $terminal) { throw "cannot find the captured terminal's text grid" }
    $pattern = $terminal.GetCurrentPattern([Windows.Automation.TextPattern]::Pattern)
    $visible = @($pattern.GetVisibleRanges())
    if ($visible.Count -ne 1) { throw "the captured terminal has no unique visible text range" }
    $cell = $visible[0].Clone()
    $cell.MoveEndpointByRange([Windows.Automation.Text.TextPatternRangeEndpoint]::End,
        $cell, [Windows.Automation.Text.TextPatternRangeEndpoint]::Start)
    [void]$cell.MoveEndpointByUnit([Windows.Automation.Text.TextPatternRangeEndpoint]::End,
        [Windows.Automation.Text.TextUnit]::Character, 1)
    # The .NET client returns Rect[], not the COM provider's flat double array.
    $bounds = @($cell.GetBoundingRectangles())
    if ($bounds.Count -ne 1 -or $bounds[0].Width -le 0 -or $bounds[0].Height -le 0) {
        throw "cannot measure the captured terminal's first cell"
    }
    return [pscustomobject]@{
        Left = $bounds[0].X; Top = $bounds[0].Y
        CellWidth = $bounds[0].Width; CellHeight = $bounds[0].Height
    }
}

function Get-CellPoint {
    param([int]$Column, [int]$Row, [int]$Cols, [int]$Rows)
    if ($Column -lt 0 -or $Column -ge $Cols -or $Row -lt 0 -or $Row -ge $Rows) {
        throw "cell ($Column,$Row) is outside the ${Cols}x${Rows} grid"
    }
    $grid = Get-CaptureGrid
    return [pscustomobject]@{
        X = [int][Math]::Floor($grid.Left + ($Column + 0.5) * $grid.CellWidth)
        Y = [int][Math]::Floor($grid.Top + ($Row + 0.5) * $grid.CellHeight)
    }
}

function Set-CursorToCell {
    param([int]$Column, [int]$Row)
    $point = Get-CellPoint $Column $Row -Cols $Cols -Rows $Rows
    [CrudeShot.Native]::MovePointer($point.X, $point.Y)
}

function Move-ToCell {
    param([int]$Column, [int]$Row)
    Switch-CaptureWindow
    Set-CursorToCell $Column $Row
}

function Send-MouseButton {
    param([int]$Button, [bool]$Down)
    $flag = switch ($Button) {
        1 { if ($Down) { 0x0002 } else { 0x0004 } }
        2 { if ($Down) { 0x0020 } else { 0x0040 } }
        3 { if ($Down) { 0x0008 } else { 0x0010 } }
        default { throw "unsupported mouse button $Button" }
    }
    [CrudeShot.Native]::mouse_event($flag, 0, 0, 0, [UIntPtr]::Zero)
}

function Send-MouseWheel {
    param([int]$Notches, [bool]$Horizontal)
    $flag = if ($Horizontal) { 0x1000 } else { 0x0800 }
    [CrudeShot.Native]::mouse_event($flag, 0, 0, $Notches * 120, [UIntPtr]::Zero)
}

function Get-VirtualKey {
    param([string]$Name)
    $named = @{
        "backspace" = 0x08; "tab" = 0x09; "return" = 0x0D; "enter" = 0x0D
        "escape" = 0x1B; "esc" = 0x1B; "capslock" = 0x14; "space" = 0x20; "pageup" = 0x21
        "pagedown" = 0x22; "end" = 0x23; "home" = 0x24; "left" = 0x25
        "up" = 0x26; "right" = 0x27; "down" = 0x28; "insert" = 0x2D
        "delete" = 0x2E; "f1" = 0x70; "f2" = 0x71; "f3" = 0x72
        "f4" = 0x73; "f5" = 0x74; "f6" = 0x75; "f7" = 0x76
        "f8" = 0x77; "f9" = 0x78; "f10" = 0x79; "f11" = 0x7A
        "f12" = 0x7B
    }
    $lower = $Name.ToLowerInvariant()
    if ($named.ContainsKey($lower)) {
        return [pscustomobject]@{ Key = [UInt16]$named[$lower]; Modifiers = @() }
    }
    if ($Name.Length -ne 1) {
        throw "unsupported key name $Name"
    }
    $character = $Name[0]
    $codePoint = [int]$character
    if ($codePoint -ge 0x61 -and $codePoint -le 0x7A) {
        return [pscustomobject]@{
            Key = [UInt16][char]::ToUpperInvariant($character)
            Modifiers = @()
        }
    }
    if ($codePoint -ge 0x41 -and $codePoint -le 0x5A) {
        return [pscustomobject]@{
            Key = [UInt16]$character
            Modifiers = @([UInt16]0x10)
        }
    }
    if ($codePoint -ge 0x30 -and $codePoint -le 0x39) {
        return [pscustomobject]@{ Key = [UInt16]$character; Modifiers = @() }
    }
    $scan = [CrudeShot.Native]::VkKeyScanW($character)
    if ($scan -eq -1) {
        throw "Windows has no virtual-key mapping for $Name"
    }
    $modifiers = @()
    $state = ($scan -shr 8) -band 0xFF
    if (($state -band 1) -ne 0) { $modifiers += [UInt16]0x10 }
    if (($state -band 2) -ne 0) { $modifiers += [UInt16]0x11 }
    if (($state -band 4) -ne 0) { $modifiers += [UInt16]0x12 }
    return [pscustomobject]@{ Key = [UInt16]($scan -band 0xFF); Modifiers = $modifiers }
}

$script:KeyRemapSources = $null

# A key step names the key the application must receive. PowerToys Keyboard
# Manager also remaps injected input, so a user who swapped Esc and Caps Lock
# would otherwise turn key:Escape into Caps Lock. Inject the key that the
# active single-key remaps turn into the requested one.
function Get-KeyRemapSources {
    $sources = @{}
    if (-not (Get-Process -Name "PowerToys.KeyboardManagerEngine" -ErrorAction SilentlyContinue)) {
        return $sources
    }
    $path = Join-Path $env:LOCALAPPDATA "Microsoft\PowerToys\Keyboard Manager\default.json"
    if (-not (Test-Path -LiteralPath $path)) {
        return $sources
    }
    $config = Get-Content -LiteralPath $path -Raw | ConvertFrom-Json
    foreach ($remap in @($config.remapKeys.inProcess)) {
        $from, $to = "$($remap.originalKeys)", "$($remap.newRemapKeys)"
        if ($from -match '^\d+$' -and $to -match '^\d+$') {
            $sources[[UInt16]$to] = [UInt16]$from
        }
    }
    foreach ($to in @($sources.Keys)) {
        Write-Host ("key remap: virtual key 0x{0:X2} is sent as 0x{1:X2} (PowerToys Keyboard Manager)" -f $to, $sources[$to])
    }
    return $sources
}

function Resolve-InjectedKey {
    param([UInt16]$Key)
    if ($null -eq $script:KeyRemapSources) {
        $script:KeyRemapSources = Get-KeyRemapSources
    }
    if ($script:KeyRemapSources.ContainsKey($Key)) {
        return $script:KeyRemapSources[$Key]
    }
    return $Key
}

function Send-KeySpec {
    param([string]$Spec)
    Switch-CaptureWindow
    $parts = $Spec.Split("+", [StringSplitOptions]::RemoveEmptyEntries)
    if ($parts.Count -eq 0) {
        throw "empty key specification"
    }
    $modifiers = @()
    $keyName = $parts[-1]
    foreach ($part in $parts[0..([Math]::Max(0, $parts.Count - 2))]) {
        if ($parts.Count -eq 1) {
            break
        }
        switch ($part.ToLowerInvariant()) {
            "ctrl" { $modifiers += [UInt16]0x11 }
            "control" { $modifiers += [UInt16]0x11 }
            "alt" { $modifiers += [UInt16]0x12 }
            "shift" { $modifiers += [UInt16]0x10 }
            "win" { $modifiers += [UInt16]0x5B }
            "super" { $modifiers += [UInt16]0x5B }
            default { throw "unsupported key modifier $part" }
        }
    }
    $resolved = Get-VirtualKey $keyName
    foreach ($implicit in $resolved.Modifiers) {
        if ($modifiers -notcontains $implicit) {
            $modifiers += $implicit
        }
    }
    $modifiers = @($modifiers | ForEach-Object { Resolve-InjectedKey $_ })
    [CrudeShot.Native]::SendChord([UInt16[]]$modifiers, (Resolve-InjectedKey ([UInt16]$resolved.Key)))
}

function Split-Numbers {
    param([string]$Value, [int]$Expected)
    $parts = $Value.Split(",")
    if ($parts.Count -ne $Expected) {
        throw "expected $Expected comma-separated values, got $Value"
    }
    return @($parts | ForEach-Object { [int]$_ })
}

try {
    try {
        $LockStream = [IO.File]::Open(
            $LockPath,
            [IO.FileMode]::OpenOrCreate,
            [IO.FileAccess]::ReadWrite,
            [IO.FileShare]::None
        )
    } catch [IO.IOException] {
        throw "another scripts/tuishot.ps1 capture is already running"
    }

    # Keep Win32, UI Automation and SendInput in physical coordinates when the
    # capture moves between monitors with different scaling. Restore our thread
    # context after closing the exact owned window.
    $PreviousDpiContext = [CrudeShot.Native]::SetThreadDpiAwarenessContext([IntPtr](-4))
    if ($PreviousDpiContext -eq [IntPtr]::Zero) {
        throw "cannot enable per-monitor capture coordinates"
    }
    Test-CaptureSteps $Steps
    [IO.File]::WriteAllText($Log, "", [Text.UTF8Encoding]::new($false))

    $Wt = Find-Executable "" "wt.exe"
    $NirCmd = Find-Executable $env:NIRCMD "nircmd.exe"

    if ([string]::IsNullOrWhiteSpace($CrudeBin)) {
        Write-Host "== building crude =="
        . (Join-Path $PSScriptRoot "libghostty_env.ps1")
        Push-Location $Repo
        try {
            & go build -o $BuiltBin .
            if ($LASTEXITCODE -ne 0) {
                throw "go build failed"
            }
        } finally {
            Pop-Location
        }
        $CrudeBin = $BuiltBin
    } else {
        $CrudeBin = (Resolve-Path $CrudeBin).Path
    }

    # A .cmd wrapper (for example one that sets CRUDE_HOME) needs `call`, or
    # the launcher never returns to write the exit marker. An executable runs
    # directly, because `call` would double the carets in its arguments.
    $invoke = if ($CrudeBin -match '\.(cmd|bat)$') { 'call ' } else { '' }
    $launchText = @"
@echo off
set "NO_COLOR="
set "NO_COLOUR="
set "CLICOLOR="
set "CRUDE_TUISHOT=1"
set "COLORTERM=truecolor"
set "TERM=xterm-256color"
cd /d "$CrudeCwd" || exit /b 1
$invoke"$CrudeBin" $CrudeArgs 2>>"$Log"
>>"$Log" echo CRUDE-EXITED rc=%ERRORLEVEL%
ping -n 900 127.0.0.1 >nul
"@
    [IO.File]::WriteAllText($Launch, $launchText, [Text.ASCIIEncoding]::new())

    $before = @{}
    foreach ($window in Get-WindowsTerminalWindows) {
        $before[$window.Handle.ToInt64()] = $true
    }

    $wtArguments = @(
        "-w", $WindowName,
        "--pos", "$WindowX,$WindowY",
        "--size", "$Cols,$Rows",
        "--focus",
        "new-tab"
    )
    # A named Windows Terminal profile supplies its font and colors; the
    # default profile is used otherwise.
    if (-not [string]::IsNullOrWhiteSpace($WtProfile)) {
        $wtArguments += @("--profile", $WtProfile)
    }
    $wtArguments += @(
        "--title", $WindowName,
        "--suppressApplicationTitle",
        "cmd.exe", "/d", "/q", "/c", $Launch
    )
    $startInfo = [Diagnostics.ProcessStartInfo]::new()
    $startInfo.FileName = $Wt
    $startInfo.UseShellExecute = $false
    foreach ($argument in $wtArguments) {
        [void]$startInfo.ArgumentList.Add($argument)
    }
    [void][Diagnostics.Process]::Start($startInfo)

    for ($attempt = 0; $attempt -lt 120; $attempt++) {
        $candidates = @(
            Get-WindowsTerminalWindows | Where-Object {
                -not $before.ContainsKey($_.Handle.ToInt64())
            }
        )
        $titled = @($candidates | Where-Object { $_.Title -eq $WindowName })
        if ($titled.Count -eq 1) {
            $CaptureHwnd = $titled[0].Handle
            break
        }
        if ($titled.Count -gt 1) {
            throw "multiple Windows Terminal windows claimed the unique capture title"
        }
        Start-Sleep -Milliseconds 125
    }
    if ($CaptureHwnd -eq [IntPtr]::Zero) {
        throw "Windows Terminal did not create a dedicated window"
    }

    Switch-CaptureWindow
    $client = [CrudeShot.Native]::ClientScreenRect($CaptureHwnd)
    $clientWidth = $client.Right - $client.Left
    $clientHeight = $client.Bottom - $client.Top
    Write-Host ("window=0x{0:X} client={1}x{2}+{3}+{4} grid={5}x{6}" -f
        $CaptureHwnd.ToInt64(), $clientWidth, $clientHeight,
        $client.Left, $client.Top, $Cols, $Rows)

    Wait-Seconds $PaintWait
    Save-Shot "boot"

    foreach ($step in $Steps) {
        Assert-CaptureRunning -WindowHandle $CaptureHwnd -LogPath $Log
        if ($VideoProcess -and $VideoTask.IsFaulted) { throw $VideoTask.Exception.GetBaseException() }
        if ($step -eq 'video:start') {
            Start-CaptureVideo
        } elseif ($step -eq 'video:stop') {
            Stop-CaptureVideo
        } elseif ($step -match '^record:([0-9]+)$') {
            $seconds = [int]$Matches[1]
            Start-CaptureVideo
            Wait-Seconds ([Math]::Max(0.0, $seconds - $VideoClock.Elapsed.TotalSeconds))
            Stop-CaptureVideo
        } elseif ($step -match '^resize:([0-9]+)x([0-9]+)$') {
            $nextCols, $nextRows = [int]$Matches[1], [int]$Matches[2]
            if ($nextCols -lt 20 -or $nextRows -lt 8) { throw 'resize requires at least 20x8 cells' }
            $grid = Get-CaptureGrid
            $dx = [int](($nextCols - $Cols) * $grid.CellWidth)
            $dy = [int](($nextRows - $Rows) * $grid.CellHeight)
            $old = [CrudeShot.Native]::ClientScreenRect($CaptureHwnd)
            $handleText = "0x{0:X}" -f $CaptureHwnd.ToInt64()
            & $NirCmd win move handle $handleText 0 0 $dx $dy
            Wait-Seconds $StepWait
            $now = [CrudeShot.Native]::ClientScreenRect($CaptureHwnd)
            if ([Math]::Abs(($now.Right - $now.Left) - ($old.Right - $old.Left) - $dx) -ge $grid.CellWidth -or
                [Math]::Abs(($now.Bottom - $now.Top) - ($old.Bottom - $old.Top) - $dy) -ge $grid.CellHeight) {
                throw 'the terminal did not accept the requested resize'
            }
            $Cols, $Rows = $nextCols, $nextRows
            Save-Shot "resize-${Cols}x${Rows}"
        } elseif ($step -match "^await:(.*)$") {
            $marker = $Matches[1]
            $patience = if ($env:AWAIT_SECONDS) { [int]$env:AWAIT_SECONDS } else { 30 }
            Wait-CaptureBoundary -WindowHandle $CaptureHwnd -LogPath $Log -Marker $marker -TimeoutMilliseconds ($patience * 1000)
            Wait-Seconds $StepWait
            Save-Shot "await-$marker"
        } elseif ($step -match "^quit:(.*)$") {
            Send-KeySpec $Matches[1]
            Wait-CaptureBoundary -WindowHandle $CaptureHwnd -LogPath $Log -Exit
        } elseif ($step -match "^key:(.*)$") {
            $spec = $Matches[1]
            Send-KeySpec $spec
            Wait-Seconds $StepWait
            Save-Shot "key-$spec"
        } elseif ($step -match "^type:(.*)$") {
            Switch-CaptureWindow
            [CrudeShot.Native]::SendUnicode($Matches[1])
            Wait-Seconds $StepWait
            Save-Shot "type-$($Matches[1])"
        } elseif ($step -match "^click:(.*)$") {
            $parts = $Matches[1].Split(",")
            if ($parts.Count -lt 2 -or $parts.Count -gt 3) {
                throw "click expects col,row[,button]"
            }
            $button = if ($parts.Count -eq 3) { [int]$parts[2] } else { 1 }
            Move-ToCell ([int]$parts[0]) ([int]$parts[1])
            Send-MouseButton $button $true
            Send-MouseButton $button $false
            Wait-Seconds $StepWait
            Save-Shot "click-$($Matches[1])"
        } elseif ($step -match "^move:(.*)$") {
            $values = Split-Numbers $Matches[1] 2
            Move-ToCell $values[0] $values[1]
            Wait-Seconds $StepWait
            Save-Shot "move-$($Matches[1])"
        } elseif ($step -match "^drop:(.*)$") {
            # Use a real OLE FileDrop, not the clipboard or simulated typing.
            # Never offer user files, or let another window take this drop.
            $values = Split-Numbers $Matches[1] 2
            Add-Type -AssemblyName System.Windows.Forms
            if ([Windows.Forms.Application]::OleRequired() -ne 'STA') { throw 'drop requires pwsh -Sta' }
            $file = Join-Path $OutDir "drop $ShotNumber.txt"
            $stream = [IO.File]::Open($file, 'CreateNew', 'Write')
            try {
                $bytes = [Text.Encoding]::UTF8.GetBytes("Crude file drop $Token")
                $stream.Write($bytes, 0, $bytes.Length)
            } finally { $stream.Dispose() }
            $data = [Windows.Forms.DataObject]::new()
            $data.SetData([Windows.Forms.DataFormats]::FileDrop, [string[]]@($file))
            $source = [Windows.Forms.Control]::new()
            try {
                $dragClock = [Diagnostics.Stopwatch]::new()
                $source.add_QueryContinueDrag({
                    param($sourceControl, $query)
                    $query.Action = if ($query.EscapePressed -or ![CrudeShot.Native]::PointerOver($CaptureHwnd)) {
                        [Windows.Forms.DragAction]::Cancel
                    } elseif ($dragClock.ElapsedMilliseconds -lt 300) {
                        [Windows.Forms.DragAction]::Continue
                    } else { [Windows.Forms.DragAction]::Drop }
                })
                Move-ToCell $values[0] $values[1]
                if (![CrudeShot.Native]::PointerOver($CaptureHwnd)) { throw "drop outside capture window" }
                $dragClock.Start()
                $release = [CrudeShot.Native]::ReleaseDrop($CaptureHwnd)
                $effect = $source.DoDragDrop($data, [Windows.Forms.DragDropEffects]::Copy)
                $release.Wait()
                if ($effect -ne [Windows.Forms.DragDropEffects]::Copy) { throw "Windows Terminal refused the file drop" }
                Write-Host "verified file drop at $($values[0]),$($values[1])"
            } finally { $source.Dispose() }
            Wait-Seconds $StepWait
            Save-Shot "drop"
        } elseif ($step -match "^(dragout|tear):(.*)$") {
            $export = $Matches[1] -eq 'dragout'
            $values = Split-Numbers $Matches[2] 2
            if ($env:CRUDE_VISUAL_DRAG -ne '1' -or $CrudeArgs -ne '-test.run=^TestDragVisualAcceptance$') {
                throw 'dragout and tear require the isolated drag fixture'
            }
            Add-Type -AssemblyName System.Windows.Forms
            # Keep the receiver's STA pumping even while this thread drives
            # the terminal. OLE needs synchronous calls to the other window.
            $receiver = [hashtable]::Synchronized(@{ Handle = [IntPtr]::Zero; Items = $null; entered = $null })
            $hostThread = [RunspaceFactory]::CreateRunspace()
            $hostThread.ApartmentState = 'STA'
            $hostThread.Open()
            $hostJob = [PowerShell]::Create()
            $hostJob.Runspace = $hostThread
            $held = $false
            $running = $null
            try {
                # UI Automation and Forms load DPI-aware assemblies. Measure
                # both windows in physical coordinates after initialization.
                $null = Get-CaptureGrid
                [void][CrudeShot.Native]::SetThreadDpiAwarenessContext([IntPtr](-4))
                $area = [Windows.Forms.Screen]::FromHandle($CaptureHwnd).WorkingArea
                $r = [CrudeShot.Native]::ClientScreenRect($CaptureHwnd)
                $left = $r.Right + 32
                if ($left + 132 -gt $area.Right) { $left = $r.Left - 164 }
                if ($left -lt $area.Left) { throw 'leave room beside the capture for the drag receiver' }
                [void]$hostJob.AddScript({
                    param($state, $x, $y, $title)
                    [void][CrudeShot.Native]::SetThreadDpiAwarenessContext([IntPtr](-4))
                    $form = [Windows.Forms.Form]::new()
                    try {
                        $form.Text = $title
                        $form.StartPosition = 'Manual'
                        $form.AutoScaleMode = 'None'
                        $form.FormBorderStyle = 'None'
                        $form.TopMost = $true
                        $form.SetBounds($x, $y, 132, 112)
                        $form.AllowDrop = $true
                        $form.add_DragEnter({
                            param($control, $eventArgs)
                            $state.entered = $eventArgs.AllowedEffect
                            if ($eventArgs.Data.GetDataPresent([Windows.Forms.DataFormats]::FileDrop) -and
                                $eventArgs.AllowedEffect -eq [Windows.Forms.DragDropEffects]::Copy) {
                                $eventArgs.Effect = [Windows.Forms.DragDropEffects]::Copy
                            }
                        })
                        $form.add_DragDrop({
                            param($control, $eventArgs)
                            $state.Items = $eventArgs.Data.GetData([Windows.Forms.DataFormats]::FileDrop)
                            $eventArgs.Effect = [Windows.Forms.DragDropEffects]::Copy
                        })
                        $form.add_Shown({ $state.Handle = $form.Handle })
                        [Windows.Forms.Application]::Run($form)
                    } finally {
                        $state.Handle = [IntPtr]::Zero
                        $form.Dispose()
                    }
                }).AddArgument($receiver).AddArgument($left).AddArgument($r.Top+35).AddArgument("Crude drag test $Token")
                $running = $hostJob.BeginInvoke()
                for ($i=0; $i -lt 100 -and !$running.IsCompleted -and $receiver.Handle -eq [IntPtr]::Zero; $i++) {
                    Wait-Seconds 0.025
                }
                if ($receiver.Handle -eq [IntPtr]::Zero) { throw "missing drag receiver: $($hostJob.Streams.Error)" }
                Switch-CaptureWindow
                Wait-Seconds 0.1
                Set-CursorToCell $values[0] $values[1]
                if (![CrudeShot.Native]::PointerOver($CaptureHwnd)) { throw 'wrong drag source' }
                Send-MouseButton 1 $true
                $held = $true
                Wait-Seconds 0.18
                Set-CursorToCell ($values[0]+3) ($values[1]+1)
                Wait-Seconds 0.28
                Save-Shot 'before-exit'
                [void][CrudeShot.Native]::SetThreadDpiAwarenessContext([IntPtr](-4))
                $box = [CrudeShot.Native]::ClientScreenRect($receiver.Handle)
                $rx = [int](($box.Left + $box.Right) / 2)
                $ry = [int](($box.Top + $box.Bottom) / 2)
                if ($rx -ge $r.Left -and $rx -le $r.Right) { throw 'drag receiver overlaps the terminal' }
                if (!$area.Contains($rx, $ry)) { throw 'drag receiver left the capture monitor' }
                for ($i=0; $i -lt 18; $i++) {
                    [CrudeShot.Native]::MovePointer(($rx + $i % 3), $ry)
                    Wait-Seconds 0.018
                }
                [CrudeShot.Native]::MovePointer($rx, $ry)
                if (![CrudeShot.Native]::PointerHits($receiver.Handle)) {
                    $actual = [Windows.Forms.Cursor]::Position
                    throw "wrong drag receiver: $([CrudeShot.Native]::PointerClass()) at $actual, expected $rx,$ry $([CrudeShot.Native]::ReceiverState($receiver.Handle))"
                }
                Send-MouseButton 1 $false
                $held = $false
                Wait-Seconds 0.45
                if ($export) {
                    $items = @($receiver.Items)
                    if ($items.Count -ne 1 -or !$items[0] -or [IO.Path]::GetFileName($items[0]) -ne 'notes.txt' -or
                        [IO.File]::ReadAllText($items[0]) -cne 'notes') {
                        Save-Shot 'failed-export'
                        throw "expected a copy of the synthetic notes.txt; effect=$($receiver.entered), errors=$($hostJob.Streams.Error)"
                    }
                    Write-Host 'verified outbound OLE file and original bytes'
                } elseif ($receiver.Items) { throw 'tab tear unexpectedly exported a file' }
            } finally {
                if ($held) {
                    if ([CrudeShot.Native]::GetForegroundWindow() -eq $CaptureHwnd) {
                        [CrudeShot.Native]::SendChord([UInt16[]]@(), (Resolve-InjectedKey 0x1B))
                        Set-CursorToCell $values[0] $values[1]
                    }
                    Send-MouseButton 1 $false
                    Wait-Seconds 0.25
                }
                if ($receiver.Handle -ne [IntPtr]::Zero) {
                    [void][CrudeShot.Native]::PostMessage($receiver.Handle, [CrudeShot.Native]::WM_CLOSE, [IntPtr]::Zero, [IntPtr]::Zero)
                }
                if ($running) { [void]$hostJob.EndInvoke($running) }
                $hostJob.Dispose()
                $hostThread.Dispose()
            }
            Switch-CaptureWindow
            Wait-Seconds $StepWait
            Save-Shot 'outside'
        } elseif ($step -match "^drag:(.*)$") {
            $values = Split-Numbers $Matches[1] 4
            Switch-CaptureWindow
            Set-CursorToCell $values[0] $values[1]
            Send-MouseButton 1 $true
            Wait-Seconds 0.25
            Set-CursorToCell $values[2] $values[3]
            Wait-Seconds 0.25
            Save-Shot "dragheld-$($Matches[1])"
            Send-MouseButton 1 $false
            Wait-Seconds $StepWait
            Save-Shot "drag-$($Matches[1])"
        } elseif ($step -match "^dragburst:(.*)$") {
            $values = Split-Numbers $Matches[1] 5
            $count = [Math]::Max(1, $values[4])
            Switch-CaptureWindow
            Set-CursorToCell $values[0] $values[1]
            Send-MouseButton 1 $true
            for ($index = 1; $index -le $count; $index++) {
                $column = $values[0] + [int](($values[2] - $values[0]) * $index / $count)
                $row = $values[1] + [int](($values[3] - $values[1]) * $index / $count)
                Set-CursorToCell $column $row
            }
            Send-MouseButton 1 $false
            Wait-Seconds $StepWait
            Save-Shot "dragburst-$($Matches[1])"
        } elseif ($step -match "^wheel:(.*)$") {
            $values = Split-Numbers $Matches[1] 3
            Move-ToCell $values[0] $values[1]
            Send-MouseWheel (-$values[2]) $false
            Wait-Seconds $StepWait
            Save-Shot "wheel-$($Matches[1])"
        } elseif ($step -match "^hwheel:(.*)$") {
            $values = Split-Numbers $Matches[1] 3
            Move-ToCell $values[0] $values[1]
            Send-MouseWheel $values[2] $true
            Wait-Seconds $StepWait
            Save-Shot "hwheel-$($Matches[1])"
        } elseif ($step -match "^sleep:(.*)$") {
            Wait-Seconds ([double]$Matches[1])
        } elseif ($step -match "^mark:(.*)$") {
            # Latency evidence: the next step's input follows this wall-clock
            # time, so an external observer (a provider fixture) can subtract.
            $stamp = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds()
            [IO.File]::AppendAllText((Join-Path $OutDir "marks.tsv"), "$($Matches[1])`t$stamp`n")
        } elseif ($step -eq "shot") {
            Save-Shot "extra"
        } elseif ($step -match "^shot:(.*)$") {
            Save-Shot $Matches[1]
        } else {
            throw "unknown step: $step"
        }
    }

    Write-Host "== crude stderr tail =="
    if (Test-Path $Log) {
        Get-Content $Log -Tail 30
    }
} finally {
    if ($script:VideoProcess) {
        try {
            if ($VideoCancel) { $VideoCancel.Cancel() }
            if (-not $VideoProcess.HasExited) { $VideoProcess.Kill(); [void]$VideoProcess.WaitForExit(5000) }
            $VideoProcess.Dispose()
            if ($VideoTask) { [void][Threading.Tasks.Task]::WaitAny(@($VideoTask), 5000) }
            if ($VideoCancel) { $VideoCancel.Dispose() }
        } catch { Write-Warning "Could not stop the dedicated recorder: $_" }
    }
    Remove-Item -LiteralPath $VideoProgress -Force -ErrorAction SilentlyContinue
    if ($CaptureHwnd -ne [IntPtr]::Zero -and -not $KeepOpen) {
        [CrudeShot.Native]::PostMessage(
            $CaptureHwnd,
            [CrudeShot.Native]::WM_CLOSE,
            [IntPtr]::Zero,
            [IntPtr]::Zero
        ) | Out-Null
        for ($attempt = 0; $attempt -lt 40 -and [CrudeShot.Native]::IsWindow($CaptureHwnd); $attempt++) {
            Start-Sleep -Milliseconds 125
        }
        if ([CrudeShot.Native]::IsWindow($CaptureHwnd)) {
            $handleText = "0x{0:X}" -f $CaptureHwnd.ToInt64()
            & $NirCmd win close handle $handleText
        }
    } elseif ($CaptureHwnd -ne [IntPtr]::Zero) {
        Write-Host ("KEEP_OPEN=1: close the dedicated window handle 0x{0:X} when review is complete" -f $CaptureHwnd.ToInt64())
    }
    Remove-Item -LiteralPath $Launch -Force -ErrorAction SilentlyContinue
    if ($null -ne $LockStream) {
        $LockStream.Dispose()
    }
    if ($PreviousDpiContext -ne [IntPtr]::Zero) {
        [void][CrudeShot.Native]::SetThreadDpiAwarenessContext($PreviousDpiContext)
    }
}
