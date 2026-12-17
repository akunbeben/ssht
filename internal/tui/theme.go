package tui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/akunbeben/ssht/internal/config"
)

// The UI draws on the terminal's own background. It uses one accent color,
// three weights of text, and red for errors. Every color has a light and a
// dark value so it follows the terminal.
var (
	colorAccent = lipgloss.AdaptiveColor{Light: "#A85D00", Dark: "#E8A657"}
	colorText   = lipgloss.AdaptiveColor{Light: "#1C1B1A", Dark: "#E8E6E3"}
	colorMuted  = lipgloss.AdaptiveColor{Light: "#6B6966", Dark: "#A09D98"}
	colorFaint  = lipgloss.AdaptiveColor{Light: "#A8A5A0", Dark: "#66635F"}
	colorSelBg  = lipgloss.AdaptiveColor{Light: "#F0EDE7", Dark: "#2B2926"}
	colorGood   = lipgloss.AdaptiveColor{Light: "#2F7D32", Dark: "#8CC265"}
	colorBad    = lipgloss.AdaptiveColor{Light: "#C62828", Dark: "#E06C5F"}
)

// tagColors are soft on purpose, so tags add information without competing
// with the accent.
var tagColors = []lipgloss.AdaptiveColor{
	{Light: "#4E7A2F", Dark: "#8FB573"}, // sage
	{Light: "#2F6690", Dark: "#7FA7C9"}, // dusty blue
	{Light: "#7B4F96", Dark: "#B594C9"}, // mauve
	{Light: "#A8502F", Dark: "#D08770"}, // terracotta
	{Light: "#2B7A70", Dark: "#6FB3A8"}, // teal
	{Light: "#9A4B68", Dark: "#C98BA0"}, // rose
	{Light: "#56657A", Dark: "#9AA7B8"}, // slate
}

// tagPalette gives each tag of a profile a color, in the order the tags first
// appear. The same tag has the same color in every row, and tags only share
// a color once there are more tags than colors.
func tagPalette(servers []config.Server) map[string]lipgloss.AdaptiveColor {
	palette := map[string]lipgloss.AdaptiveColor{}
	for _, s := range servers {
		for _, tag := range s.Tags {
			if _, ok := palette[tag]; !ok {
				palette[tag] = tagColors[len(palette)%len(tagColors)]
			}
		}
	}
	return palette
}

var (
	textStyle   = lipgloss.NewStyle().Foreground(colorText)
	boldStyle   = textStyle.Bold(true)
	mutedStyle  = lipgloss.NewStyle().Foreground(colorMuted)
	faintStyle  = lipgloss.NewStyle().Foreground(colorFaint)
	accentStyle = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	goodStyle   = lipgloss.NewStyle().Foreground(colorGood)
	badStyle    = lipgloss.NewStyle().Foreground(colorBad)
	labelStyle  = mutedStyle

	// The selected row is the only thing with a background.
	selectedStyle = lipgloss.NewStyle().Background(colorSelBg).Foreground(colorText)
)
