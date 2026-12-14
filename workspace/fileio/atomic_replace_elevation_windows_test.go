package fileio

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"crude/internal/elevation"
)

// A file that a program created with administrator rights belongs to the
// Administrators group; the same file from a standard process belongs to the
// account. A checked save always takes the shared replacement on Windows, so
// it must treat the two as the same person, while any change for another
// account, the protection flag or the label still refuses the replacement.
func TestSharedReplacementTreatsAccountAndAdministratorsAsOnePerson(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me := user.User.Sid.String()
	other := "S-1-5-21-1111111111-2222222222-3333333333-1001"
	group := "G:" + me
	inherited := func(owner, creator string) string {
		return "O:" + owner + group + "D:(A;ID;FA;;;SY)(A;ID;FA;;;BA)(A;ID;FA;;;" + me + ")(A;ID;0x1301bf;;;" + creator + ")"
	}
	for _, tt := range []struct {
		name, a, b string
		same       bool
	}{
		{"identical", inherited(me, me), inherited(me, me), true},
		{"owner is the account or Administrators", inherited(me, me), inherited("BA", me), true},
		{"creator owner entry for either", inherited(me, me), inherited("BA", "BA"), true},
		{"owner is another account", inherited(me, me), inherited(other, me), false},
		{"owner is SYSTEM", inherited(me, me), inherited("SY", me), false},
		{"entry for another account", inherited(me, me), inherited(me, other), false},
		{"entry for Users", inherited(me, me), inherited(me, "BU"), false},
		{"same owner but grant changed", inherited(me, me), inherited(me, "BA"), false},
		{"explicit grant", "O:" + me + group + "D:(A;;FA;;;" + me + ")", "O:BA" + group + "D:(A;;FA;;;BA)", false},
		{"deny changed", "O:" + me + group + "D:(D;ID;FA;;;" + me + ")", "O:BA" + group + "D:(D;ID;FA;;;BA)", false},
		{"protected DACL", "O:" + me + group + "D:(A;;FA;;;" + me + ")", "O:BA" + group + "D:P(A;;FA;;;" + me + ")", false},
		{"different access mask", "O:" + me + group + "D:(A;;FA;;;" + me + ")", "O:BA" + group + "D:(A;;FR;;;BA)", false},
		{"integrity label", "O:" + me + group + "D:(A;;FA;;;" + me + ")", "O:BA" + group + "D:(A;;FA;;;" + me + ")S:(ML;;NW;;;HI)", false},
	} {
		a, err := windows.SecurityDescriptorFromString(tt.a)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		b, err := windows.SecurityDescriptorFromString(tt.b)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got := sameAccess(a, b); got != tt.same {
			t.Errorf("%s: sameAccess = %v, want %v", tt.name, got, tt.same)
		}
		if got := sameAccess(b, a); got != tt.same {
			t.Errorf("%s (reversed): sameAccess = %v, want %v", tt.name, got, tt.same)
		}
	}
}

const standardWriterEnv = "CRUDE_TEST_STANDARD_WRITER_TARGET"

// The real journey: an administrator process creates the file, and a standard
// process of the same account saves it with a checked write while a reader
// keeps it open. Before the fix this failed with "file access metadata
// differs" and Crude could not save the user's own file.
func TestCheckedSaveOfFileCreatedWithAdministratorRights(t *testing.T) {
	if !elevation.Elevated() {
		t.Skip("needs an elevated test process")
	}
	token, err := elevation.StandardToken()
	if errors.Is(err, elevation.ErrNoStandardToken) {
		t.Skip("this account has no standard user token")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	target := filepath.Join(t.TempDir(), "created-as-admin.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestStandardCheckedWriter$", "-test.count=1")
	cmd.Env = append(os.Environ(), standardWriterEnv+"="+target)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(token)}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("standard writer: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new" {
		t.Fatalf("saved file = %q, %v", got, err)
	}
}

// TestStandardCheckedWriter runs with standard rights for the test above.
func TestStandardCheckedWriter(t *testing.T) {
	target := os.Getenv(standardWriterEnv)
	if target == "" {
		t.Skip("started only by TestCheckedSaveOfFileCreatedWithAdministratorRights")
	}
	if elevation.Elevated() {
		t.Fatal("the writer has administrator rights")
	}
	reader, err := OpenReadSharedDelete(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	if err := WriteAtomicChecked(target, []byte("new"), 0o600, nil); err != nil {
		t.Fatalf("checked save of a file created with administrator rights: %v", err)
	}
}
