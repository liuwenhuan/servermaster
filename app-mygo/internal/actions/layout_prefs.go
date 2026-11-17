package actions

func init() {
	why := "the size the user dragged a docked panel or the assistant's input to: a pure window-layout preference with no effect on what the app does; the user resets it by double-clicking the drag handle"
	for _, k := range []string{"ui.w_ai", "ui.w_sheet", "ui.w_term_ai", "ui.h_input"} {
		RegisterNotOpen(k, why)
	}
}
