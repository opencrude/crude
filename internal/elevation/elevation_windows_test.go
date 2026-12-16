package elevation

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Files that an administrator window created belong to the Administrators
// group. They must stay this account's private files, while every account
// that does not already control the user's files stays untrusted.
func TestTrustedOwnerAcceptsOnlyIdentitiesThatControlUserFiles(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	well := func(kind windows.WELL_KNOWN_SID_TYPE) *windows.SID {
		sid, err := windows.CreateWellKnownSid(kind)
		if err != nil {
			t.Fatal(err)
		}
		return sid
	}
	other, err := windows.StringToSid("S-1-5-21-1111111111-2222222222-3333333333-1001")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		sid  *windows.SID
		want bool
	}{
		{"this account", user.User.Sid, true},
		{"Administrators", well(windows.WinBuiltinAdministratorsSid), true},
		{"SYSTEM", well(windows.WinLocalSystemSid), true},
		{"Users", well(windows.WinBuiltinUsersSid), false},
		{"Authenticated Users", well(windows.WinAuthenticatedUserSid), false},
		{"Everyone", well(windows.WinWorldSid), false},
		{"another account", other, false},
		{"no owner", nil, false},
	} {
		if got := TrustedOwner(tt.sid); got != tt.want {
			t.Errorf("%s: TrustedOwner = %v, want %v", tt.name, got, tt.want)
		}
	}
}

// A standard process has no token with fewer rights. It must get a
// clear "no standard token" answer, never a half-built token.
func TestStandardTokenRequiresElevation(t *testing.T) {
	token, err := StandardToken()
	if err == nil {
		defer token.Close()
		if !Elevated() {
			t.Fatal("a standard process got a standard token")
		}
		value, err := tokenUint32(token, windows.TokenElevation)
		if err != nil || value != 0 {
			t.Fatalf("standard token elevation = %d, %v", value, err)
		}
		return
	}
	if Elevated() && !errors.Is(err, ErrNoStandardToken) {
		t.Fatal(err)
	}
	if !Elevated() && !errors.Is(err, ErrNoStandardToken) {
		t.Fatalf("standard process: %v, want ErrNoStandardToken", err)
	}
}

func TestLimitedLogonWithoutDesktopToken(t *testing.T) {
	if !Elevated() {
		t.Skip("needs administrator rights")
	}
	self, err := openProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer self.Close()
	token, err := limitedLogonToken(self)
	if errors.Is(err, ErrNoStandardToken) {
		t.Skip("system account")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	owner, err := tokenInformation(token, windows.TokenOwner)
	if err != nil {
		t.Fatal(err)
	}
	sid, err := currentUser()
	if err != nil || !windows.EqualSid(sid, *(**windows.SID)(unsafe.Pointer(&owner[0]))) {
		t.Fatal("limited logon would create files as another owner")
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range groups.AllGroups() {
		if group.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) && group.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 {
			t.Fatal("the logon kept administrator access")
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestLimitedLogonChild$")
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token)}
	cmd.Env = append(os.Environ(), "CRUDE_TEST_LIMITED_USER="+sid.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("limited logon child: %v: %s", err, out)
	}
}

func TestLimitedLogonChild(t *testing.T) {
	want := os.Getenv("CRUDE_TEST_LIMITED_USER")
	if want == "" {
		t.Skip("only runs in the limited child")
	}
	sid, err := currentUser()
	if err != nil || sid.String() != want || Elevated() {
		t.Fatal("limited logon changed account or kept administrator rights")
	}
	// Objects that the child creates take the token's default DACL. The
	// child must be able to open them, or it cannot start its own children.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("limited logon cannot open its own pipe: %v", err)
	}
	_ = r.Close()
	_ = w.Close()
}
