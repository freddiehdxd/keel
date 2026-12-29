package ui

import (
	"regexp"
	"strings"
	"testing"
)

// Hints and errors must follow the control so they never push it down.
func checkMessageOrder(t *testing.T, out, control, id string) {
	t.Helper()
	last := strings.LastIndex(out, control)
	hint := strings.Index(out, `id="`+id+`-hint"`)
	problem := strings.Index(out, `id="`+id+`-error"`)
	if last < 0 || hint <= last || problem <= hint {
		t.Errorf("expected control, hint, then error for %s:\n%s", id, out)
	}
}

// wired checks that a control is tied to its label, hint and error.
func wired(t *testing.T, name, out, id string, hint, invalid bool) {
	t.Helper()
	if !strings.Contains(out, `for="`+id+`"`) || !strings.Contains(out, `id="`+id+`"`) {
		t.Errorf("%s: the label is not tied to the control:\n%s", name, out)
	}
	var described []string
	if hint {
		described = append(described, id+"-hint")
	}
	if invalid {
		described = append(described, id+"-error")
	}
	if len(described) > 0 && !strings.Contains(out, `aria-describedby="`+strings.Join(described, " ")+`"`) {
		t.Errorf("%s: aria-describedby does not name %v:\n%s", name, described, out)
	}
	for _, d := range described {
		if !strings.Contains(out, `id="`+d+`"`) {
			t.Errorf("%s: no element with id %s", name, d)
		}
	}
	if invalid != strings.Contains(out, `aria-invalid="true"`) {
		t.Errorf("%s: aria-invalid is wrong:\n%s", name, out)
	}
	noInlineCode(t, name, out)
}

func TestTextarea(t *testing.T) {
	out := html(t, Textarea(TextareaProps{Name: "bio", Label: "About you", Value: "a </textarea><b>", Hint: "A few lines.", Error: "Too long.", Required: true}), "")
	wired(t, "textarea", out, "f-bio", true, true)
	checkMessageOrder(t, out, "</textarea>", "f-bio")
	for _, want := range []string{`<textarea`, `name="bio"`, `rows="4"`, `required`, `a &lt;/textarea&gt;&lt;b&gt;</textarea>`, "About you", "A few lines.", "Too long."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	if strings.Count(out, "</textarea>") != 1 {
		t.Errorf("the value closed the textarea:\n%s", out)
	}
	out = html(t, Textarea(TextareaProps{Name: "bio", Label: "About you", Rows: 9}), "")
	wired(t, "plain textarea", out, "f-bio", false, false)
	if !strings.Contains(out, `rows="9"`) || strings.Contains(out, "required") || strings.Contains(out, "aria-describedby") {
		t.Errorf("plain textarea:\n%s", out)
	}
}

func TestSelect(t *testing.T) {
	p := SelectProps{
		Name: "plan", Label: "Plan", Value: "pro", Placeholder: "Choose a plan", Hint: "You can change it later.",
		Options: []Option{
			{Value: "free", Label: "Free"},
			{Value: "pro", Label: "Pro", Group: "Paid"},
			{Value: "team", Label: `Team <"5">`, Group: "Paid"},
			{Value: "old", Label: "Legacy", Disabled: true},
		},
	}
	out := html(t, Select(p), "")
	wired(t, "select", out, "f-plan", true, false)
	for _, want := range []string{
		`<select`, `name="plan"`,
		`<option value="" disabled>Choose a plan</option>`,
		`<option value="free">Free</option>`,
		`<optgroup label="Paid">`,
		`<option value="pro" selected>Pro</option>`,
		`Team &lt;&#34;5&#34;&gt;`,
		`<option value="old" disabled>Legacy</option>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	if strings.Count(out, "<optgroup") != 1 || strings.Count(out, " selected") != 1 {
		t.Errorf("groups or selection are wrong:\n%s", out)
	}
	// With nothing chosen, the placeholder is the selected option.
	p.Value, p.Error = "", "Choose one."
	out = html(t, Select(p), "")
	wired(t, "select with error", out, "f-plan", true, true)
	checkMessageOrder(t, out, "</select>", "f-plan")
	if !strings.Contains(out, `<option value="" disabled selected>Choose a plan</option>`) || strings.Count(out, " selected") != 1 {
		t.Errorf("the placeholder is not selected:\n%s", out)
	}
}

func TestRadioGroup(t *testing.T) {
	out := html(t, RadioGroup(RadioProps{
		Name: "size", Legend: "Size", Value: "m", Hint: "Pick one.", Error: "Choose a size.",
		Options: []Option{{Value: "s", Label: "Small"}, {Value: "m", Label: "Medium"}, {Value: "l", Label: "Large", Disabled: true}},
	}), "")
	for _, want := range []string{
		`<fieldset`, `<legend`, "Size",
		`aria-describedby="f-size-hint f-size-error"`, `id="f-size-hint"`, `id="f-size-error"`,
		`type="radio"`, `name="size"`, `value="s"`, `value="m" checked`, `value="l" disabled`,
		"Small", "Medium", "Large", "Choose a size.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	if strings.Count(out, " checked") != 1 || strings.Count(out, `type="radio"`) != 3 {
		t.Errorf("selection is wrong:\n%s", out)
	}
	ids := regexp.MustCompile(` id="([^"]+)"`).FindAllStringSubmatch(out, -1)
	seen := map[string]bool{}
	for _, m := range ids {
		if seen[m[1]] {
			t.Errorf("id %q is used twice", m[1])
		}
		seen[m[1]] = true
	}
	checkMessageOrder(t, out, "</label>", "f-size")
	noInlineCode(t, "radio group", out)
}

func TestButtonShowsASpinnerWhileItsRequestRuns(t *testing.T) {
	out := html(t, Button(ButtonProps{Loading: true}), "Save")
	if !strings.Contains(out, "keel-busy") || !strings.Contains(out, "<svg") || !strings.Contains(out, "Save") {
		t.Errorf("loading button:\n%s", out)
	}
	if out := html(t, Button(ButtonProps{}), "Save"); strings.Contains(out, "keel-busy") {
		t.Errorf("an ordinary button carries a spinner:\n%s", out)
	}
}

// Form controls use the stronger border token, which reaches 3:1.
func TestFormControlsUseTheControlBorder(t *testing.T) {
	for name, out := range map[string]string{
		"field":    html(t, Field(FieldProps{Name: "a", Label: "A"}), ""),
		"textarea": html(t, Textarea(TextareaProps{Name: "a", Label: "A"}), ""),
		"select":   html(t, Select(SelectProps{Name: "a", Label: "A"}), ""),
		"checkbox": html(t, Checkbox("a", "A", false), ""),
		"radio":    html(t, RadioGroup(RadioProps{Name: "a", Legend: "A", Options: []Option{{Value: "x", Label: "X"}}}), ""),
	} {
		if !strings.Contains(out, "border-control-line") {
			t.Errorf("%s does not use border-control-line:\n%s", name, out)
		}
	}
}

// A disabled control says so in its markup and in its look.
func TestDisabledControlsLookDisabled(t *testing.T) {
	for name, out := range map[string]string{
		"field":    html(t, Field(FieldProps{Name: "a", Label: "A", Disabled: true}), ""),
		"textarea": html(t, Textarea(TextareaProps{Name: "a", Label: "A", Disabled: true}), ""),
		"select":   html(t, Select(SelectProps{Name: "a", Label: "A", Disabled: true}), ""),
	} {
		if !regexp.MustCompile(`<(input|textarea|select)[^>]* disabled[ >/]`).MatchString(out) {
			t.Errorf("%s is not disabled:\n%s", name, out)
		}
		for _, want := range []string{"disabled:bg-surface-sunken", "disabled:text-ink-faint", "disabled:cursor-not-allowed"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s lacks %s:\n%s", name, want, out)
			}
		}
	}
	if out := html(t, Field(FieldProps{Name: "a", Label: "A"}), ""); regexp.MustCompile(`<input[^>]* disabled[ >/]`).MatchString(out) {
		t.Errorf("an ordinary field is disabled:\n%s", out)
	}
}

func TestTextareaMaxLength(t *testing.T) {
	out := html(t, Textarea(TextareaProps{Name: "bio", Label: "About you", MaxLength: 200}), "")
	if !strings.Contains(out, `maxlength="200"`) {
		t.Errorf("no maxlength:\n%s", out)
	}
	if out := html(t, Textarea(TextareaProps{Name: "bio", Label: "About you"}), ""); strings.Contains(out, "maxlength") {
		t.Errorf("a textarea without a limit has one:\n%s", out)
	}
}

// The spinner of a loading button sits over its label, which stays in place,
// so the button does not change width when its request starts.
func TestLoadingButtonKeepsItsLabelInPlace(t *testing.T) {
	out := html(t, Button(ButtonProps{Loading: true}), "Save")
	if !strings.Contains(out, "keel-loading") || !regexp.MustCompile(`<span class="keel-label">\s*Save\s*</span>`).MatchString(out) {
		t.Errorf("loading button:\n%s", out)
	}
	if out := html(t, Button(ButtonProps{}), "Save"); strings.Contains(out, "keel-label") || strings.Contains(out, "keel-loading") {
		t.Errorf("an ordinary button is marked as loading:\n%s", out)
	}
}

// Controls are at least 44px high (48px for text fields), so a finger hits
// them.
func TestControlsAreLargeEnoughToTap(t *testing.T) {
	pager := html(t, Pagination(NewPager(2, 10, 50), func(n int) string { return "/p" }), "")
	for name, c := range map[string]struct{ out, want string }{
		"button":      {html(t, Button(ButtonProps{}), "Save"), "min-h-11"},
		"link button": {html(t, LinkButton("/a", ButtonSecondary, false), "Go"), "min-h-11"},
		"field":       {html(t, Field(FieldProps{Name: "a", Label: "A"}), ""), "min-h-12"},
		"select":      {html(t, Select(SelectProps{Name: "a", Label: "A"}), ""), "min-h-12"},
		"icon menu":   {html(t, Menu(MenuProps{ID: "m", Label: "More", Trigger: text("i")}), ""), "min-h-11 min-w-11"},
		"menu item":   {html(t, MenuLink("/a"), "Account"), "min-h-11"},
		"pagination":  {pager, "min-h-11 min-w-11"},
		"tabs":        {html(t, NavTabs("Team", []NavItem{{Label: "A", Href: "/a"}}), ""), "py-3"},
	} {
		if !strings.Contains(c.out, c.want) {
			t.Errorf("%s lacks %s:\n%s", name, c.want, c.out)
		}
	}
}
