package ui

// IconName names one of Keel's icons.
type IconName string

// Keel's icons. They are drawn by hand as single SVG paths on a 24 by 24
// grid, so there is no icon library to depend on. A site that needs another
// icon writes its own <svg> in templ.
const (
	IconCheck        IconName = "check"
	IconClose        IconName = "close"
	IconChevronDown  IconName = "chevron-down"
	IconChevronLeft  IconName = "chevron-left"
	IconChevronRight IconName = "chevron-right"
	IconMenu         IconName = "menu"
	IconAlert        IconName = "alert"
	IconInfo         IconName = "info"
	IconError        IconName = "error"
	IconSuccess      IconName = "success"
	IconExternal     IconName = "external"
	IconSort         IconName = "sort"
	IconSortUp       IconName = "sort-up"
	IconSortDown     IconName = "sort-down"
	IconSearch       IconName = "search"
	IconUser         IconName = "user"
	IconSun          IconName = "sun"
	IconMoon         IconName = "moon"
	IconMonitor      IconName = "monitor"
	IconInbox        IconName = "inbox"
	IconUpload       IconName = "upload"
	IconFile         IconName = "file"
	IconPause        IconName = "pause"
	IconPlay         IconName = "play"
	IconRetry        IconName = "retry"
	IconTrash        IconName = "trash"
)

// iconPaths holds each icon's path data.
var iconPaths = map[IconName]string{
	IconCheck:        "M5 13l4 4L19 7",
	IconClose:        "M6 6l12 12M18 6L6 18",
	IconChevronDown:  "M6 9l6 6 6-6",
	IconChevronLeft:  "M15 6l-6 6 6 6",
	IconChevronRight: "M9 6l6 6-6 6",
	IconMenu:         "M4 7h16M4 12h16M4 17h16",
	IconAlert:        "M12 4l9 16H3L12 4zM12 10v4M12 17.5v.5",
	IconInfo:         "M12 3a9 9 0 100 18 9 9 0 000-18zM12 11v6M12 7.5v.5",
	IconError:        "M12 3a9 9 0 100 18 9 9 0 000-18zM9 9l6 6M15 9l-6 6",
	IconSuccess:      "M12 3a9 9 0 100 18 9 9 0 000-18zM8.5 12.5l2.5 2.5 4.5-5",
	IconExternal:     "M14 5h5v5M19 5l-8 8M11 7H6a1 1 0 00-1 1v10a1 1 0 001 1h10a1 1 0 001-1v-5",
	IconSort:         "M8 9l4-4 4 4M8 15l4 4 4-4",
	IconSortUp:       "M12 19V5M6 11l6-6 6 6",
	IconSortDown:     "M12 5v14M6 13l6 6 6-6",
	IconSearch:       "M11 4a7 7 0 100 14 7 7 0 000-14zM20 20l-3.5-3.5",
	IconUser:         "M12 12a4 4 0 100-8 4 4 0 000 8zM4 20a8 8 0 0116 0",
	IconSun:          "M12 8a4 4 0 100 8 4 4 0 000-8zM12 2v2M12 20v2M2 12h2M20 12h2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4",
	IconMoon:         "M20 14.5A8 8 0 019.5 4a8 8 0 1010.5 10.5z",
	IconMonitor:      "M4 5h16a1 1 0 011 1v10a1 1 0 01-1 1H4a1 1 0 01-1-1V6a1 1 0 011-1zM8 21h8M12 17v4",
	IconInbox:        "M4 13l2.5-7h11L20 13v5a1 1 0 01-1 1H5a1 1 0 01-1-1v-5zM4 13h4.5l1 2h5l1-2H20",
	IconUpload:       "M12 16V4M7 9l5-5 5 5M5 20h14",
	IconFile:         "M7 3h7l5 5v12a1 1 0 01-1 1H7a1 1 0 01-1-1V4a1 1 0 011-1zM14 3v5h5",
	IconPause:        "M9 5v14M15 5v14",
	IconPlay:         "M8 5l11 7-11 7V5z",
	IconRetry:        "M4 12a8 8 0 102.5-5.8M4 4v5h5",
	IconTrash:        "M5 7h14M10 7V4h4v3M7 7l1 13h8l1-13",
}
