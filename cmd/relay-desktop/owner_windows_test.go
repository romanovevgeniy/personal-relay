//go:build windows

package main

import (
	"golang.org/x/sys/windows"
	"path/filepath"
	"testing"
	"unsafe"
)

// Compiled in CI cross-checks; must also run on native Windows before release.
func TestOwnerIPCUsesProtectedCurrentUserDACL(t *testing.T) {
	o, e := acquireOwner(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer o.Close()
	path := filepath.Join(o.dir, "request-0123456789abcdef0123456789abcdef")
	if e = privateJSON(path, reopenRequest{Path: filepath.Join(o.dir, "window.html")}); e != nil {
		t.Fatal(e)
	}
	user, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{o.dir, filepath.Join(o.dir, "lock"), path} {
		sd, e := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if e != nil {
			t.Fatal(e)
		}
		control, _, e := sd.Control()
		if e != nil || control&windows.SE_DACL_PROTECTED == 0 {
			t.Fatalf("inherited DACL: %s %v", p, e)
		}
		acl, _, e := sd.DACL()
		if e != nil || acl == nil || acl.AceCount != 1 {
			t.Fatalf("not owner only: %s %v", p, e)
		}
		var ace *windows.ACCESS_ALLOWED_ACE
		if e = windows.GetAce(acl, 0, &ace); e != nil {
			t.Fatal(e)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || !windows.EqualSid(sid, user.User.Sid) {
			t.Fatalf("unexpected trustee: %s", p)
		}
	}
}
