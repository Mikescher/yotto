package views

import "github.com/a-h/templ"

type AdminNavItem struct {
	Key   string
	Label string
	Href  string
	// Milestone that delivers the page; empty once the page exists.
	Milestone string
}

var AdminNav = []AdminNavItem{
	{Key: "overview", Label: "Übersicht", Href: "/admin"},
	{Key: "log", Label: "Änderungslog", Href: "/admin/log", Milestone: "M2"},
	{Key: "playlists", Label: "Playlists", Href: "/admin/playlists", Milestone: "M1"},
	{Key: "jobs", Label: "Jobs", Href: "/admin/jobs", Milestone: "M2"},
	{Key: "cache", Label: "Cache", Href: "/admin/cache", Milestone: "M2"},
	{Key: "ytdlp", Label: "yt-dlp", Href: "/admin/ytdlp", Milestone: "M6"},
	{Key: "connections", Label: "Verbindungen", Href: "/admin/connections", Milestone: "M4"},
	{Key: "access", Label: "Zugang", Href: "/admin/access", Milestone: "M8"},
	{Key: "settings", Label: "Einstellungen", Href: "/admin/settings", Milestone: "M2"},
}

func AdminNavByKey(key string) (AdminNavItem, bool) {
	for _, it := range AdminNav {
		if it.Key == key {
			return it, true
		}
	}
	return AdminNavItem{}, false
}

// Page configures the shared layout. Nil components leave their slot empty.
type Page struct {
	Title string
	// Admin is the active admin nav key; non-empty switches to the admin layout with the nav rail.
	Admin string
	// TopMain holds the playlist dropdown and search; on phones it moves to a second top-bar row.
	TopMain templ.Component
	// TopTools holds page-specific icon buttons (view, sort, filter, …).
	TopTools templ.Component
	// Footer is the context on the left side of the footer.
	Footer templ.Component
}

func currentAttr(on bool) templ.Attributes {
	if on {
		return templ.Attributes{"aria-current": "page"}
	}
	return templ.Attributes{}
}
