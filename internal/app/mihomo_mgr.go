package app

// The Mihomo window: subscriptions and nodes, import preview, refresh,
// auto refresh, delay tests, deleting, and the kernel's download. A
// window of its own beside the proxy manager's. Skeleton: filled in by
// the Mihomo window's work (see the design doc, sections 3 to 6).

// windowMihomo is the Mihomo window.
const windowMihomo WindowKind = "mihomo"

// mihomoMgrState is the Mihomo window's state.
type mihomoMgrState struct {
	// exitErr is why the kernel ended on its own, shown until dismissed.
	exitErr error
}

// openMihomoManager opens the Mihomo window, or brings it to the front.
// The connection editor's "Manage nodes…" calls it.
func (a *App) openMihomoManager() {}
