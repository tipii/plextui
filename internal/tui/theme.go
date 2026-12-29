package tui

import "charm.land/lipgloss/v2"

var (
	accent = lipgloss.Color("214")
	muted  = lipgloss.Color("240")
	// The selected card's frame runs between these.
	frameFrom = lipgloss.Color("#ffaf00")
	frameTo   = lipgloss.Color("#ff5f5f")

	headerStyle = lipgloss.NewStyle().Bold(true).Foreground(accent)
	faintStyle  = lipgloss.NewStyle().Faint(true)
	boldStyle   = lipgloss.NewStyle().Bold(true)
	errStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	playStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("121"))
	accentStyle = lipgloss.NewStyle().Foreground(accent)
	modalStyle  = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accent).Padding(0, 1)
	badgeStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#1a1a1a")).Background(frameFrom)
	blankStyle  = lipgloss.NewStyle().Background(lipgloss.Color("236")).Foreground(lipgloss.Color("245")).
			Align(lipgloss.Center, lipgloss.Center)
)
