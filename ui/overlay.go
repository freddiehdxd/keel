package ui

import "github.com/a-h/templ"

// ModalProps describes a modal dialog. The component's children are its
// body.
type ModalProps struct {
	// ID is the dialog's id. A control opens it with OpenModal(ID).
	// Required, and unique on the page.
	ID string
	// Title is the heading, which also names the dialog for screen readers.
	Title string
	// Wide gives the dialog more room, for a form with several fields.
	Wide bool
	// AutoOpen opens the dialog as soon as it is in the page. Use it for a
	// modal whose content htmx loads from the server.
	AutoOpen bool
	// Remove takes the dialog out of the page when it closes. Use it with
	// AutoOpen, so that loading the modal again starts clean.
	Remove bool
	// Footer is the row of actions under the body; nil leaves it out.
	Footer templ.Component
}

// class returns the dialog's classes.
func (p ModalProps) class() string {
	c := "keel-dialog m-auto max-h-[calc(100dvh-2rem)] w-[calc(100%-2rem)] overflow-y-auto rounded-card border border-line bg-surface-raised p-0 text-ink shadow-pop "
	if p.Wide {
		return c + "max-w-2xl"
	}
	return c + "max-w-md"
}

// OpenModal returns the attribute that makes a control open the modal with
// this id. Spread it on a button: <button type="button" { ui.OpenModal("invite")... }>.
func OpenModal(id string) templ.Attributes {
	return templ.Attributes{"data-keel-open": id}
}

// CloseModal returns the attribute that makes a control inside a modal close
// it.
func CloseModal() templ.Attributes {
	return templ.Attributes{"data-keel-close": true}
}

// Confirm returns the attribute that makes a plain form ask question before
// it is sent, in Keel's confirm dialog. Spread it on the <form>. For an htmx
// request, write hx-confirm="…" on the element instead; the same dialog
// answers both.
//
// Without scripts the form is sent without asking. Anything that must never
// happen by one stray click needs a server-side step as well, the way
// account deletion asks for the word DELETE.
func Confirm(question string) templ.Attributes {
	return templ.Attributes{"data-keel-confirm": question}
}

// ConfirmDanger is Confirm for a form that destroys something. The dialog's
// button is red and says accept, which names the action ("Delete project")
// in place of "Continue".
func ConfirmDanger(question, accept string) templ.Attributes {
	return templ.Attributes{
		"data-keel-confirm":        question,
		"data-keel-confirm-accept": accept,
		"data-keel-confirm-danger": true,
	}
}

// HXConfirmDanger is ConfirmDanger for an htmx request: it returns
// hx-confirm with the question, and the red, named button. Put it among the
// element's other attributes.
func HXConfirmDanger(question, accept string) templ.Attributes {
	return templ.Attributes{
		"hx-confirm":               question,
		"data-keel-confirm-accept": accept,
		"data-keel-confirm-danger": true,
	}
}

// MenuProps describes a dropdown menu. The component's children are its
// items: MenuLink, MenuButton and MenuSeparator.
type MenuProps struct {
	// ID is the id of the list. Required, and unique on the page.
	ID string
	// Label is the text on the button, or, with Trigger, the button's name
	// for screen readers.
	Label string
	// Trigger replaces the button's text, for example with an icon.
	Trigger templ.Component
	// AlignEnd lines the list up with the button's right edge. Use it for a
	// menu at the right of the page.
	AlignEnd bool
}

// rootAttrs returns the attributes of the menu element.
func (p MenuProps) rootAttrs() templ.Attributes {
	if p.AlignEnd {
		return templ.Attributes{"data-align": "end"}
	}
	return nil
}

// buttonAttrs returns the extra attributes of the menu's button.
func (p MenuProps) buttonAttrs() templ.Attributes {
	if p.Trigger != nil {
		return templ.Attributes{"aria-label": p.Label}
	}
	return nil
}

const (
	iconButtonClass = "inline-flex cursor-pointer items-center justify-center rounded-control min-h-11 min-w-11 p-2 text-ink-muted transition-colors hover:bg-surface-sunken hover:text-ink " +
		"focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus"
	menuItemClass = "flex w-full cursor-pointer items-center gap-2 rounded-sm min-h-11 px-3 py-2 text-left text-sm text-ink transition-colors hover:bg-surface-sunken " +
		"focus-visible:bg-surface-sunken focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-focus"
)
