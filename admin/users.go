package admin

import "github.com/freddiehdxd/keel/ui"

// users is the accounts section.
func (a *Admin) users() Resource {
	t := Table{
		From: "keel.users u",
		ID:   "u.id",
		Columns: map[string]string{
			"email": "u.email", "role": "u.role",
			"state":   "case when u.suspended_at is null then 'active' else 'suspended' end",
			"created": TimeExpr("u.created_at"), "seen": TimeExpr("u.last_login_at"),
			"login": "case when u.password_hash is not null and u.google_sub is not null then 'password and Google' when u.google_sub is not null then 'Google' else 'password' end",
		},
		Search:  []string{"u.email"},
		Filters: map[string]string{"role": "u.role"},
		Conditions: map[string]map[string]string{"state": {
			"active": "u.suspended_at is null", "suspended": "u.suspended_at is not null",
		}},
		Sorts: map[string]string{"created": "u.created_at", "seen": "u.last_login_at", "email": "u.email_normalized"},
	}
	columns := []Column{
		{Key: "email", Label: "Email", Sort: true},
		{Key: "role", Label: "Role", Kind: CellBadge, Badges: map[string]ui.BadgeKind{"admin": ui.BadgeNotice}},
		{Key: "state", Label: "State", Kind: CellBadge, Badges: map[string]ui.BadgeKind{"active": ui.BadgeSuccess, "suspended": ui.BadgeDanger}},
		{Key: "login", Label: "Logs in with"},
		{Key: "created", Label: "Joined", Kind: CellTime, Sort: true},
		{Key: "seen", Label: "Last login", Kind: CellTime, Sort: true},
	}
	return Resource{
		Slug: "users", Title: "Users", Group: GroupPeople,
		Intro:      "Everyone with an account.",
		Searchable: true,
		Columns:    columns,
		Filters: []Filter{
			{Key: "role", Label: "Role", Options: []ui.Option{{Value: "user", Label: "Member"}, {Value: "admin", Label: "Admin"}}},
			{Key: "state", Label: "State", Options: []ui.Option{{Value: "active", Label: "Active"}, {Value: "suspended", Label: "Suspended"}}},
		},
		DefaultSort: ui.Sort{Key: "created", Desc: true},
		List:        SQL(a.c.Pool, t),
		Get:         SQLRecord(a.c.Pool, t, "email", columns[1:]...),
		Empty:       "Nobody has signed up yet.",
	}
}
