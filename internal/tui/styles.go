package tui

import "github.com/charmbracelet/lipgloss"

// ── Colour palette (WhatsApp dark theme) ─────────────────────────────────────

var (
	clrGreen    = lipgloss.Color("#25D366")
	clrPanel    = lipgloss.Color("#111B21")
	clrBorder   = lipgloss.Color("#2A3942")
	clrText     = lipgloss.Color("#E9EDEF")
	clrMuted    = lipgloss.Color("#8696A0")
	clrMyBg     = lipgloss.Color("#005C4B")
	clrTheirBg  = lipgloss.Color("#202C33")
	clrHeaderBg = lipgloss.Color("#202C33")
	clrUnread   = lipgloss.Color("#00A884")
	clrDeleted  = lipgloss.Color("#F15C6D")
	clrSelBg    = lipgloss.Color("#2A3942")
	clrDateBg   = lipgloss.Color("#182229")
)

// senderColors tint group members' names, like WhatsApp does.
var senderColors = []lipgloss.Color{
	"#53BDEB", "#FF8F6B", "#A5B337", "#E26AB6", "#FFD279", "#7F66FF", "#25D366", "#FC9775",
}

// ── Lipgloss styles ───────────────────────────────────────────────────────────

var (
	sActive = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(clrGreen)

	sIdle = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(clrBorder)

	sHeader = lipgloss.NewStyle().
		Background(clrHeaderBg).
		Foreground(clrMuted)

	sUnread = lipgloss.NewStyle().
		Foreground(lipgloss.Color("#111B21")).
		Background(clrUnread).
		Bold(true)

	sKey = lipgloss.NewStyle().
		Foreground(clrText).
		Bold(true)

	sSender = lipgloss.NewStyle().
		Bold(true).
		Foreground(clrGreen)

	sTime = lipgloss.NewStyle().
		Foreground(clrMuted)

	sMyMsg = lipgloss.NewStyle().
		Background(clrMyBg).
		Foreground(clrText).
		PaddingLeft(1).
		PaddingRight(1)

	sTheirMsg = lipgloss.NewStyle().
			Background(clrTheirBg).
			Foreground(clrText).
			PaddingLeft(1).
			PaddingRight(1)

	sStatus = lipgloss.NewStyle().
		Foreground(clrMuted)

	sMuted = lipgloss.NewStyle().
		Foreground(clrMuted).
		Italic(true)

	sAccent = lipgloss.NewStyle().
		Foreground(clrGreen)

	sDivider = lipgloss.NewStyle().
			Foreground(clrBorder)

	sDateBadge = lipgloss.NewStyle().
			Foreground(clrMuted).
			Background(clrDateBg).
			Bold(true)

	sDeletedTag = lipgloss.NewStyle().
			Foreground(clrDeleted).
			Bold(true)

	sQuote = lipgloss.NewStyle().
		Foreground(clrMuted).
		Italic(true)

	sEditLabel = lipgloss.NewStyle().
			Foreground(clrMuted).
			Italic(true)

	sEditOld = lipgloss.NewStyle().
			Foreground(clrMuted).
			Strikethrough(true).
			PaddingLeft(1).
			PaddingRight(1)
)
