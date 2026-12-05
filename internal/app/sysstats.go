package app

import "github.com/mmzim/mkvauto/internal/sysstats"

// GetSystemStats reads how busy this machine is, for its worker card.
func (a *App) GetSystemStats() sysstats.Stats {
	return sysstats.Read()
}
