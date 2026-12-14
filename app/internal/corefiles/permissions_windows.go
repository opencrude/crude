package corefiles

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"

	"crude/internal/elevation"
)

// ValidatePath checks the expected file type and native owner protection.
func ValidatePath(path string, directory bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if (directory && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0)) || (!directory && !info.Mode().IsRegular()) {
		return errors.New("invalid core owner path type")
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return validateDescriptor(path, sd)
}

// validateDescriptor accepts an item that only this account, SYSTEM and the
// local Administrators group own or can open. An item that Crude created
// while the user ran it as administrator has the Administrators group as its
// owner; it stays this account's private item.
func validateDescriptor(path string, sd *windows.SECURITY_DESCRIPTOR) error {
	owner, _, err := sd.Owner()
	if err != nil || !elevation.TrustedOwner(owner) {
		return &os.PathError{Op: "another Windows account owns this item", Path: path, Err: os.ErrPermission}
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return &os.PathError{Op: "Windows permissions do not protect this item", Path: path, Err: os.ErrPermission}
	}
	for i := uint16(0); i < dacl.AceCount; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, uint32(i), &ace); err != nil {
			return err
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("unsupported core owner access-control entry")
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		// OWNER RIGHTS (S-1-3-4) refers to the owner checked above.
		if ace.Mask != 0 && !sid.IsWellKnown(windows.WinCreatorOwnerRightsSid) && !elevation.TrustedOwner(sid) {
			return &os.PathError{Op: "another Windows account has access to this item", Path: path, Err: os.ErrPermission}
		}
	}
	return nil
}

// SecurePath ensures a new core artifact is private to the current user.
func SecurePath(path string, directory bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return errors.New("invalid core owner path type")
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	// Ownership is part of this path's privacy contract. A token whose default
	// owner is another identity (an elevated or network logon) creates files and
	// directories owned by that identity even though their DACL is private, so
	// securing a path claims it for the current user instead of leaving the
	// creator's default owner in place.
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return errors.New("core owner path requires an explicit owner")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return errors.New("core owner path requires a private DACL")
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, dacl, nil); err != nil {
		return &os.PathError{Op: "protect", Path: path, Err: err}
	}
	return ValidatePath(path, directory)
}
