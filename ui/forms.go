package ui

import (
	"strconv"
	"strings"

	"github.com/a-h/templ"
)

// fieldID returns the id of the control for a form field name.
func fieldID(name string) string { return "f-" + name }

// describe adds the links from a control to its hint and its error, and
// marks it invalid when there is an error.
func describe(a templ.Attributes, id, hint, problem string) {
	var described []string
	if hint != "" {
		described = append(described, id+"-hint")
	}
	if problem != "" {
		described = append(described, id+"-error")
		a["aria-invalid"] = "true"
	}
	if len(described) > 0 {
		a["aria-describedby"] = strings.Join(described, " ")
	}
}

// TextareaProps describes a labelled multi-line text field.
type TextareaProps struct {
	// Name is the form field name. The control's id is derived from it.
	Name string
	// Label is the visible label. Required.
	Label string
	// Value is the current text.
	Value string
	// Hint is help text shown below the textarea.
	Hint string
	// Error is the problem with what was entered; it marks the field
	// invalid.
	Error string
	// Rows is the visible height in lines. Zero means 4.
	Rows int
	// MaxLength is the most characters the browser lets in. Zero means no
	// limit. The server must still check the length itself.
	MaxLength int
	// Required marks the field as required.
	Required bool
	// Disabled shows the field but does not let it be changed.
	Disabled bool
	// Attrs are extra attributes for the textarea.
	Attrs templ.Attributes
}

// id returns the control's id.
func (p TextareaProps) id() string { return fieldID(p.Name) }

// attrs returns the textarea's attributes.
func (p TextareaProps) attrs() templ.Attributes {
	rows := p.Rows
	if rows <= 0 {
		rows = 4
	}
	a := templ.Attributes{"id": p.id(), "name": p.Name, "rows": strconv.Itoa(rows)}
	if p.MaxLength > 0 {
		a["maxlength"] = strconv.Itoa(p.MaxLength)
	}
	if p.Required {
		a["required"] = true
	}
	if p.Disabled {
		a["disabled"] = true
	}
	describe(a, p.id(), p.Hint, p.Error)
	for k, v := range p.Attrs {
		a[k] = v
	}
	return a
}

// Option is one choice in a Select or a RadioGroup.
type Option struct {
	// Value is what the form sends.
	Value string
	// Label is what the visitor reads.
	Label string
	// Group puts the option under a heading in a Select. Options that
	// follow one another with the same Group share the heading. A
	// RadioGroup ignores it.
	Group string
	// Disabled shows the option but does not let it be chosen.
	Disabled bool
}

// optionGroup is a run of options under one heading; an empty Label means no
// heading.
type optionGroup struct {
	Label   string
	Options []Option
}

// groupOptions splits options into runs that share a Group.
func groupOptions(options []Option) []optionGroup {
	var groups []optionGroup
	for _, o := range options {
		if n := len(groups); n > 0 && groups[n-1].Label == o.Group {
			groups[n-1].Options = append(groups[n-1].Options, o)
			continue
		}
		groups = append(groups, optionGroup{Label: o.Group, Options: []Option{o}})
	}
	return groups
}

// SelectProps describes a labelled drop-down list. It is the browser's own
// select control, styled, so it works on every device and with every
// keyboard.
type SelectProps struct {
	// Name is the form field name. The control's id is derived from it.
	Name string
	// Label is the visible label. Required.
	Label string
	// Value is the Value of the option that is chosen.
	Value string
	// Placeholder is shown, and cannot be chosen, when nothing is chosen
	// yet. Empty leaves it out.
	Placeholder string
	// Options are the choices.
	Options []Option
	// Hint is help text shown below the select.
	Hint string
	// Error is the problem with the choice; it marks the field invalid.
	Error string
	// Required marks the field as required.
	Required bool
	// Disabled shows the list but does not let the choice be changed.
	Disabled bool
	// Attrs are extra attributes for the select.
	Attrs templ.Attributes
}

// id returns the control's id.
func (p SelectProps) id() string { return fieldID(p.Name) }

// attrs returns the select's attributes.
func (p SelectProps) attrs() templ.Attributes {
	a := templ.Attributes{"id": p.id(), "name": p.Name}
	if p.Required {
		a["required"] = true
	}
	if p.Disabled {
		a["disabled"] = true
	}
	describe(a, p.id(), p.Hint, p.Error)
	for k, v := range p.Attrs {
		a[k] = v
	}
	return a
}

// RadioProps describes a group of radio buttons: one choice out of a few
// that are all worth seeing at once.
type RadioProps struct {
	// Name is the form field name.
	Name string
	// Legend names the group. Required.
	Legend string
	// Value is the Value of the option that is chosen.
	Value string
	// Options are the choices.
	Options []Option
	// Hint is help text shown below the radio buttons.
	Hint string
	// Error is the problem with the choice.
	Error string
}

// id returns the id the group's hint and error are derived from.
func (p RadioProps) id() string { return fieldID(p.Name) }

// attrs returns the fieldset's attributes.
func (p RadioProps) attrs() templ.Attributes {
	a := templ.Attributes{}
	describe(a, p.id(), p.Hint, p.Error)
	return a
}

const (
	labelClass     = "text-sm font-medium text-ink"
	hintClass      = "text-sm text-ink-muted"
	problemClass   = "text-sm font-medium text-danger"
	choiceBoxClass = "mt-0.5 size-4 border-control-line accent-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus"
)
