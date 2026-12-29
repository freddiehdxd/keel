package ui

import (
	"strings"

	"github.com/a-h/templ"
)

// The class strings below use only token-backed utilities (bg-surface,
// text-ink, rounded-control and so on), never a literal colour, so a site's
// theme.css restyles every component.

// ButtonKind is the visual weight of a button.
type ButtonKind string

// Button kinds. A screen has at most one primary button.
const (
	// ButtonPrimary is the main action of a form or screen.
	ButtonPrimary ButtonKind = "primary"
	// ButtonSecondary is an alternative action.
	ButtonSecondary ButtonKind = "secondary"
	// ButtonDanger is an action that destroys something.
	ButtonDanger ButtonKind = "danger"
	// ButtonQuiet is a low-key action, styled like a link with padding.
	ButtonQuiet ButtonKind = "quiet"
)

const buttonBase = "inline-flex cursor-pointer items-center justify-center gap-2 rounded-control min-h-11 px-4 py-2.5 text-sm font-medium " +
	"transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus " +
	"disabled:cursor-not-allowed disabled:opacity-60"

// buttonClass returns the classes for a button.
func buttonClass(kind ButtonKind, full bool) string {
	var look string
	switch kind {
	case ButtonSecondary:
		look = "inset-ring inset-ring-control-line bg-surface-raised text-ink shadow-control hover:bg-surface-sunken"
	case ButtonDanger:
		look = "bg-danger text-danger-ink shadow-control hover:bg-danger-hover"
	case ButtonQuiet:
		look = "text-ink-muted hover:bg-surface-sunken hover:text-ink"
	default:
		look = "bg-accent text-accent-ink shadow-control hover:bg-accent-hover"
	}
	if full {
		look += " w-full"
	}
	return buttonBase + " " + look
}

// ButtonClass returns the CSS classes that make an element look like a
// button of this kind. It is for packages outside ui whose button is not a
// <button> or a link: the label of a file input, for example.
func ButtonClass(kind ButtonKind, full bool) string { return buttonClass(kind, full) }

// class returns the button's classes. A loading button is marked, so the
// stylesheet can lay its spinner over its label.
func (p ButtonProps) class() string {
	if p.Loading {
		return buttonClass(p.Kind, p.Full) + " keel-loading"
	}
	return buttonClass(p.Kind, p.Full)
}

// ButtonProps describes a button.
type ButtonProps struct {
	// Kind is the visual weight. The zero value is ButtonPrimary.
	Kind ButtonKind
	// Type is the button type. The zero value is "submit".
	Type string
	// Full makes the button as wide as its container.
	Full bool
	// Loading adds a spinner that shows while an htmx request started by
	// the button, or by the form around it, is in flight. It sits over the
	// label, so the button keeps its width. Pair it with hx-disable on the
	// form to stop a second click.
	Loading bool
	// Name and Value are sent with the form when the button submits it.
	Name, Value string
	// Attrs are extra attributes, such as htmx attributes.
	Attrs templ.Attributes
}

// attrs returns the button's attributes.
func (p ButtonProps) attrs() templ.Attributes {
	a := templ.Attributes{"type": "submit"}
	if p.Type != "" {
		a["type"] = p.Type
	}
	if p.Name != "" {
		a["name"] = p.Name
		a["value"] = p.Value
	}
	for k, v := range p.Attrs {
		a[k] = v
	}
	return a
}

const inputClass = "block w-full rounded-control border border-control-line bg-surface-raised px-3 py-2.5 text-base text-ink shadow-control " +
	"placeholder:text-ink-faint focus-visible:border-focus focus-visible:outline-2 focus-visible:outline-offset-0 focus-visible:outline-focus " +
	"aria-invalid:border-danger aria-invalid:focus-visible:outline-danger " +
	"disabled:cursor-not-allowed disabled:bg-surface-sunken disabled:text-ink-faint disabled:shadow-none"

// fieldHeight makes a one-line control 48px high, so a finger hits it.
const fieldHeight = " min-h-12"

// FieldProps describes a labelled form field.
type FieldProps struct {
	// Name is the form field name. The input's id is derived from it.
	Name string
	// Label is the visible label. Required.
	Label string
	// Type is the input type. The zero value is "text".
	Type string
	// Value is the current value. It is never rendered for password fields.
	Value string
	// Hint is help text shown below the input.
	Hint string
	// Error is the problem with what was entered; it marks the field
	// invalid.
	Error string
	// Autocomplete is the browser autofill hint, for example "email",
	// "current-password" or "new-password".
	Autocomplete string
	// Required marks the field as required.
	Required bool
	// Disabled shows the field but does not let it be changed. The browser
	// does not send a disabled field with the form.
	Disabled bool
	// Autofocus puts the cursor in the field when the page loads.
	Autofocus bool
	// Attrs are extra attributes for the input.
	Attrs templ.Attributes
}

// id returns the input's id.
func (p FieldProps) id() string { return "f-" + p.Name }

// inputAttrs returns the input's attributes, including the accessibility
// links between the input, its hint and its error.
func (p FieldProps) inputAttrs() templ.Attributes {
	typ := p.Type
	if typ == "" {
		typ = "text"
	}
	a := templ.Attributes{"id": p.id(), "name": p.Name, "type": typ}
	if p.Value != "" && typ != "password" {
		a["value"] = p.Value
	}
	if p.Autocomplete != "" {
		a["autocomplete"] = p.Autocomplete
	}
	if p.Required {
		a["required"] = true
	}
	if p.Disabled {
		a["disabled"] = true
	}
	if p.Autofocus {
		a["autofocus"] = true
	}
	if typ == "email" {
		// Keep phones from capitalising or "correcting" an address.
		a["autocapitalize"] = "none"
		a["spellcheck"] = "false"
		a["inputmode"] = "email"
	}
	var described []string
	if p.Hint != "" {
		described = append(described, p.id()+"-hint")
	}
	if p.Error != "" {
		described = append(described, p.id()+"-error")
		a["aria-invalid"] = "true"
	}
	if len(described) > 0 {
		a["aria-describedby"] = strings.Join(described, " ")
	}
	for k, v := range p.Attrs {
		a[k] = v
	}
	return a
}

// AlertKind is the meaning of an alert.
type AlertKind string

// Alert kinds.
const (
	// AlertNotice is neutral information.
	AlertNotice AlertKind = "notice"
	// AlertSuccess says something worked.
	AlertSuccess AlertKind = "success"
	// AlertWarning says something needs attention.
	AlertWarning AlertKind = "warning"
	// AlertError says something went wrong and how to fix it.
	AlertError AlertKind = "error"
)

// alertClass returns the classes for an alert.
func alertClass(kind AlertKind) string {
	base := "rounded-control border px-4 py-3 text-sm"
	switch kind {
	case AlertSuccess:
		return base + " border-success-line bg-success-surface text-ink"
	case AlertWarning:
		return base + " border-warning-line bg-warning-surface text-ink"
	case AlertError:
		return base + " border-danger-line bg-danger-surface text-ink"
	}
	return base + " border-notice-line bg-notice-surface text-ink"
}

// alertRole returns the ARIA role for an alert: errors interrupt, the rest
// are announced politely.
func alertRole(kind AlertKind) string {
	if kind == AlertError {
		return "alert"
	}
	return "status"
}

const (
	cardClass = "rounded-card border border-line bg-surface-raised p-6 shadow-card sm:p-8"
	linkClass = "font-medium text-link underline decoration-current/40 underline-offset-4 transition-colors hover:decoration-current " +
		"focus-visible:rounded-sm focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus"
)
