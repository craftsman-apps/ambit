package console

import "github.com/craftsman-apps/ambit/internal/console/notify"

// Notification events (docs/notifications.md). P8 owns the names and this interface; the capture features (expiry, windows,
// replay) call it when something happens, and the *notify.Notifier answers it. A nil notifier is a notifier that is off:
// every call does nothing, so a caller never checks whether notifications are on.
//
// Rules for a caller:
//   - Call it once per event, after the event happened (and after the audit record was written), never inside a lock.
//   - Fill only the fields of notify.CaptureEvent. They hold the admin who acted, the kind of scope, the name of the window and
//     the name of the window (the sender builds the link from it). There is no field for a captured person, for text of a session or for a key, on purpose.
//   - The call never waits for the network and never fails: a lost message is counted and shown on Settings → Dependencies.
//
// Events and when to call:
//
//	notify.CaptureStarted    an admin started a window
//	notify.CaptureStopped    an admin stopped a window at once (Actor is that admin)
//	notify.CaptureEnded      a window ended by itself: its end time, its size limit, or the admin who started it left (Actor empty)
//	notify.CaptureViewed     an admin opened captured content (Items: how many items)
//	notify.CaptureDownloaded an admin downloaded captured content (Items: how many items)
//	notify.CaptureBulkLimit  an admin reached the limit of content items per hour
type CaptureNotifier interface {
	Capture(notify.CaptureEvent)
}

var _ CaptureNotifier = (*notify.Notifier)(nil)
