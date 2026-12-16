package elevation

import (
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procCreateRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

// elevated is read once: a process token's elevation never changes.
var elevated = sync.OnceValue(func() bool {
	value, err := tokenUint32(windows.GetCurrentProcessToken(), windows.TokenElevation)
	return err == nil && value != 0
})

// currentUser is the SID of the account this process runs as. An elevated
// and a standard process of one account share it.
var currentUser = sync.OnceValues(func() (*windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return user.User.Sid.Copy()
})

// Elevated reports whether this process runs with administrator rights.
func Elevated() bool { return elevated() }

// TrustedOwner reports whether sid already controls this account's files:
// the account itself, SYSTEM, or the local Administrators group. A process
// that the user opened as administrator creates files that the Administrators
// group owns, so the account's own private files can have that owner. Only
// an administrator can make the group an owner, and an administrator already
// controls every file on the computer, so trusting the group lets no other
// account in.
func TrustedOwner(sid *windows.SID) bool {
	if sid == nil {
		return false
	}
	if sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return true
	}
	user, err := currentUser()
	return err == nil && windows.EqualSid(sid, user)
}

// SameAccount reports whether a and b both stand for this account in a file's
// security: equal SIDs, or each one is the account itself or the local
// Administrators group, which owns what the account creates with
// administrator rights. SYSTEM and other accounts are never interchangeable.
func SameAccount(a, b *windows.SID) bool {
	if a == nil || b == nil {
		return false
	}
	return windows.EqualSid(a, b) || accountOrAdministrators(a) && accountOrAdministrators(b)
}

func accountOrAdministrators(sid *windows.SID) bool {
	if sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return true
	}
	user, err := currentUser()
	return err == nil && windows.EqualSid(sid, user)
}

// ErrNoStandardToken reports that no lower-rights token is available.
var ErrNoStandardToken = errors.New("this Windows account has no token with standard user rights")

// CreateRestrictedToken retains the input handle's access rights. Adjusting
// the default owner and integrity of the result needs TOKEN_ADJUST_DEFAULT.
func openProcessToken() (windows.Token, error) {
	var self windows.Token
	access := uint32(windows.TOKEN_DUPLICATE | windows.TOKEN_QUERY | windows.TOKEN_ASSIGN_PRIMARY | windows.TOKEN_ADJUST_DEFAULT)
	err := windows.OpenProcessToken(windows.CurrentProcess(), access, &self)
	return self, err
}

// StandardToken returns a primary token for this same account with the
// account's standard rights. Windows keeps those rights as the linked token of
// an elevated token, but gives it to a process without the TCB privilege only
// at identification level, so no process can start with it. This copies the
// process's own token and restricts the copy to the linked token's shape: the
// same deny-only groups, privileges, integrity level, default owner and
// default DACL. A process may start a restricted copy of its own token
// without the privilege to assign other tokens. The caller closes the token.
func StandardToken() (windows.Token, error) {
	self, err := openProcessToken()
	if err != nil {
		return 0, err
	}
	defer self.Close()
	kind, err := tokenUint32(self, windows.TokenElevationType)
	if err != nil {
		return 0, err
	}
	if kind == tokenElevationTypeDefault && Elevated() {
		return limitedLogonToken(self)
	}
	if kind != tokenElevationTypeFull {
		return 0, ErrNoStandardToken
	}
	linked, err := self.GetLinkedToken()
	if err != nil {
		return 0, fmt.Errorf("read the standard user token: %w", err)
	}
	defer linked.Close()
	if value, err := tokenUint32(linked, windows.TokenElevation); err != nil || value != 0 {
		return 0, ErrNoStandardToken
	}
	disable, err := denyOnlyGroups(self, linked)
	if err != nil {
		return 0, err
	}
	drop, err := extraPrivileges(self, linked)
	if err != nil {
		return 0, err
	}
	restricted, err := restrictToken(self, 0, disable, drop)
	if err != nil {
		return 0, err
	}
	// Lower the integrity level first; the owner and DACL then match objects
	// that the account's standard processes create.
	for _, class := range []uint32{windows.TokenIntegrityLevel, windows.TokenOwner, windows.TokenDefaultDacl} {
		info, err := tokenInformation(linked, class)
		if err == nil {
			err = windows.SetTokenInformation(restricted, class, &info[0], uint32(len(info)))
		}
		if err != nil {
			restricted.Close()
			return 0, fmt.Errorf("apply standard token information %d: %w", class, err)
		}
	}
	return checkedStandardToken(restricted)
}

const (
	tokenElevationTypeDefault = 1
	tokenElevationTypeFull    = 2
)

func restrictToken(self windows.Token, flags uint32, disable []windows.SIDAndAttributes, drop []windows.LUIDAndAttributes) (windows.Token, error) {
	var restricted windows.Token
	ok, _, callErr := procCreateRestrictedToken.Call(uintptr(self), uintptr(flags),
		uintptr(len(disable)), uintptr(unsafe.Pointer(unsafe.SliceData(disable))),
		uintptr(len(drop)), uintptr(unsafe.Pointer(unsafe.SliceData(drop))),
		0, 0, uintptr(unsafe.Pointer(&restricted)))
	if ok == 0 {
		return 0, fmt.Errorf("restrict the process token: %w", callErr)
	}
	return restricted, nil
}

// An SSH logon can be a full administrator without a linked desktop token.
// Ask Windows for a limited user account token of this very logon. Otherwise
// a remote-first start could strand the desktop behind a high-integrity core.
func limitedLogonToken(self windows.Token) (windows.Token, error) {
	user, err := self.GetTokenUser()
	if err != nil {
		return 0, err
	}
	if user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		return 0, ErrNoStandardToken
	}
	admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return 0, err
	}
	medium, err := windows.CreateWellKnownSid(windows.WinMediumLabelSid)
	if err != nil {
		return 0, err
	}
	const disableMaxPrivilege, luaToken = 0x1, 0x4
	restricted, err := restrictToken(self, disableMaxPrivilege|luaToken, []windows.SIDAndAttributes{{Sid: admin}}, nil)
	if err != nil {
		return 0, err
	}
	label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
	err = windows.SetTokenInformation(restricted, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size())
	if err == nil {
		owner := user.User.Sid
		err = windows.SetTokenInformation(restricted, windows.TokenOwner, (*byte)(unsafe.Pointer(&owner)), uint32(unsafe.Sizeof(owner)))
	}
	if err == nil {
		err = setAccountDefaultDACL(restricted, user.User.Sid)
	}
	if err != nil {
		restricted.Close()
		return 0, err
	}
	return checkedStandardToken(restricted)
}

// setAccountDefaultDACL gives the token the default DACL of a standard
// account token: full access for the account and for SYSTEM. The default DACL
// of an administrator logon grants the Administrators group, which the
// restricted token holds only as deny-only. Without this change the process
// could not open the objects that it creates, such as the second end of an
// anonymous pipe.
func setAccountDefaultDACL(token windows.Token, account *windows.SID) error {
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	grant := func(sid *windows.SID) windows.EXPLICIT_ACCESS {
		return windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_USER,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		}
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{grant(account), grant(system)}, nil)
	if err != nil {
		return err
	}
	info := struct{ DefaultDacl *windows.ACL }{acl}
	return windows.SetTokenInformation(token, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
}

func checkedStandardToken(restricted windows.Token) (windows.Token, error) {
	if value, err := tokenUint32(restricted, windows.TokenElevation); err != nil || value != 0 {
		restricted.Close()
		return 0, errors.New("the restricted token still has administrator rights")
	}
	return restricted, nil
}

// denyOnlyGroups lists the groups that are enabled in self but deny-only in
// the linked standard token, such as the local Administrators group.
func denyOnlyGroups(self, linked windows.Token) ([]windows.SIDAndAttributes, error) {
	standard, err := linked.GetTokenGroups()
	if err != nil {
		return nil, err
	}
	denyOnly := make(map[string]bool)
	for _, group := range standard.AllGroups() {
		if group.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY != 0 {
			denyOnly[group.Sid.String()] = true
		}
	}
	own, err := self.GetTokenGroups()
	if err != nil {
		return nil, err
	}
	var disable []windows.SIDAndAttributes
	for _, group := range own.AllGroups() {
		if group.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY == 0 && denyOnly[group.Sid.String()] {
			disable = append(disable, windows.SIDAndAttributes{Sid: group.Sid})
		}
	}
	return disable, nil
}

// extraPrivileges lists the privileges of self that the linked standard token
// does not have.
func extraPrivileges(self, linked windows.Token) ([]windows.LUIDAndAttributes, error) {
	standard, err := tokenInformation(linked, windows.TokenPrivileges)
	if err != nil {
		return nil, err
	}
	keep := make(map[windows.LUID]bool)
	for _, privilege := range (*windows.Tokenprivileges)(unsafe.Pointer(&standard[0])).AllPrivileges() {
		keep[privilege.Luid] = true
	}
	own, err := tokenInformation(self, windows.TokenPrivileges)
	if err != nil {
		return nil, err
	}
	var drop []windows.LUIDAndAttributes
	for _, privilege := range (*windows.Tokenprivileges)(unsafe.Pointer(&own[0])).AllPrivileges() {
		if !keep[privilege.Luid] {
			drop = append(drop, windows.LUIDAndAttributes{Luid: privilege.Luid})
		}
	}
	return drop, nil
}

func tokenInformation(token windows.Token, class uint32) ([]byte, error) {
	var size uint32
	_ = windows.GetTokenInformation(token, class, nil, 0, &size)
	if size == 0 {
		return nil, fmt.Errorf("token information %d is empty", class)
	}
	// Token data can grow between the two calls; retry once with the new size.
	for range 2 {
		buf := make([]byte, size)
		err := windows.GetTokenInformation(token, class, &buf[0], size, &size)
		if err == nil {
			return buf[:size], nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("token information %d keeps changing size", class)
}

func tokenUint32(token windows.Token, class uint32) (uint32, error) {
	var value, size uint32
	if err := windows.GetTokenInformation(token, class, (*byte)(unsafe.Pointer(&value)), 4, &size); err != nil {
		return 0, err
	}
	if size != 4 {
		return 0, fmt.Errorf("token information %d has %d bytes", class, size)
	}
	return value, nil
}
