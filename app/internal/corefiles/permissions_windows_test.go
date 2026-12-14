package corefiles

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func ownerSIDOf(t *testing.T, path string) *windows.SID {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		t.Fatalf("read owner of %s: %v", path, err)
	}
	return owner
}

// A window that the user opened as administrator creates the profile's items
// with the Administrators group as owner. A later normal start must accept
// them, or Crude fails ("another Windows account owns this item") until the
// user reinstalls. Items that other accounts own or can open stay refused.
func TestValidateDescriptorAcceptsItemsFromAdministratorWindows(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me := user.User.Sid.String()
	other := "S-1-5-21-1111111111-2222222222-3333333333-1001"
	for _, tt := range []struct {
		name, sddl string
		ok         bool
	}{
		{"created by this account", "O:" + me + "D:P(A;OICI;FA;;;" + me + ")", true},
		{"created as administrator in the profile", "O:BAD:(A;OICIID;FA;;;SY)(A;OICIID;FA;;;BA)(A;OICIID;FA;;;" + me + ")", true},
		{"created as administrator in a private folder", "O:BAD:(A;OICIID;FA;;;" + me + ")", true},
		{"owned by SYSTEM", "O:SYD:P(A;;FA;;;SY)(A;;FA;;;" + me + ")", true},
		{"owned by another account", "O:" + other + "D:P(A;;FA;;;" + me + ")", false},
		{"another account can open it", "O:BAD:P(A;;FA;;;" + me + ")(A;;FR;;;" + other + ")", false},
		{"Users can open it", "O:BAD:P(A;;FA;;;" + me + ")(A;;0x1200a9;;;BU)", false},
		{"no DACL", "O:BA", false},
	} {
		sd, err := windows.SecurityDescriptorFromString(tt.sddl)
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		err = validateDescriptor(`C:\profile\item`, sd)
		if (err == nil) != tt.ok {
			t.Errorf("%s: validateDescriptor = %v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}

// An elevated process creates items that the Administrators group owns; the
// account's later standard processes validate the same item.
func TestValidatePathAcceptsItemsCreatedWhileElevated(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "created")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePath(dir, true); err != nil {
		t.Fatalf("owner %s: %v", ownerSIDOf(t, dir).String(), err)
	}
}

// A token whose default owner is not the current user (an elevated or network
// logon) creates files owned by that identity even when their DACL is private.
// Securing a core owner path must claim it for the user, or no core can start
// from that logon and handover can never stop the one that already runs.
func TestSecureOwnerPathClaimsOwnershipFromDefaultTokenOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lifetime.lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if err := SecurePath(path, false); err != nil {
		t.Fatalf("securing a path created by this logon failed: %v", err)
	}
	if owner := ownerSIDOf(t, path); !windows.EqualSid(owner, user.User.Sid) {
		t.Fatalf("owner was not claimed for the current user: %s", owner.String())
	}
}
