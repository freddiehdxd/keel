package ui

import "github.com/freddiehdxd/keel/web"

// toastKinds are the kinds a toast can have, in the order their templates
// are rendered.
var toastKinds = []web.MessageKind{web.KindNotice, web.KindSuccess, web.KindWarning, web.KindError}

// toastKind returns kind, or notice for a kind that is not one of the four.
func toastKind(kind web.MessageKind) web.MessageKind {
	for _, k := range toastKinds {
		if k == kind {
			return kind
		}
	}
	return web.KindNotice
}

// toastRole returns the ARIA role: an error interrupts, the rest are
// announced when the screen reader is idle.
func toastRole(kind web.MessageKind) string {
	if kind == web.KindError {
		return "alert"
	}
	return "status"
}

// toastIcon returns the icon and its colour for a kind.
func toastIcon(kind web.MessageKind) (IconName, string) {
	switch kind {
	case web.KindSuccess:
		return IconSuccess, "text-success"
	case web.KindWarning:
		return IconAlert, "text-warning"
	case web.KindError:
		return IconError, "text-danger"
	}
	return IconInfo, "text-link"
}

// toastIconName returns the icon for a kind.
func toastIconName(kind web.MessageKind) IconName { n, _ := toastIcon(kind); return n }

// toastIconClass returns the classes of a kind's icon.
func toastIconClass(kind web.MessageKind) string {
	_, c := toastIcon(kind)
	return "mt-px " + c
}
