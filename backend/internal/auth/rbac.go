package auth

import (
	"sort"
	"strings"
)

// Role is an account role. Roles are ordered: each one includes the ones
// before it.
type Role string

const (
	RoleContributor   Role = "contributor"
	RoleAnalyst       Role = "analyst"
	RoleOperator      Role = "operator"
	RoleAdministrator Role = "administrator"
	RoleSuperAdmin    Role = "super_administrator"
)

// Roles in ascending order.
var Roles = []Role{RoleContributor, RoleAnalyst, RoleOperator, RoleAdministrator, RoleSuperAdmin}

// Rank returns the position of a role, -1 for an unknown one.
func (r Role) Rank() int {
	for i, x := range Roles {
		if x == r {
			return i
		}
	}
	return -1
}

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return r.Rank() >= 0 }

// AtLeast reports whether r includes min.
func (r Role) AtLeast(min Role) bool { return r.Rank() >= 0 && r.Rank() >= min.Rank() }

// RequiresMFA reports whether the role must have a second factor before it
// may use the admin API.
func (r Role) RequiresMFA() bool { return r.AtLeast(RoleAdministrator) }

// Permissions. Reading the admin API needs analyst, the write permissions are
// granted from the role named in permissionMinRole.
const (
	// Contributor area of the public API (own nodes, keys, notifications).
	PermMeRead  = "me.read"
	PermMeWrite = "me.write"

	// Admin API, read (analyst and above).
	PermNodesRead         = "nodes.read"
	PermTargetsRead       = "targets.read"
	PermPlansRead         = "plans.read"
	PermMeasurementsRead  = "measurements.read"
	PermIncidentsRead     = "incidents.read"
	PermRoutingRead       = "routing.read"
	PermCoverageRead      = "coverage.read"
	PermSystemRead        = "system.read" // overview, health, pipeline, queues, storage, logs, scheduler state
	PermCommunityRead     = "community.read"
	PermUsersRead         = "users.read"
	PermAuditRead         = "audit.read"
	PermSettingsRead      = "settings.read"
	PermReleasesRead      = "releases.read"
	PermNotificationsRead = "notifications.read"
	PermAPIKeysRead       = "apikeys.read"
	PermEnrollmentRead    = "enrollment.read"
	// Own saved views. Granted to analysts although they cannot change
	// anything else: a saved filter is a personal preference, not platform state.
	PermViewsWrite = "views.write"

	// Admin API, write (operator and above).
	PermNodesWrite     = "nodes.write"
	PermGroupsWrite    = "groups.write"
	PermTargetsWrite   = "targets.write"
	PermTargetsReview  = "targets.review"
	PermBlocklistWrite = "blocklist.write"
	PermPlansWrite     = "plans.write"
	PermSchedulerRun   = "scheduler.run"
	// Triggering the emergency stop must be possible for whoever is on shift.
	// Lifting it again is PermSchedulerReset.
	PermSchedulerEmergencyStop = "scheduler.emergency_stop"
	PermJobsWrite              = "jobs.write"
	PermCampaignsWrite         = "campaigns.write"
	PermIncidentsWrite         = "incidents.write"
	PermRoutingWrite           = "routing.write"
	PermDiscoverySync          = "discovery.sync"
	PermReportsWrite           = "reports.write"
	// Contributor moderation and awards (internal/community).
	PermCommunityWrite = "community.write"

	// Admin API, administration (administrator and above).
	PermUsersWrite         = "users.write"
	PermSettingsWrite      = "settings.write"
	PermPoliciesWrite      = "policies.write"
	PermReleasesWrite      = "releases.write"
	PermEnrollmentWrite    = "enrollment.write"
	PermAPIKeysWrite       = "apikeys.write"
	PermNotificationsWrite = "notifications.write"
	PermStorageWrite       = "storage.write"

	// Super administrator only.
	PermRolesWrite     = "roles.write" // grant or change administrator roles
	PermSchedulerReset = "scheduler.emergency_reset"
	PermKeysRotate     = "keys.rotate"
	// Update the server stack through the host updater: pulls new images
	// and restarts every service of the installation.
	PermSystemUpdate = "system.update"
)

// permissionMinRole is the RBAC matrix: the lowest role that holds a
// permission. Everything above inherits it.
var permissionMinRole = map[string]Role{
	PermMeRead: RoleContributor, PermMeWrite: RoleContributor,

	PermNodesRead: RoleAnalyst, PermTargetsRead: RoleAnalyst, PermPlansRead: RoleAnalyst,
	PermMeasurementsRead: RoleAnalyst, PermIncidentsRead: RoleAnalyst, PermRoutingRead: RoleAnalyst,
	PermCoverageRead: RoleAnalyst, PermSystemRead: RoleAnalyst, PermCommunityRead: RoleAnalyst,
	PermUsersRead: RoleAnalyst, PermAuditRead: RoleAnalyst, PermSettingsRead: RoleAnalyst,
	PermReleasesRead: RoleAnalyst, PermNotificationsRead: RoleAnalyst, PermAPIKeysRead: RoleAnalyst,
	PermEnrollmentRead: RoleAnalyst, PermViewsWrite: RoleAnalyst,

	PermNodesWrite: RoleOperator, PermGroupsWrite: RoleOperator, PermTargetsWrite: RoleOperator,
	PermTargetsReview: RoleOperator, PermBlocklistWrite: RoleOperator, PermPlansWrite: RoleOperator,
	PermSchedulerRun: RoleOperator, PermSchedulerEmergencyStop: RoleOperator, PermJobsWrite: RoleOperator,
	PermCampaignsWrite: RoleOperator, PermIncidentsWrite: RoleOperator, PermRoutingWrite: RoleOperator,
	PermDiscoverySync: RoleOperator, PermReportsWrite: RoleOperator, PermCommunityWrite: RoleOperator,

	PermUsersWrite: RoleAdministrator, PermSettingsWrite: RoleAdministrator, PermPoliciesWrite: RoleAdministrator,
	PermReleasesWrite: RoleAdministrator, PermEnrollmentWrite: RoleAdministrator, PermAPIKeysWrite: RoleAdministrator,
	PermNotificationsWrite: RoleAdministrator, PermStorageWrite: RoleAdministrator,

	PermRolesWrite: RoleSuperAdmin, PermSchedulerReset: RoleSuperAdmin, PermKeysRotate: RoleSuperAdmin,
	PermSystemUpdate: RoleSuperAdmin,
}

// MinRole returns the lowest role holding a permission. ok is false for an
// unknown permission, which nobody holds.
func MinRole(permission string) (Role, bool) {
	r, ok := permissionMinRole[permission]
	return r, ok
}

// Can reports whether the role holds the permission.
func (r Role) Can(permission string) bool {
	min, ok := permissionMinRole[permission]
	return ok && r.AtLeast(min)
}

// IsReadPermission reports whether a permission only reads: its name ends
// in ".read". views.write is not one, although analysts hold it.
func IsReadPermission(permission string) bool {
	_, known := permissionMinRole[permission]
	return known && strings.HasSuffix(permission, ".read")
}

// PermissionsOf lists the permissions of a role, sorted.
func PermissionsOf(r Role) []string {
	var out []string
	for p, min := range permissionMinRole {
		if r.AtLeast(min) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// AllPermissions lists every known permission, sorted.
func AllPermissions() []string { return PermissionsOf(RoleSuperAdmin) }

// CanManageUser reports whether an actor may edit, disable or delete an
// account with the given role: administrators manage accounts below
// administrator, super administrators manage everyone.
func CanManageUser(actor, target Role) bool {
	if actor == RoleSuperAdmin {
		return true
	}
	return actor == RoleAdministrator && target.Rank() >= 0 && target.Rank() < RoleAdministrator.Rank()
}

// CanAssignRole reports whether an actor may give an account the role.
func CanAssignRole(actor, role Role) bool { return role.Valid() && CanManageUser(actor, role) }
