package notifier

import (
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

// Notifier is a common interface for alert manager provider
type Notifier interface {
	// Send sends the given list of alerts.
	// alerts and alertLabels must have the same length.
	Send(alerts []Alert, alertLabels [][]prompb.Label, notifierHeaders map[string]string)
	// Addr returns address where alerts are sent.
	Addr() string
	// LastError returns error, that occurred during last attempt to send data
	LastError() string
	// Close is a destructor for the Notifier
	Close()
}
