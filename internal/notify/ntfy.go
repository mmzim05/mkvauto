package notify

import (
	"fmt"
	"net/http"
	"strings"
)

// Ntfy sends notifications to an ntfy topic.
// URL should be the full topic URL, e.g. https://ntfy.sh/mytopic
type Ntfy struct {
	url string
}

// NewNtfy posts to the ntfy topic at url.
func NewNtfy(url string) *Ntfy {
	return &Ntfy{url: url}
}

func (n *Ntfy) SendRipComplete(discName string, titlesRipped int, discType string) error {
	return n.send(
		"Rip Complete",
		fmt.Sprintf("%s (%s) — %d title(s) queued for encoding", discName, discType, titlesRipped),
		"default",
		"white_check_mark",
	)
}

func (n *Ntfy) SendEncodeComplete(filename string, discType string) error {
	return n.send(
		"Encode Complete",
		fmt.Sprintf("%s (%s → AV1)", filename, discType),
		"default",
		"clapper",
	)
}

func (n *Ntfy) SendError(operation string, errorMsg string) error {
	return n.send(
		"Error: "+operation,
		errorMsg,
		"high",
		"warning",
	)
}

func (n *Ntfy) send(title, message, priority, tag string) error {
	if n.url == "" {
		return nil
	}
	req, err := http.NewRequest(http.MethodPost, n.url, strings.NewReader(message))
	if err != nil {
		return fmt.Errorf("ntfy: %w", err)
	}
	req.Header.Set("Title", title)
	req.Header.Set("Priority", priority)
	req.Header.Set("Tags", tag)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("ntfy: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ntfy: status %d", resp.StatusCode)
	}
	return nil
}
