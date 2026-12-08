package pluginhost

import (
	"regexp"
	"strings"
)

// UI is a plugin's ui.json: the window the app draws for it, after
// BaoTa's plugins: a menu on the left, a toolbar, a table, and forms in
// dialogs. Actions are main.js's exports.
type UI struct {
	// Menu is the list on the left; the chosen item's ID is the "menu"
	// argument of every action. None hides the list.
	Menu    []MenuItem       `json:"menu,omitempty"`
	Toolbar []Button         `json:"toolbar,omitempty"`
	Table   *Table           `json:"table,omitempty"`
	Forms   map[string]*Form `json:"forms,omitempty"`
	// SettingsForm titles the form of the manifest's settings and names
	// the action that checks them before they are kept.
	SettingsForm *SettingsForm `json:"settings,omitempty"`
}

// MenuItem is an item of the menu.
type MenuItem struct {
	ID    string `json:"id"`
	Label Text   `json:"label"`
}

// Button is a button of the toolbar, of a banner, or a link in a table's
// cell. It does one of: open a form, open the settings, run an action,
// open a web page in the browser.
type Button struct {
	Label    Text   `json:"label"`
	Primary  bool   `json:"primary,omitempty"`
	Danger   bool   `json:"danger,omitempty"`
	Form     string `json:"form,omitempty"`
	Settings bool   `json:"settings,omitempty"`
	Action   string `json:"action,omitempty"`
	// URL is an https page the browser opens.
	URL string `json:"url,omitempty"`
	// Confirm asks first, with the row's fields put into its {field}s.
	Confirm Text `json:"confirm,omitempty"`
	// Log shows the action's output as it runs, in a dialog.
	Log bool `json:"log,omitempty"`
	// When and Unless show it only for rows whose field of that name is
	// set (true, a non-empty string, a number but 0), or not.
	When   string `json:"when,omitempty"`
	Unless string `json:"unless,omitempty"`
}

// Table is the window's table: Source is the action that lists its rows.
type Table struct {
	Source  string   `json:"source"`
	Key     string   `json:"key,omitempty"`
	Empty   Text     `json:"empty,omitempty"`
	Columns []Column `json:"columns"`
}

// Column is a column of the table: its row's Field as text, and its links.
type Column struct {
	Field string   `json:"field,omitempty"`
	Title Text     `json:"title"`
	Width float32  `json:"width,omitempty"`
	Links []Button `json:"links,omitempty"`
	// Color is a field of the row naming the text's color: "danger",
	// "success", "warning" or "muted".
	Color string `json:"color,omitempty"`
}

// Form is a dialog with fields. Load fills them (with the row of a link
// that opened it); Submit gets their values with the row's and the menu.
type Form struct {
	Title       Text    `json:"title"`
	Description Text    `json:"description,omitempty"`
	Load        string  `json:"load,omitempty"`
	Submit      string  `json:"submit"`
	SubmitLabel Text    `json:"submitLabel,omitempty"`
	Log         bool    `json:"log,omitempty"`
	Fields      []Field `json:"fields"`
	Help        []Link  `json:"help,omitempty"`
}

// SettingsForm is the form of the manifest's settings.
type SettingsForm struct {
	Title    Text   `json:"title,omitempty"`
	Validate string `json:"validate,omitempty"`
	Help     []Link `json:"help,omitempty"`
}

// Field is a field of a form.
type Field struct {
	Name        string `json:"name"`
	Label       Text   `json:"label"`
	Type        string `json:"type"`
	Placeholder Text   `json:"placeholder,omitempty"`
	Help        Text   `json:"help,omitempty"`
	Required    bool   `json:"required,omitempty"`
	// Pattern is a regular expression a non-empty value must match;
	// Message what to say when it does not.
	Pattern string   `json:"pattern,omitempty"`
	Message Text     `json:"message,omitempty"`
	Default string   `json:"default,omitempty"`
	Options []Option `json:"options,omitempty"`
	// OptionsAction lists the options of a select: [{value, label}].
	OptionsAction string `json:"optionsAction,omitempty"`
}

// Option is an option of a select.
type Option struct {
	Value string `json:"value"`
	Label Text   `json:"label"`
}

// Link is a link to a web page.
type Link struct {
	Label Text   `json:"label"`
	URL   string `json:"url"`
}

var actionPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func (u *UI) check() error {
	for _, b := range u.Toolbar {
		if err := u.checkButton(b); err != nil {
			return err
		}
	}
	if t := u.Table; t != nil {
		if !actionPattern.MatchString(t.Source) {
			return invalid("table source %q", t.Source)
		}
		for _, c := range t.Columns {
			for _, b := range c.Links {
				if err := u.checkButton(b); err != nil {
					return err
				}
			}
		}
	}
	for name, f := range u.Forms {
		if f == nil || !actionPattern.MatchString(f.Submit) || f.Load != "" && !actionPattern.MatchString(f.Load) {
			return invalid("form %s: submit and load are actions", name)
		}
		for _, field := range f.Fields {
			if field.Name == "" || !validField(field.Type) {
				return invalid("form %s: field %q of type %q", name, field.Name, field.Type)
			}
			if field.Pattern != "" {
				if _, err := regexp.Compile(field.Pattern); err != nil {
					return invalid("form %s: field %s: %v", name, field.Name, err)
				}
			}
			if field.OptionsAction != "" && !actionPattern.MatchString(field.OptionsAction) {
				return invalid("form %s: field %s: optionsAction", name, field.Name)
			}
		}
		for _, l := range f.Help {
			if !strings.HasPrefix(l.URL, "https://") {
				return invalid("form %s: help links are https", name)
			}
		}
	}
	if s := u.SettingsForm; s != nil && s.Validate != "" && !actionPattern.MatchString(s.Validate) {
		return invalid("settings validate %q", s.Validate)
	}
	return nil
}

func (u *UI) checkButton(b Button) error {
	n := 0
	if b.Form != "" {
		n++
		if u.Forms[b.Form] == nil {
			return invalid("button %q: no form %q", b.Label.In("en"), b.Form)
		}
	}
	if b.Settings {
		n++
	}
	if b.Action != "" {
		n++
		if !actionPattern.MatchString(b.Action) {
			return invalid("button %q: action %q", b.Label.In("en"), b.Action)
		}
	}
	if b.URL != "" {
		n++
		if !strings.HasPrefix(b.URL, "https://") {
			return invalid("button %q: urls are https", b.Label.In("en"))
		}
	}
	if n != 1 {
		return invalid("button %q: one of form, settings, action or url", b.Label.In("en"))
	}
	return nil
}

var placeholder = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)

// Fill puts the values of row into the {field}s of text.
func Fill(text string, row map[string]any) string {
	return placeholder.ReplaceAllStringFunc(text, func(m string) string {
		v, ok := row[m[1:len(m)-1]]
		if !ok {
			return m
		}
		return Str(v)
	})
}

// Truthy says whether a row's value counts as set for When and Unless.
func Truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case int64:
		return v != 0
	case float64:
		return v != 0
	case int:
		return v != 0
	}
	return true
}
