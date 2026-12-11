package app

import "context"

// hlsCapture holds the immutable source/settings snapshot for a single
// recording. A channel edit cannot redirect a running HLS session to another
// broadcaster: the next session will receive the new configuration instead.
// All mutable HLS recovery decisions are owned by recorder.Session.
type hlsCapture struct {
	manager  *Manager
	worker   *worker
	channel  Channel
	info     StreamInfo
	settings Settings
}

// recordSession is the Manager's narrow boundary to an isolated HLS capture.
// Only the initial, probed channel snapshot may own the active media URL.
func (m *Manager) recordSession(ctx context.Context, w *worker, info StreamInfo, settings Settings, probedChannel ...Channel) {
	ch := w.currentChannel()
	if len(probedChannel) > 0 {
		ch = probedChannel[0]
	}
	capture := hlsCapture{manager: m, worker: w, channel: ch, info: info, settings: settings}
	capture.run(ctx)
}
