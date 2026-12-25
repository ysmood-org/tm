package tui

import (
	"slices"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
)

// lineInput is the line everything typed in tm is typed in: the menu's filter,
// its prompts, and what a pager searches for. It is a textarea of one row (see
// newInput) that moves and deletes by word as a shell does (see wordKey), may
// have its text selected whole, and undoes and redoes what changed it.
//
// Undo goes back a step at a time, as an editor's does: a word typed, some
// characters erased one after the other, a paste, or a name filled in is one.
// It ends where the line was opened, with what was filled in then: a line
// opened anew (see SetValue) knows nothing of the one before.
//
// Its text is changed through key, InsertString and fill only, which take the
// steps down.
type lineInput struct {
	textarea.Model

	// selected is set while the text is selected whole, as one that is proposed
	// is until something is typed (see selectionKey).
	selected bool
	// masked draws each character as a "*": the text is a password.
	masked bool

	past, future []inputState // to undo to and to redo to, the nearest last
	run          editKind     // what the last change was, for the next to join its step
}

// inputState is a line as it was between two steps.
type inputState struct {
	text     string
	col      int
	selected bool
}

// editKind is what a change is. Those of a kind that follow one another are one
// step, but for editOther, each of which is one by itself, and which the cursor
// moving ends a step as.
type editKind int

const (
	editOther editKind = iota
	editType           // a character typed
	editErase          // a character erased
	editFill           // the whole line filled in
)

// maxUndo is how many steps a line remembers.
const maxUndo = 500

// SetValue opens the line anew with text, the cursor at its end.
func (in *lineInput) SetValue(text string) {
	in.Model.SetValue(text)
	in.selected, in.past, in.future, in.run = false, nil, nil, editOther
}

// InsertString puts pasted text in at the cursor, or in place of the selection.
func (in *lineInput) InsertString(text string) {
	in.edit(editOther, func() {
		if in.selected {
			in.selected = false
			in.Model.SetValue("")
		}

		in.Model.InsertString(text)
	})
}

// fill replaces the text for the user, the cursor at its end. Filling in one
// thing after another is one step: undo goes back to what was typed.
func (in *lineInput) fill(text string) {
	in.edit(editFill, func() {
		in.selected = false
		in.Model.SetValue(text)
	})
}

// key takes a key press that is for the line.
func (in *lineInput) key(msg tea.KeyPressMsg) tea.Cmd {
	kind := editOther

	switch msg.String() {
	// Ctrl-_ is a shell's undo, and what most terminals send for Ctrl-/ too.
	case "ctrl+z", "ctrl+_", "ctrl+/", "super+z":
		in.undo()

		return nil
	// Not every terminal tells Ctrl-Shift-Z from Ctrl-Z.
	case "ctrl+y", "ctrl+shift+z", "shift+super+z":
		in.redo()

		return nil
	case keyBackspace, keyDelete, keyPageTop:
		kind = editErase
	default:
		if msg.Text != "" {
			kind = editType
		}

		if in.startsWord(msg.Text) {
			in.run = editOther
		}
	}

	var cmd tea.Cmd

	in.edit(kind, func() {
		if in.selected && in.selectionKey(msg) {
			return
		}

		// Word motion and word deletes are wordKey's, punctuation-aware, instead
		// of the textarea's whitespace-only versions.
		if !wordKey(&in.Model, msg) {
			in.Model, cmd = in.Update(msg)
		}
	})

	return cmd
}

// startsWord reports whether typing text begins a word after another one.
func (in *lineInput) startsWord(text string) bool {
	first, _ := utf8.DecodeRuneInString(text)
	val, col := []rune(in.Value()), in.Column()

	return isWordRune(first) && col > 0 && col <= len(val) && !isWordRune(val[col-1])
}

// selectionKey handles a key pressed while the text is selected whole, as a
// text field's selection does: typing or pasting replaces it, a delete clears
// it, and moving the cursor keeps it — Left and Home at its start, Right, End
// and Tab at its end, a word motion from there. It reports whether the key is
// used up; otherwise it goes on to the line.
func (in *lineInput) selectionKey(msg tea.KeyPressMsg) bool {
	in.selected = false

	switch msg.String() {
	case "left", keyHome, "ctrl+a":
		in.CursorStart()

		return true
	case "right", keyEnd, "ctrl+e", keyTab:
		in.CursorEnd()

		return true
	case keyBackspace, keyDelete, "ctrl+w", "ctrl+u", keyCtrlK, keyPageTop,
		"alt+backspace", "ctrl+backspace", "meta+backspace",
		"alt+delete", "alt+d", "ctrl+delete", "meta+delete":
		in.Model.SetValue("")

		return true
	}

	if msg.Text != "" {
		in.Model.SetValue("")
	}

	return false
}

func (in *lineInput) state() inputState {
	return inputState{text: in.Value(), col: in.Column(), selected: in.selected}
}

func (in *lineInput) restore(s inputState) {
	in.Model.SetValue(s.text)
	in.SetCursorColumn(s.col)
	in.selected, in.run = s.selected, editOther
}

// edit has change the line, and takes it down as a step of its own or as
// more of the last one.
func (in *lineInput) edit(kind editKind, change func()) {
	before := in.state()

	change()

	if in.Value() == before.text {
		if in.state() != before {
			in.run = editOther // the cursor moved: what is typed there is another step
		}

		return
	}

	if kind == editOther || kind != in.run {
		in.past = pushState(in.past, before)
	}

	in.future, in.run = nil, kind
}

func (in *lineInput) undo() { in.step(&in.past, &in.future) }

func (in *lineInput) redo() { in.step(&in.future, &in.past) }

// step goes to the nearest state of from, leaving the one it was in to to.
func (in *lineInput) step(from, to *[]inputState) {
	last := len(*from) - 1
	if last < 0 {
		return
	}

	*to = pushState(*to, in.state())
	in.restore((*from)[last])
	*from = (*from)[:last]
}

// pushState is states with s after them, in an array of its own: a model is
// copied with every key, and the copies must not write over one another's.
func pushState(states []inputState, s inputState) []inputState {
	return append(slices.Clone(states[max(0, len(states)-maxUndo+1):]), s)
}

// drawInput draws in's prompt and value, with the cursor where it is, in rows of
// at most width cells.
func drawInput(in lineInput, width int) []string {
	st := in.Styles().Focused
	val := []rune(in.Value())

	if in.masked {
		val = []rune(strings.Repeat("*", len(val)))
	}

	col := min(max(0, in.Column()), len(val))
	spans := []span{{text: in.Prompt, style: st.Prompt}, {text: string(val[:col]), style: st.Text}}

	// The cursor is on a character, or on the cell after the last one.
	if col < len(val) {
		spans = append(spans,
			span{text: string(val[col]), style: cursorStyle, cursor: true},
			span{text: string(val[col+1:]), style: st.Text})
	} else {
		spans = append(spans, span{text: " ", style: cursorStyle, cursor: true})
	}

	return wrapInput(spans, width)
}

// inputView is in drawn in the box's width.
func (m Model) inputView(in lineInput) string { return strings.Join(drawInput(in, m.width), "\n") }
