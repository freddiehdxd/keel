package admin

// addUsers adds the users section. It is filled in by users.go.
func (a *Admin) addUsers() { a.Add(a.users()) }
