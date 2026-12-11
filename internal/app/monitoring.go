package app

import (
	"github.com/0xDive/jeyvo/internal/monitoring"
)

// Monitoring owns the persistent diagnostics journal and metrics history.
type MonitorEvent = monitoring.MonitorEvent
type MonitorEventFilter = monitoring.MonitorEventFilter
type MonitorEventPage = monitoring.MonitorEventPage
type ObservedBroadcast = monitoring.ObservedBroadcast
type EventJournal = monitoring.EventJournal
type MonitorPoint = monitoring.MonitorPoint
type MonitorHistory = monitoring.MonitorHistory
type MetricHistory = monitoring.MetricHistory

const monitorEventRotateBytes = monitoring.EventRotateBytes

func newEventJournal(path string) *EventJournal           { return monitoring.NewEventJournal(path) }
func newMetricHistory(path string) *MetricHistory         { return monitoring.NewMetricHistory(path) }
func pointFromSnapshot(stats map[string]any) MonitorPoint { return monitoring.PointFromSnapshot(stats) }
func redactDiagnostics(message string) string             { return monitoring.Redact(message) }
func redactDiagnosticsUnbounded(message string) string    { return monitoring.RedactFull(message) }
