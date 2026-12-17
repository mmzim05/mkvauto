package notify

// Notifier is the interface implemented by all notification backends.
type Notifier interface {
	SendRipComplete(discName string, titlesRipped int, discType string) error
	SendEncodeComplete(filename string, discType string) error
	SendError(operation string, errorMsg string) error
}

// Multi fans out to multiple Notifier backends, ignoring individual errors.
type Multi struct {
	backends []Notifier
}

// NewMulti sends every notification to all backends.
func NewMulti(backends ...Notifier) *Multi {
	return &Multi{backends: backends}
}

func (m *Multi) SendRipComplete(discName string, titlesRipped int, discType string) error {
	for _, b := range m.backends {
		b.SendRipComplete(discName, titlesRipped, discType) //nolint:errcheck
	}
	return nil
}

func (m *Multi) SendEncodeComplete(filename string, discType string) error {
	for _, b := range m.backends {
		b.SendEncodeComplete(filename, discType) //nolint:errcheck
	}
	return nil
}

func (m *Multi) SendError(operation string, errorMsg string) error {
	for _, b := range m.backends {
		b.SendError(operation, errorMsg) //nolint:errcheck
	}
	return nil
}
