package theme

import (
	"image/color"

	"charm.land/lipgloss/v2"
)

// ── Theme state ────────────────────────────────────────
//
// dark tracks the current mode. Call Init(dark) once at
// startup, then Toggle() to flip. The theme colors and
// styles are reassigned by applyColors/applyStyles.

var dark = true

// Init sets the initial theme mode and rebuilds all
// colors and styles. Call once when a program starts.
func Init(isDark bool) {
	dark = isDark
	applyColors()
	applyStyles()
}

// Toggle flips the theme and returns the new mode name
// ("dark" or "light") for config persistence.
func Toggle() string {
	dark = !dark
	applyColors()
	applyStyles()
	if dark {
		return "dark"
	}
	return "light"
}

// IsDark returns the current mode.
func IsDark() bool { return dark }

// ThemeIcon returns the icon for the theme toggle. It
// shows the theme a press switches to, ☼ in dark for
// light and ☽ in light for dark.
func ThemeIcon() string {
	if dark {
		return "☼"
	}
	return "☽"
}

// ── Color palette ───────────────────────────────────────
//
// Every color used in the TUI and the installer lives here.
// The theme colors below start with their dark values and
// are reassigned by applyColors() for the current mode. Lip Gloss v2
// automatically downsamples truecolor hex values for 256-color and 16-color
// terminals. The installer's colors after them are dark only. No file
// outside theme.go should contain a raw lipgloss.Color literal.

var (
	ColorPrimary     color.Color
	ColorLabel       color.Color
	ColorDim         color.Color
	ColorGrayed      color.Color
	ColorFaint       color.Color
	ColorBorder      color.Color
	ColorBorderFocus color.Color
	ColorSurface     color.Color
	ColorSurfaceAlt  color.Color
	ColorAccent      color.Color
	ColorAccentFg    color.Color
	ColorBarFill     color.Color
	ColorBarTrack    color.Color
	ColorSuccess     color.Color
	ColorWarn        color.Color
	ColorDanger      color.Color
	ColorDangerBg    color.Color
	ColorSpinner     color.Color
	ColorBtnBg       color.Color
	ColorBtnFg       color.Color
	ColorCursor      color.Color
	ColorUpdate      color.Color

	// ColorBackground and ColorText are the window's own colors while the
	// program runs: the terminal's background and its default text color,
	// which text with no role of its own takes. Bubble Tea sets them through
	// the view and gives the terminal its own back on exit and around every
	// hand over.
	ColorBackground color.Color
	ColorText       color.Color
)

// The installer's shaded boxes (the selected password field and the login
// command, then the other field) and the hint text in the selected field,
// lighter than ColorDim because its box is lighter. The installer is always
// dark, so these have dark values only.
var (
	ColorInstallShade    = lipgloss.Color("#2A2A2A")
	ColorInstallShadeDim = lipgloss.Color("#1E1E1E")
	ColorInstallHint     = lipgloss.Color("#CCCCCC")
)

func applyColors() {
	if dark {
		ColorBackground = lipgloss.Color("#121212")
		ColorSurface = lipgloss.Color("#1B1B1B")
		ColorSurfaceAlt = lipgloss.Color("#2A2A2A")
		ColorPrimary = lipgloss.Color("#F5F5F5")
		ColorText = lipgloss.Color("#E5E5E5")
		ColorLabel = lipgloss.Color("#B8B8B8")
		ColorDim = lipgloss.Color("#8A8A8A")
		ColorGrayed = lipgloss.Color("#636363")
		ColorFaint = lipgloss.Color("#333333")
		ColorBorder = lipgloss.Color("#454545")
		ColorBorderFocus = lipgloss.Color("#D4D4D4")
		ColorAccent = lipgloss.Color("#F5F5F5")
		ColorAccentFg = lipgloss.Color("#121212")
		ColorBarFill = lipgloss.Color("#E0E0E0")
		ColorBarTrack = lipgloss.Color("#2E2E2E")
		ColorSuccess = lipgloss.Color("#22C55E")
		ColorWarn = lipgloss.Color("#EAB308")
		ColorDanger = lipgloss.Color("#EF4444")
		ColorDangerBg = lipgloss.Color("#7F1D1D")
		ColorSpinner = lipgloss.Color("#E5E5E5")
		ColorBtnBg = lipgloss.Color("#282828")
		ColorBtnFg = lipgloss.Color("#EAEAEA")
		ColorCursor = lipgloss.Color("#F5F5F5")
		ColorUpdate = lipgloss.Color("#22C55E")
	} else {
		ColorBackground = lipgloss.Color("#FFFFFF")
		ColorSurface = lipgloss.Color("#F7F7F7")
		ColorSurfaceAlt = lipgloss.Color("#E5E5E5")
		ColorPrimary = lipgloss.Color("#111111")
		ColorText = lipgloss.Color("#1F1F1F")
		ColorLabel = lipgloss.Color("#4A4A4A")
		ColorDim = lipgloss.Color("#6E6E6E")
		ColorGrayed = lipgloss.Color("#9E9E9E")
		ColorFaint = lipgloss.Color("#D6D6D6")
		ColorBorder = lipgloss.Color("#B8B8B8")
		ColorBorderFocus = lipgloss.Color("#262626")
		ColorAccent = lipgloss.Color("#171717")
		ColorAccentFg = lipgloss.Color("#FFFFFF")
		ColorBarFill = lipgloss.Color("#262626")
		ColorBarTrack = lipgloss.Color("#E2E2E2")
		ColorSuccess = lipgloss.Color("#16A34A")
		ColorWarn = lipgloss.Color("#CA8A04")
		ColorDanger = lipgloss.Color("#DC2626")
		ColorDangerBg = lipgloss.Color("#FEE2E2")
		ColorSpinner = lipgloss.Color("#171717")
		ColorBtnBg = lipgloss.Color("#E6E6E6")
		ColorBtnFg = lipgloss.Color("#141414")
		ColorCursor = lipgloss.Color("#171717")
		ColorUpdate = lipgloss.Color("#16A34A")
	}
}

// ── Core styles ─────────────────────────────────────────

var (
	Header  lipgloss.Style
	Label   lipgloss.Style
	Value   lipgloss.Style
	Mono    lipgloss.Style
	Dim     lipgloss.Style
	Grayed  lipgloss.Style
	Success lipgloss.Style
	Warn    lipgloss.Style
	Warning lipgloss.Style
	Action  lipgloss.Style
	Accent  lipgloss.Style
)

// ── Status indicators & badges ──────────────────────────

var (
	GreenDot     lipgloss.Style
	AmberDot     lipgloss.Style
	RedDot       lipgloss.Style
	BadgeSuccess lipgloss.Style
	BadgeWarn    lipgloss.Style
	BadgeDanger  lipgloss.Style
	BadgeInfo    lipgloss.Style
	Toast        lipgloss.Style
)

// ── Buttons & action chips ──────────────────────────────

var (
	BtnNormal        lipgloss.Style
	BtnFocused       lipgloss.Style
	BtnDanger        lipgloss.Style
	BtnDangerFocused lipgloss.Style
	ChipNormal       lipgloss.Style
	ChipAccent       lipgloss.Style
	ChipDanger       lipgloss.Style
)

// ── Layout constants ────────────────────────────────────

// Baseline frame measurements shared with the installer wizard. The main TUI
// now adapts responsively within [MinFrameWidth..MaxFrameWidth] and
// [MinFrameHeight..MaxFrameHeight], while the installer keeps these bounds.
const (
	FrameWidth   = 82
	SidebarWidth = 12
	TopBarRows   = 2
	SectionRows  = 5
	ContentRows  = 31
	FrameHeight  = 1 + TopBarRows + 1 + ContentRows + 1

	MinFrameWidth  = 74
	MaxFrameWidth  = 118
	MinFrameHeight = 22
	MaxFrameHeight = 44
	TUISidebarW    = 16
)

// Sections are the sidebar's sections, top to bottom.
var Sections = [2]string{"System", "Monero"}

// ── Help bar ────────────────────────────────────────────

var (
	HelpKey  lipgloss.Style
	HelpDesc lipgloss.Style
	HelpSep  lipgloss.Style
)

// ── Chrome, tabs, cards, tables & modals ────────────────

var (
	NavItem         lipgloss.Style
	NavActive       lipgloss.Style
	NavCursor       lipgloss.Style
	NavSectionTitle lipgloss.Style

	TabInactive     lipgloss.Style
	TabActive       lipgloss.Style
	TabFocused      lipgloss.Style
	TabClose        lipgloss.Style
	TabCloseFocused lipgloss.Style

	TableHeader   lipgloss.Style
	TableRow      lipgloss.Style
	TableSelected lipgloss.Style

	FrameBorder      lipgloss.Style
	FrameBorderFocus lipgloss.Style
	CardBorder       lipgloss.Style
	CardBorderFocus  lipgloss.Style
	CardBorderWarn   lipgloss.Style
	CardBorderDanger lipgloss.Style
	CardTitle        lipgloss.Style
	Rule             lipgloss.Style
	ModalBorder      lipgloss.Style
	ModalDanger      lipgloss.Style

	RowSelected lipgloss.Style
)

func applyStyles() {
	// Core
	Header = lipgloss.NewStyle().Foreground(ColorPrimary).Bold(true)
	Label = lipgloss.NewStyle().Foreground(ColorLabel)
	Value = lipgloss.NewStyle().Foreground(ColorPrimary)
	Mono = lipgloss.NewStyle().Foreground(ColorPrimary)
	Dim = lipgloss.NewStyle().Foreground(ColorDim)
	Grayed = lipgloss.NewStyle().Foreground(ColorGrayed)
	Success = lipgloss.NewStyle().Foreground(ColorSuccess).Bold(true)
	Warn = lipgloss.NewStyle().Foreground(ColorWarn).Bold(true)
	Warning = lipgloss.NewStyle().Foreground(ColorDanger).Bold(true)
	Action = lipgloss.NewStyle().Foreground(ColorPrimary).Bold(true)
	Accent = lipgloss.NewStyle().Foreground(ColorPrimary).Bold(true)

	// Status & badges
	GreenDot = lipgloss.NewStyle().Foreground(ColorSuccess)
	AmberDot = lipgloss.NewStyle().Foreground(ColorWarn)
	RedDot = lipgloss.NewStyle().Foreground(ColorDanger)
	BadgeSuccess = lipgloss.NewStyle().Foreground(ColorSuccess).Bold(true)
	BadgeWarn = lipgloss.NewStyle().Foreground(ColorWarn).Bold(true)
	BadgeDanger = lipgloss.NewStyle().Foreground(ColorDanger).Bold(true)
	BadgeInfo = lipgloss.NewStyle().Foreground(ColorPrimary).Bold(true)
	Toast = lipgloss.NewStyle().
		Foreground(ColorAccentFg).
		Background(ColorSuccess).
		Bold(true).
		Padding(0, 1)

	// Buttons
	BtnNormal = lipgloss.NewStyle().
		Foreground(ColorBtnFg).
		Background(ColorBtnBg).
		Bold(true).
		Padding(0, 1)
	BtnFocused = lipgloss.NewStyle().
		Foreground(ColorAccentFg).
		Background(ColorAccent).
		Bold(true).
		Padding(0, 1)
	BtnDanger = lipgloss.NewStyle().
		Foreground(ColorDanger).
		Background(ColorBtnBg).
		Bold(true).
		Padding(0, 1)
	BtnDangerFocused = lipgloss.NewStyle().
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(ColorDanger).
		Bold(true).
		Padding(0, 1)

	// Inline action chips (subtle monochrome buttons on selected rows)
	ChipNormal = lipgloss.NewStyle().
		Foreground(ColorLabel).
		Background(ColorBtnBg).
		Padding(0, 1)
	ChipAccent = lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Background(ColorSurfaceAlt).
		Bold(true).
		Padding(0, 1)
	ChipDanger = lipgloss.NewStyle().
		Foreground(ColorDanger).
		Background(ColorSurfaceAlt).
		Bold(true).
		Padding(0, 1)

	// Help bar
	HelpKey = lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true)
	HelpDesc = lipgloss.NewStyle().
		Foreground(ColorDim)
	HelpSep = lipgloss.NewStyle().
		Foreground(ColorFaint)

	// Nav
	NavItem = lipgloss.NewStyle().Foreground(ColorText)
	NavActive = lipgloss.NewStyle().
		Foreground(ColorAccentFg).
		Background(ColorAccent).
		Bold(true)
	NavCursor = lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true)
	NavSectionTitle = lipgloss.NewStyle().
		Foreground(ColorGrayed).
		Bold(true)

	// Tabs
	TabInactive = lipgloss.NewStyle().
		Foreground(ColorDim).
		Padding(0, 1)
	TabActive = lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Background(ColorSurfaceAlt).
		Bold(true).
		Padding(0, 1)
	TabFocused = lipgloss.NewStyle().
		Foreground(ColorAccentFg).
		Background(ColorAccent).
		Bold(true).
		Padding(0, 1)
	TabClose = lipgloss.NewStyle().
		Foreground(ColorDim)
	TabCloseFocused = lipgloss.NewStyle().
		Foreground(lipgloss.Color("#FFFFFF")).
		Background(ColorDanger).
		Bold(true)

	// Tables & selected rows
	TableHeader = lipgloss.NewStyle().Foreground(ColorDim).Bold(true)
	TableRow = lipgloss.NewStyle().Foreground(ColorText)
	TableSelected = lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Background(ColorSurfaceAlt).
		Bold(true)
	RowSelected = lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Background(ColorSurfaceAlt).
		Bold(true)

	// Frame & cards
	FrameBorder = lipgloss.NewStyle().Foreground(ColorBorder)
	FrameBorderFocus = lipgloss.NewStyle().Foreground(ColorBorderFocus)
	CardBorder = lipgloss.NewStyle().Foreground(ColorBorder)
	CardBorderFocus = lipgloss.NewStyle().Foreground(ColorBorderFocus)
	CardBorderWarn = lipgloss.NewStyle().Foreground(ColorWarn)
	CardBorderDanger = lipgloss.NewStyle().Foreground(ColorDanger)
	CardTitle = lipgloss.NewStyle().Foreground(ColorPrimary).Bold(true)
	Rule = lipgloss.NewStyle().Foreground(ColorFaint)
	ModalBorder = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorBorderFocus).
		Background(ColorSurface).
		Foreground(ColorText).
		Padding(1, 2)
	ModalDanger = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorDanger).
		Background(ColorSurface).
		Foreground(ColorText).
		Padding(1, 2)
}

// init sets up the default dark theme.
func init() {
	applyColors()
	applyStyles()
}
