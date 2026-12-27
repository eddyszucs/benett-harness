// The keys of the session.
//
// There is one table, and the help overlay is drawn from it: a binding that
// is not in the table does not exist, and a binding in the table is
// documented. The handler asks the table what a key does, so the two never
// drift apart.
//
// The keys of a modal are not in the table: a modal owns the keyboard while
// it is open, and it shows the keys it answers with.

package tui

// Action is what a key of the session does.
type Action string

const (
	// ActionSend sends the prompt.
	ActionSend Action = "send"

	// ActionHistoryPrevious recalls the previous prompt.
	ActionHistoryPrevious Action = "history-previous"

	// ActionHistoryNext recalls the next prompt.
	ActionHistoryNext Action = "history-next"

	// ActionToggleOutput shows or hides the output of the last tool call.
	ActionToggleOutput Action = "toggle-output"

	// ActionToggleThinking shows or hides the reasoning blocks of the
	// model. It changes the display only, never what the model computed.
	ActionToggleThinking Action = "toggle-thinking"

	// ActionTogglePlan switches between the plan mode and the mode that
	// was active before it.
	ActionTogglePlan Action = "plan"

	// ActionOpenEditor writes the prompt to a temporary file and opens it
	// in the external editor of the user ($EDITOR, or the platform
	// default). Saving the file puts the text back in the prompt.
	ActionOpenEditor Action = "open-editor"

	// ActionClear clears the screen; it does not reset the model's
	// context or the transcript.
	ActionClear Action = "clear"

	// ActionCancel cancels the current run without quitting.
	ActionCancel Action = "cancel"

	// ActionHelp opens the help overlay.
	ActionHelp Action = "help"

	// ActionScrollUp scrolls the conversation up.
	ActionScrollUp Action = "scroll-up"

	// ActionScrollDown scrolls the conversation down.
	ActionScrollDown Action = "scroll-down"

	// ActionQuit stops the run and quits.
	ActionQuit Action = "quit"

	// ActionQuitEmpty quits when the prompt is empty.
	ActionQuitEmpty Action = "quit-empty"

	// ActionNextTab switches to the next tab.
	ActionNextTab Action = "next-tab"

	// ActionPreviousTab switches to the previous tab.
	ActionPreviousTab Action = "previous-tab"

	// ActionSelectTab switches to the tab named by the number of the key.
	ActionSelectTab Action = "select-tab"

	// ActionCloseTab closes the active tab.
	ActionCloseTab Action = "close-tab"
)

// Binding binds the keys of a key press to what they do.
type Binding struct {
	// Keys are the keys of the binding, as a key press renders itself.
	//
	// A binding may have several keys: the arrows of the history are
	// one binding with two keys.
	Keys []string

	// Action is what the keys do in the session.
	//
	// It is empty for the keys the prompt handles itself: the newline of
	// a multi line prompt belongs to the text area, and the session only
	// documents it.
	Action Action

	// Help is what the overlay says about the binding.
	Help string
}

// bindings is the one table of the keys of the session.
//
// The order is the order of the overlay: what the user does most often
// comes first.
var bindings = []Binding{
	{Keys: []string{"enter"}, Action: ActionSend, Help: "send the prompt"},
	{Keys: []string{"alt+enter", "ctrl+j"}, Help: "insert a newline (use alt+enter on Windows)"},
	{Keys: []string{"tab"}, Help: "accept the selected @ file reference"},
	{Keys: []string{"up"}, Action: ActionHistoryPrevious, Help: "recall the previous prompt"},
	{Keys: []string{"down"}, Action: ActionHistoryNext, Help: "recall the next prompt"},
	{Keys: []string{"ctrl+o"}, Action: ActionToggleOutput, Help: "show the output of the last tool call"},
	{Keys: []string{"ctrl+t"}, Action: ActionToggleThinking, Help: "show or hide the model's thinking"},
	{Keys: []string{"ctrl+p"}, Action: ActionTogglePlan, Help: "toggle the plan mode"},
	{Keys: []string{"ctrl+e"}, Action: ActionOpenEditor, Help: "write the prompt in your editor ($EDITOR)"},
	{Keys: []string{"ctrl+l"}, Action: ActionClear, Help: "clear the screen (the model keeps its context)"},
	{Keys: []string{"esc"}, Action: ActionCancel, Help: "cancel the running request"},
	{Keys: []string{"?"}, Action: ActionHelp, Help: "toggle this help"},
	{Keys: []string{"pgup"}, Action: ActionScrollUp, Help: "scroll the conversation up"},
	{Keys: []string{"pgdown"}, Action: ActionScrollDown, Help: "scroll the conversation down"},
	{Keys: []string{"ctrl+c"}, Action: ActionQuit, Help: "stop the run and quit"},
	{Keys: []string{"ctrl+d"}, Action: ActionQuitEmpty, Help: "quit when the prompt is empty"},
	{Keys: []string{"alt+right", "ctrl+tab"}, Action: ActionNextTab, Help: "switch to the next tab"},
	{Keys: []string{"alt+left", "ctrl+shift+tab"}, Action: ActionPreviousTab, Help: "switch to the previous tab"},
	{Keys: []string{"alt+1", "alt+2", "alt+3", "alt+4", "alt+5", "alt+6", "alt+7", "alt+8", "alt+9"}, Action: ActionSelectTab, Help: "switch to the numbered tab"},
	{Keys: []string{"ctrl+w"}, Action: ActionCloseTab, Help: "close the tab"},
}

// The effective map the session asks is built from the table by the keymap
// of the session, which overlays the bindings of the user's
// keybindings.json. See keybindings.go.
