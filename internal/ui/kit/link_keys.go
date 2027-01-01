package kit

import "github.com/egoist/mygo/ui"

// OpensOutside reports whether a link clicked with keys held is for the
// computer's own browser or app, and not for Kong's side panel: Command on a
// Mac, and Control everywhere.
func OpensOutside(keys ui.Modifiers) bool { return keys&(ui.Cmd|ui.Ctrl) != 0 }

// ControlClick reports whether a context menu is asked for by a Control-click,
// which a Mac sends as a secondary click. A link opens outside for it.
func ControlClick(keys ui.Modifiers) bool { return ui.Cmd == ui.Super && keys&ui.Ctrl != 0 }
