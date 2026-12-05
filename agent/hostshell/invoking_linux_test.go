package hostshell

import "testing"

func TestLinuxPlatformDistinguishesTermuxAndGuests(t *testing.T) {
	t.Setenv("TERMUX_VERSION", "may have been inherited")
	for _, tc := range []struct{ name, goos, release, exe, parent, want string }{
		{"android", "android", "6.6-android", "/data/local/tmp/crude", "/system/bin/sh", "android"},
		{"termux executable", "android", "6.6-android", "/data/user/10/com.termux/files/usr/bin/crude", "", "termux"},
		{"termux adopted storage", "android", "6.6-android", "/mnt/expand/volume/user/10/com.termux/files/usr/bin/crude", "", "termux"},
		{"termux launcher", "linux", "6.6-android", "/sdcard/crude", "/data/data/com.termux/files/usr/bin/zsh", "termux"},
		{"proot guest", "linux", "6.6-android", "/usr/bin/crude", "/data/data/com.termux/files/usr/bin/proot", "linux"},
		{"inherited termux env", "linux", "6.6-android", "/usr/bin/crude", "/usr/bin/bash", "linux"},
		{"wsl guest", "linux", "6.6.1-MICROSOFT-standard-WSL2", "/usr/bin/crude", "/usr/bin/bash", "wsl"},
		{"not a package prefix", "android", "6.6-android", "/data/data/com.termuxevil/files/usr/bin/crude", "", "android"},
		{"not an installed image", "android", "6.6-android", "/data/data/com.termux/files/home/usr/bin/crude", "", "android"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := linuxPlatform(tc.goos, tc.release, tc.exe, tc.parent, false); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWSLCustomKernelUsesInteropEvidence(t *testing.T) {
	registered := wslInteropRegistered("enabled\ninterpreter /init\nflags: PF\n")
	if !registered || linuxPlatform("linux", "6.6-custom", "/usr/bin/crude", "/usr/bin/bash", registered) != "wsl" {
		t.Fatal("registered WSL interop did not qualify the custom kernel")
	}
	if wslInteropRegistered("enabled\ninterpreter /usr/bin/wine\nflags: PF\n") {
		t.Fatal("a different Windows executable interpreter was mistaken for WSL")
	}
}
