package security

import "testing"

func TestRolePermissions(t *testing.T) {
	if !HasPermission(RoleSystemOwner, PermManageSettings) {
		t.Fatalf("expected system_owner to have manage_settings")
	}
	if HasPermission(RoleSystemAdmin, PermManageSettings) {
		t.Fatalf("expected system_admin NOT to have owner-only manage_settings")
	}
	if !HasPermission(RoleSupervisor, PermWhisperBarge) || HasPermission(RoleSupervisor, PermManageTrunks) {
		t.Fatalf("unexpected supervisor permissions")
	}
	if !HasPermission(RoleReceptionist, PermCallOps) || HasPermission(RoleReceptionist, PermManageUsers) {
		t.Fatalf("unexpected receptionist permissions")
	}
	if !HasPermission(RoleUser, PermSoftphone) || HasPermission(RoleUser, PermCallOps) {
		t.Fatalf("unexpected standard user permissions")
	}
}
