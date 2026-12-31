package security

// Role represents a Sideband PBX access role modeled on 3CX v20 system & department roles.
type Role string

const (
	RoleSystemOwner   Role = "system_owner"
	RoleSystemAdmin   Role = "system_admin"
	RoleLocationAdmin Role = "location_admin"
	RoleSupervisor    Role = "supervisor"
	RoleReceptionist  Role = "receptionist"
	RoleUser          Role = "user"
)

// Permission represents a granular capability in the unified PBX interface.
type Permission string

const (
	PermSoftphone      Permission = "softphone"
	PermViewPresence   Permission = "view_presence"
	PermCallOps        Permission = "call_ops"       // park, pickup, transfer
	PermWhisperBarge   Permission = "whisper_barge"  // *55 / *56
	PermViewReports    Permission = "view_reports"   // CDRs, stats, recordings
	PermManageRouting  Permission = "manage_routing" // ring groups, IVRs, queues, conf rooms
	PermManageUsers    Permission = "manage_users"   // extensions, locations, phonebook, provisioning
	PermManageTrunks   Permission = "manage_trunks"  // trunks, inbound/outbound/country/CID routes
	PermManageSecurity Permission = "manage_security"
	PermManageSettings Permission = "manage_settings" // sideband.toml, backups, retention
)

var rolePermissions = map[Role]map[Permission]bool{
	RoleUser: {
		PermSoftphone:    true,
		PermViewPresence: true,
	},
	RoleReceptionist: {
		PermSoftphone:    true,
		PermViewPresence: true,
		PermCallOps:      true,
	},
	RoleSupervisor: {
		PermSoftphone:    true,
		PermViewPresence: true,
		PermCallOps:      true,
		PermWhisperBarge: true,
		PermViewReports:  true,
	},
	RoleLocationAdmin: {
		PermSoftphone:     true,
		PermViewPresence:  true,
		PermCallOps:       true,
		PermWhisperBarge:  true,
		PermViewReports:   true,
		PermManageRouting: true,
		PermManageUsers:   true,
	},
	RoleSystemAdmin: {
		PermSoftphone:      true,
		PermViewPresence:   true,
		PermCallOps:        true,
		PermWhisperBarge:   true,
		PermViewReports:    true,
		PermManageRouting:  true,
		PermManageUsers:    true,
		PermManageTrunks:   true,
		PermManageSecurity: true,
	},
	RoleSystemOwner: {
		PermSoftphone:      true,
		PermViewPresence:   true,
		PermCallOps:        true,
		PermWhisperBarge:   true,
		PermViewReports:    true,
		PermManageRouting:  true,
		PermManageUsers:    true,
		PermManageTrunks:   true,
		PermManageSecurity: true,
		PermManageSettings: true,
	},
}

// AllRoles returns all valid role identifiers in descending privilege order.
func AllRoles() []Role {
	return []Role{
		RoleSystemOwner,
		RoleSystemAdmin,
		RoleLocationAdmin,
		RoleSupervisor,
		RoleReceptionist,
		RoleUser,
	}
}

// HasPermission returns true if role grants perm.
func HasPermission(role Role, perm Permission) bool {
	if role == "" {
		role = RoleUser
	}
	perms, ok := rolePermissions[role]
	if !ok {
		return false
	}
	return perms[perm]
}

// RoleRank returns a numeric privilege rank for role (higher is more privileged, 0 for unknown).
func RoleRank(role Role) int {
	if role == "" {
		role = RoleUser
	}
	switch role {
	case RoleUser:
		return 1
	case RoleReceptionist:
		return 2
	case RoleSupervisor:
		return 3
	case RoleLocationAdmin:
		return 4
	case RoleSystemAdmin:
		return 5
	case RoleSystemOwner:
		return 6
	default:
		return 0
	}
}

// CanManageRole returns true if actorRole is permitted to assign or manage targetRole.
func CanManageRole(actorRole, targetRole Role) bool {
	actorRank := RoleRank(actorRole)
	targetRank := RoleRank(targetRole)
	return actorRank > 0 && targetRank > 0 && actorRank >= targetRank
}
