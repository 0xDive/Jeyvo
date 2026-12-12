package app

import (
	"time"
)

// ChatArchiveStatus reports the IRC archive independently of EventSub's
// websocket. An active EventSub session is not proof that the recording's
// chat writer has authenticated, joined a channel, or saved a message.
// Status is ephemeral; the JSONL file remains the source of archived data.
type ChatArchiveStatus struct {
	State         string    `json:"state"`
	Mode          string    `json:"mode,omitempty"`
	RecordID      string    `json:"recording_id,omitempty"`
	LastConnected time.Time `json:"last_connected,omitempty"`
	LastMessage   time.Time `json:"last_message,omitempty"`
	Reconnects    int       `json:"reconnects,omitempty"`
	LastError     string    `json:"last_error,omitempty"`
}

func (m *Manager) setChatArchiveStatus(channelID, recordID, state, mode string, cause error) {
	if channelID == "" {
		return
	}
	m.chatStatusMu.Lock()
	defer m.chatStatusMu.Unlock()
	if m.chatStatuses == nil {
		m.chatStatuses = make(map[string]ChatArchiveStatus)
	}
	previous := m.chatStatuses[channelID]
	if previous.RecordID != recordID {
		previous = ChatArchiveStatus{RecordID: recordID}
	}
	if state == "connected" && previous.State != "connected" {
		previous.LastConnected = time.Now().UTC()
	}
	if state == "retrying" && previous.State != "retrying" {
		previous.Reconnects++
	}
	previous.State = state
	previous.Mode = mode
	if cause != nil {
		previous.LastError = shortError(cause)
	} else if state == "connected" || state == "disabled" {
		previous.LastError = ""
	}
	m.chatStatuses[channelID] = previous
}

func (m *Manager) markChatArchiveMessage(channelID, recordID string) {
	m.chatStatusMu.Lock()
	defer m.chatStatusMu.Unlock()
	if current, found := m.chatStatuses[channelID]; found && current.RecordID == recordID {
		current.LastMessage = time.Now().UTC()
		m.chatStatuses[channelID] = current
	}
}

func (m *Manager) chatArchiveSnapshot() map[string]ChatArchiveStatus {
	m.chatStatusMu.RLock()
	defer m.chatStatusMu.RUnlock()
	out := make(map[string]ChatArchiveStatus, len(m.chatStatuses))
	for id, status := range m.chatStatuses {
		out[id] = status
	}
	return out
}
