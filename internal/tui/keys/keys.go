// Package keys holds the TUI's keybindings.
//
// One constraint shapes the whole map: ctrl+h, ctrl+j, ctrl+k, and ctrl+l are bound in
// the user's tmux root table to vim-tmux-navigator, whose passthrough check matches on
// process name and does not include q. Those keys move tmux panes and never reach
// this application, so binding them would produce a control that silently does nothing.
// A test asserts no binding uses them.
//
// ctrl+a is likewise unavailable, being the tmux prefix.
package keys

import "github.com/charmbracelet/bubbles/key"

// Global bindings, available in every view.
type Global struct {
	NextTab    key.Binding
	PrevTab    key.Binding
	Board      key.Binding
	Operations key.Binding
	MRs        key.Binding
	Templates  key.Binding
	Notices    key.Binding
	Refresh    key.Binding
	Help       key.Binding
	Features   key.Binding
	Quit       key.Binding
}

// NewGlobal returns the global bindings.
func NewGlobal() Global {
	return Global{
		NextTab:    key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "switch view")),
		PrevTab:    key.NewBinding(key.WithKeys("shift+tab")),
		Board:      key.NewBinding(key.WithKeys("B"), key.WithHelp("B", "board")),
		Operations: key.NewBinding(key.WithKeys("T"), key.WithHelp("T", "operations")),
		MRs:        key.NewBinding(key.WithKeys("M"), key.WithHelp("M", "merge requests")),
		Templates:  key.NewBinding(key.WithKeys("P"), key.WithHelp("P", "prompt templates")),
		Notices:    key.NewBinding(key.WithKeys("!"), key.WithHelp("!", "notifications")),
		Refresh:    key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "refresh")),
		Features:   key.NewBinding(key.WithKeys("F"), key.WithHelp("F", "features")),
		Help:       key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		Quit:       key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
	}
}

// ShortHelp implements help.KeyMap.
func (g Global) ShortHelp() []key.Binding {
	return []key.Binding{g.NextTab, g.Help, g.Quit}
}

// FullHelp implements help.KeyMap.
func (g Global) FullHelp() [][]key.Binding {
	return [][]key.Binding{{g.NextTab, g.Board, g.Operations, g.MRs, g.Templates, g.Notices}, {g.Refresh, g.Features, g.Help, g.Quit}}
}

// Board bindings, available on the kanban view.
type Board struct {
	Left       key.Binding
	Right      key.Binding
	Up         key.Binding
	Down       key.Binding
	MoveLeft   key.Binding
	MoveRight  key.Binding
	ReorderUp  key.Binding
	ReorderDn  key.Binding
	Lane       key.Binding
	First      key.Binding
	Last       key.Binding
	Open       key.Binding
	Log        key.Binding
	Message    key.Binding
	New        key.Binding
	Child      key.Binding
	Results    key.Binding
	Edit       key.Binding
	Delete     key.Binding
	TogglePlan key.Binding
	Queue      key.Binding
	Take       key.Binding
	TakeFresh  key.Binding
	Send       key.Binding
	Review     key.Binding
	ToggleDone key.Binding
	Fold       key.Binding
	Status     key.Binding
	Filter     key.Binding
	Clear      key.Binding
	// Orientation flips the lanes between columns and rows.
	Orientation key.Binding
}

// NewBoard returns the board bindings.
func NewBoard() Board {
	return Board{
		Left:       key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←/h", "lane")),
		Right:      key.NewBinding(key.WithKeys("right"), key.WithHelp("→", "lane")),
		Up:         key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "card")),
		Down:       key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "card")),
		MoveLeft:   key.NewBinding(key.WithKeys("H"), key.WithHelp("H/L", "move card")),
		MoveRight:  key.NewBinding(key.WithKeys("L")),
		ReorderUp:  key.NewBinding(key.WithKeys("K"), key.WithHelp("K/J", "reorder")),
		ReorderDn:  key.NewBinding(key.WithKeys("J")),
		Lane:       key.NewBinding(key.WithKeys("1", "2", "3", "4", "5"), key.WithHelp("1-5", "jump to lane")),
		First:      key.NewBinding(key.WithKeys("g"), key.WithHelp("g/G", "first/last")),
		Last:       key.NewBinding(key.WithKeys("G")),
		Open:       key.NewBinding(key.WithKeys("enter", "ctrl+o"), key.WithHelp("enter", "open debrief")),
		Log:        key.NewBinding(key.WithKeys("l"), key.WithHelp("l", "launch log")),
		Message:    key.NewBinding(key.WithKeys("m"), key.WithHelp("m", "message agent")),
		New:        key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new mission")),
		Child:      key.NewBinding(key.WithKeys("N"), key.WithHelp("N", "child mission")),
		Results:    key.NewBinding(key.WithKeys("I"), key.WithHelp("I", "child reports")),
		Edit:       key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit")),
		Delete:     key.NewBinding(key.WithKeys("d", "x"), key.WithHelp("d", "delete")),
		TogglePlan: key.NewBinding(key.WithKeys("p"), key.WithHelp("p", "plan mode / approve plan")),
		Queue:      key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "queue to auto-start")),
		Take:       key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "take from the paired machine")),
		TakeFresh:  key.NewBinding(key.WithKeys("T"), key.WithHelp("T", "take and start a fresh agent")),
		Send:       key.NewBinding(key.WithKeys("S"), key.WithHelp("S", "send to the paired machine")),
		Review:     key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "review with another agent")),
		ToggleDone: key.NewBinding(key.WithKeys("z"), key.WithHelp("z", "expand closed")),
		Fold:       key.NewBinding(key.WithKeys("Z"), key.WithHelp("Z", "fold/unfold children")),
		Status:     key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "move to lane…")),
		Filter:     key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter by operation")),
		Clear:      key.NewBinding(key.WithKeys("esc")),
		Orientation: key.NewBinding(
			key.WithKeys("v"), key.WithHelp("v", "lanes as rows/columns")),
	}
}

// NewBoardHorizontal returns the board bindings for when lanes are drawn as rows.
//
// The keys are the same; what they do follows the screen. Up and down cross
// between lanes, left and right move along one, and the shifted letters swap to
// match: K/J carry a card to the lane above or below, H/L reorder it in place.
func NewBoardHorizontal() Board {
	b := NewBoard()

	b.Left.SetHelp("←/h", "card")
	b.Right.SetHelp("→", "card")
	b.Up.SetHelp("↑/k", "lane")
	b.Down.SetHelp("↓/j", "lane")
	b.MoveLeft.SetHelp("H/L", "reorder")
	b.ReorderUp.SetHelp("K/J", "move card")

	return b
}

// ShortHelp implements help.KeyMap.
func (b Board) ShortHelp() []key.Binding {
	return []key.Binding{b.Left, b.Down, b.MoveLeft, b.Status, b.Open, b.Log, b.New}
}

// FullHelp implements help.KeyMap.
func (b Board) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{b.Left, b.Right, b.Up, b.Down, b.Lane, b.First},
		{b.MoveLeft, b.ReorderUp, b.Open, b.Log, b.Message},
		{b.New, b.Child, b.Results, b.Fold, b.Edit, b.Delete, b.TogglePlan, b.Queue},
		{b.Status, b.ToggleDone, b.Filter, b.Take, b.TakeFresh, b.Send, b.Review},
		{b.Orientation},
	}
}

// Operations bindings, available on the operation view.
type Operations struct {
	Up     key.Binding
	Down   key.Binding
	New    key.Binding
	Edit   key.Binding
	Delete key.Binding
	Detail key.Binding
}

// NewOperations returns the operation-view bindings.
func NewOperations() Operations {
	return Operations{
		Up:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
		Down:   key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
		New:    key.NewBinding(key.WithKeys("a", "n"), key.WithHelp("a", "add operation")),
		Edit:   key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit")),
		Delete: key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "delete")),
		Detail: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "detail")),
	}
}

// ShortHelp implements help.KeyMap.
func (t Operations) ShortHelp() []key.Binding {
	return []key.Binding{t.Down, t.New, t.Edit, t.Delete}
}

// FullHelp implements help.KeyMap.
func (t Operations) FullHelp() [][]key.Binding {
	return [][]key.Binding{{t.Up, t.Down, t.Detail}, {t.New, t.Edit, t.Delete}}
}

// MRs bindings, available on the merge request board.
type MRs struct {
	Left     key.Binding
	Right    key.Binding
	Up       key.Binding
	Down     key.Binding
	First    key.Binding
	Last     key.Binding
	Open     key.Binding
	New      key.Binding
	Close    key.Binding
	Draft    key.Binding
	Add      key.Binding
	Refresh  key.Binding
	Stats    key.Binding
	Filter   key.Binding
	Clear    key.Binding
	Collapse key.Binding
}

// NewMRs returns the merge request board bindings.
func NewMRs() MRs {
	return MRs{
		Left:     key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←/h", "lane")),
		Right:    key.NewBinding(key.WithKeys("right", "l"), key.WithHelp("→/l", "lane")),
		Up:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "card")),
		Down:     key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "card")),
		First:    key.NewBinding(key.WithKeys("g"), key.WithHelp("g/G", "first/last")),
		Last:     key.NewBinding(key.WithKeys("G")),
		Open:     key.NewBinding(key.WithKeys("o", "enter"), key.WithHelp("o", "open in browser")),
		New:      key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "new mission on MR")),
		Close:    key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "close MR")),
		Draft:    key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "mark draft")),
		Add:      key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "add GitLab")),
		Refresh:  key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh now")),
		Stats:    key.NewBinding(key.WithKeys("i"), key.WithHelp("i", "refresh stats")),
		Filter:   key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter by repo")),
		Clear:    key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "clear filter")),
		Collapse: key.NewBinding(key.WithKeys("z"), key.WithHelp("z", "collapse lane")),
	}
}

// ShortHelp implements help.KeyMap.
func (m MRs) ShortHelp() []key.Binding {
	return []key.Binding{m.Left, m.Down, m.Open, m.New, m.Close, m.Draft, m.Filter, m.Refresh}
}

// FullHelp implements help.KeyMap.
func (m MRs) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{m.Left, m.Right, m.Up, m.Down, m.First},
		{m.Open, m.New, m.Close, m.Draft},
		{m.Filter, m.Clear, m.Collapse},
		{m.Add, m.Refresh, m.Stats},
	}
}

// Notifications bindings, available on the notification list.
type Notifications struct {
	Up     key.Binding
	Down   key.Binding
	First  key.Binding
	Last   key.Binding
	Run    key.Binding
	Show   key.Binding
	Ack    key.Binding
	AckAll key.Binding
}

// NewNotifications returns the notification-list bindings.
func NewNotifications() Notifications {
	return Notifications{
		Up:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
		Down:   key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
		First:  key.NewBinding(key.WithKeys("g"), key.WithHelp("g/G", "newest/oldest")),
		Last:   key.NewBinding(key.WithKeys("G")),
		Run:    key.NewBinding(key.WithKeys("enter", "o"), key.WithHelp("enter", "run action")),
		Show:   key.NewBinding(key.WithKeys("v", " "), key.WithHelp("v", "show")),
		Ack:    key.NewBinding(key.WithKeys("a", "d", "x"), key.WithHelp("a", "ack")),
		AckAll: key.NewBinding(key.WithKeys("A"), key.WithHelp("A", "ack all")),
	}
}

// ShortHelp implements help.KeyMap.
func (n Notifications) ShortHelp() []key.Binding {
	return []key.Binding{n.Down, n.Run, n.Show, n.Ack, n.AckAll}
}

// FullHelp implements help.KeyMap.
func (n Notifications) FullHelp() [][]key.Binding {
	return [][]key.Binding{{n.Up, n.Down, n.First}, {n.Run, n.Show, n.Ack, n.AckAll}}
}

// Templates bindings, available on the prompt template view.
type Templates struct {
	Up     key.Binding
	Down   key.Binding
	New    key.Binding
	Edit   key.Binding
	Delete key.Binding
}

// NewTemplates returns the template-view bindings.
func NewTemplates() Templates {
	return Templates{
		Up:     key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
		Down:   key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
		New:    key.NewBinding(key.WithKeys("a", "n"), key.WithHelp("a", "add template")),
		Edit:   key.NewBinding(key.WithKeys("e", "enter"), key.WithHelp("e", "edit")),
		Delete: key.NewBinding(key.WithKeys("d"), key.WithHelp("d", "delete")),
	}
}

// ShortHelp implements help.KeyMap.
func (t Templates) ShortHelp() []key.Binding {
	return []key.Binding{t.Down, t.New, t.Edit, t.Delete}
}

// FullHelp implements help.KeyMap.
func (t Templates) FullHelp() [][]key.Binding {
	return [][]key.Binding{{t.Up, t.Down}, {t.New, t.Edit, t.Delete}}
}

// Form bindings, available inside a dialog.
type Form struct {
	Next    key.Binding
	Prev    key.Binding
	Submit  key.Binding
	Launch  key.Binding
	Cancel  key.Binding
	Toggle  key.Binding
	Newline key.Binding
	// Branches opens the per-repo base branch picker.
	//
	// ctrl+g rather than the ctrl+b the shape of this control suggests: ctrl+b is
	// the tmux prefix and appears in Forbidden below.
	Branches key.Binding
}

// NewForm returns the form bindings.
func NewForm() Form {
	return Form{
		Next:    key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next field")),
		Prev:    key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "previous")),
		Submit:  key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "save")),
		Launch:  key.NewBinding(key.WithKeys("ctrl+r"), key.WithHelp("ctrl+r", "save and launch")),
		Cancel:  key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		Toggle:  key.NewBinding(key.WithKeys(" "), key.WithHelp("space", "toggle")),
		Newline: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "newline")),
		Branches: key.NewBinding(
			key.WithKeys("ctrl+g"), key.WithHelp("ctrl+g", "base branches")),
	}
}

// ShortHelp implements help.KeyMap.
func (f Form) ShortHelp() []key.Binding {
	return []key.Binding{f.Next, f.Submit, f.Cancel}
}

// FullHelp implements help.KeyMap.
func (f Form) FullHelp() [][]key.Binding {
	return [][]key.Binding{{f.Next, f.Prev, f.Toggle}, {f.Branches}, {f.Submit, f.Launch, f.Cancel}}
}

// Reasons a key is off limits. q runs inside tmux, which sees every keystroke
// first, so a binding tmux intercepts is one the board can never receive.
const (
	// reasonPaneNav covers the directional keys that vim-tmux-navigator and
	// similar tmux setups bind to move between panes. They are extremely common,
	// and a board that appeared to bind them would look broken on those machines.
	reasonPaneNav = "commonly bound to pane navigation in tmux; may never reach q"
	// reasonPrefix covers the tmux prefix itself.
	reasonPrefix = "a common tmux prefix, so it is unsafe to bind"
)

// Forbidden lists keys that must never be bound, with the reason.
//
// It exists so the constraint is testable rather than a comment someone has to
// remember.
var Forbidden = map[string]string{
	"ctrl+h": reasonPaneNav,
	"ctrl+j": reasonPaneNav,
	"ctrl+k": reasonPaneNav,
	"ctrl+l": reasonPaneNav,
	"ctrl+a": reasonPrefix,
	"ctrl+b": reasonPrefix,
}

// All returns every binding the TUI defines, for validation and help.
func All() []key.Binding {
	global := NewGlobal()
	board := NewBoard()
	operations := NewOperations()
	mrs := NewMRs()
	templates := NewTemplates()
	notifications := NewNotifications()
	form := NewForm()

	var out []key.Binding

	for _, group := range [][][]key.Binding{global.FullHelp(), board.FullHelp(), operations.FullHelp(), mrs.FullHelp(), templates.FullHelp(), notifications.FullHelp(), form.FullHelp()} {
		for _, row := range group {
			out = append(out, row...)
		}
	}

	// Bindings absent from the help groups still count as bindings.
	out = append(out, global.PrevTab, board.MoveRight, board.ReorderDn, board.Last, board.Clear, mrs.Last, notifications.Last, form.Newline)

	return out
}
