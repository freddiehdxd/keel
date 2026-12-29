package site

import (
	"context"
	"strings"

	"github.com/a-h/templ"
	"github.com/freddiehdxd/keel/apiweb"
	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/i18n"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/ui"
)

type workspaceLink struct {
	Label, URL, Icon string
	Current          bool
}

type workspaceView struct {
	Joined                                    string
	Tools, Settings                           []workspaceLink
	Page, Group, Email, Role, Initial, Avatar string
	Account, Admin                            bool
}

// Only private pages get the workspace navigation. Public pages retain their
// normal URLs and layout even when a visitor has a session.
func (a *App) workspace(ctx context.Context, path string, u *auth.User) *workspaceView {
	if u == nil {
		return nil
	}
	w := &workspaceView{
		Joined: i18n.ShortDate(ctx, u.CreatedAt),
		Email:  u.Email, Initial: initial(u.Email),
		Admin: u.Role == auth.RoleAdmin, Role: ui.T(ctx, "site.member"),
	}
	if w.Admin {
		w.Role = ui.T(ctx, "site.nav.admin")
	}
	if strings.HasPrefix(path, "/account/") && path != apiweb.DefaultPath {
		path = "/account"
	}
	link := func(key, url, icon string) workspaceLink {
		return workspaceLink{Label: ui.T(ctx, "site.nav."+key), URL: i18n.Path(ctx, url), Icon: icon, Current: path == url}
	}
	w.Tools = []workspaceLink{link("overview", "/members", "grid"), link("projects", "/projects", "layers"), link("activity", "/activity", "pulse"), link("files", "/files", "folder"), link("videos", "/videos", "video")}
	w.Settings = []workspaceLink{link("account", "/account", "user"), link("billing", "/billing", "card"), link("tokens", apiweb.DefaultPath, "code")}
	for _, l := range w.Tools {
		if l.Current {
			w.Group, w.Page = ui.T(ctx, "site.workspace"), l.Label
		}
	}
	for _, l := range w.Settings {
		if l.Current {
			w.Group, w.Page = ui.T(ctx, "site.settings"), l.Label
		}
	}
	if w.Page == "" {
		return nil
	}
	w.Account = path == "/account"
	if w.Account {
		if avatars, err := a.Files.FilesOf(ctx, u.ID, KindAvatar, 1, 0); err == nil && len(avatars) > 0 {
			w.Avatar, _ = a.Files.URL(&avatars[0], storage.URLOptions{Variant: "large"})
		}
	}
	return w
}

func initial(email string) string {
	for _, first := range email {
		return strings.ToUpper(string(first))
	}
	return "?"
}

// Admin sections share the member sidebar's renderer and icon set.
func adminNavIcon(slug string) templ.Component {
	switch slug {
	case "":
		return glyph("grid")
	case "users":
		return glyph("user")
	case "security-events":
		return glyph("shield")
	case "uploads":
		return glyph("folder")
	case "videos":
		return glyph("video")
	case "payments":
		return glyph("card")
	case "subscriptions":
		return glyph("repeat")
	case "jobs":
		return glyph("code")
	case "email":
		return glyph("mail")
	case "audit":
		return glyph("log")
	case "settings":
		return glyph("sliders")
	default:
		return glyph("panel")
	}
}

// Single-stroke paths, drawn on a 24 px grid.
var glyphs = map[string]string{
	"layers":   "M2 7l10-5 10 5-10 5zM2 12l10 5 10-5M2 17l10 5 10-5",
	"pulse":    "M2 12h5l3-9 4 18 3-9h5",
	"plus":     "M5 12h14M12 5v14",
	"down":     "M6 9l6 6 6-6",
	"download": "M12 3v12m-5-5 5 5 5-5M3 15v4q0 2 2 2h14q2 0 2-2v-4",
	"spark":    "M12 2q0 10 10 10-10 0-10 10 0-10-10-10 10 0 10-10z",
	"repeat":   "M17 2l4 4-4 4M3 11v-1a4 4 0 0 1 4-4h14M7 22l-4-4 4-4m14-1v1a4 4 0 0 1-4 4H3",
	"mail":     "M4 5h16q2 0 2 2v10q0 2-2 2H4q-2 0-2-2V7q0-2 2-2zM2 7l10 7L22 7",
	"log":      "M7 3h10q2 0 2 2v14q0 2-2 2H7q-2 0-2-2V5q0-2 2-2zM9 8h6m-6 4h6m-6 4h4",
	"sliders":  "M4 6h3m4 0h9M4 12h9m4 0h3M4 18h3m4 0h9M11 6a2 2 0 1 1-4 0 2 2 0 0 1 4 0M17 12a2 2 0 1 1-4 0 2 2 0 0 1 4 0M11 18a2 2 0 1 1-4 0 2 2 0 0 1 4 0",
	"grid":     "M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z",
	"folder":   "M2 7V6q0-2 2-2h6l2 3h8q2 0 2 2v9q0 2-2 2H4q-2 0-2-2V7zm0 3h20",
	"video":    "M4 5h10q2 0 2 2v10q0 2-2 2H4q-2 0-2-2V7q0-2 2-2zM16 10l6-4v12l-6-4",
	"user":     "M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0M4 21v-1a8 6 0 0 1 16 0v1",
	"card":     "M4 5h16q2 0 2 2v10q0 2-2 2H4q-2 0-2-2V7q0-2 2-2zM2 10h20M6 15h4",
	"code":     "M7 7l-5 5 5 5M17 7l5 5-5 5M14 4l-4 16",
	"shield":   "M12 2l8 3v6c0 5-3 8-8 11-5-3-8-6-8-11V5zM9 12l2 2 4-5",
	"arrow":    "M4 12h16m-7-7 7 7-7 7",
	"globe":    "M22 12a10 10 0 1 1-20 0 10 10 0 0 1 20 0M2 12h20M12 2q-9 10 0 20 9-10 0-20z",
	"panel":    "M4 4h16q2 0 2 2v12q0 2-2 2H4q-2 0-2-2V6q0-2 2-2zM9 4v16",
	"calendar": "M5 5h14q2 0 2 2v12q0 2-2 2H5q-2 0-2-2V7q0-2 2-2M3 10h18M8 3v4m8-4v4",
}
