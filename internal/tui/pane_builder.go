package tui

import (
	"slices"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/charmbracelet/x/ansi"

	"github.com/virtpriv/node/internal/theme"
)

// paneBuilder constructs consistently-formatted content
// panes. Every pane: blank line → centered title →
// blank line → content → optional buttons.
type paneBuilder struct {
	w     int
	ctx   *ScreenContext
	lines []string
}

func newPane(w int) *paneBuilder {
	return &paneBuilder{w: w, lines: []string{""}}
}

func newPaneCtx(ctx *ScreenContext, w int) *paneBuilder {
	return &paneBuilder{w: w, ctx: ctx, lines: []string{""}}
}

func (p *paneBuilder) lineCount() int {
	if len(p.lines) == 0 {
		return 0
	}
	return strings.Count(strings.Join(p.lines, "\n"), "\n") + 1
}

func (p *paneBuilder) title(
	style lipgloss.Style, text string,
) *paneBuilder {
	p.lines = append(p.lines,
		centerPad(style.Render(text), p.w))
	p.lines = append(p.lines, "")
	return p
}

// screenHeader renders a left-aligned desktop-style view header with an
// optional 1-line dim subtitle and a subtle horizontal divider rule.
func (p *paneBuilder) screenHeader(title, subtitle string) *paneBuilder {
	p.lines = append(p.lines, " "+theme.Header.Render(title))
	if subtitle != "" {
		p.lines = append(p.lines, " "+theme.Dim.Render(ansi.Truncate(subtitle, max(16, p.w-2), "…")))
	}
	p.lines = append(p.lines, " "+theme.Rule.Render(strings.Repeat("─", max(1, p.w-2))))
	p.lines = append(p.lines, "")
	return p
}

// infoCard renders a rounded bordered card spanning the content width.
// If title is non-empty, a card header row with optional right-aligned badge
// is drawn at the top of the card.
func (p *paneBuilder) infoCard(
	title, right string, rows []string, borderStyle lipgloss.Style,
) *paneBuilder {
	boxW := max(p.w-2, 24)
	innerW := boxW - 2
	p.lines = append(p.lines, " "+borderStyle.Render("╭"+strings.Repeat("─", innerW)+"╮"))
	if title != "" {
		p.lines = append(p.lines, " "+borderStyle.Render("│")+cardHeaderLine(title, right, innerW)+borderStyle.Render("│"))
	}
	for _, r := range rows {
		p.lines = append(p.lines, " "+borderStyle.Render("│")+pad(clampLine(r, innerW), innerW)+borderStyle.Render("│"))
	}
	p.lines = append(p.lines, " "+borderStyle.Render("╰"+strings.Repeat("─", innerW)+"╯"))
	return p
}

// infoCardChip renders an infoCard whose right-aligned header element is a
// clickable chip and registers its hit region whenever the card is wide enough
// for cardHeaderLine to draw it.
func (p *paneBuilder) infoCardChip(
	title, chip string, chipIdx int, rows []string, borderStyle lipgloss.Style,
) *paneBuilder {
	cardY := p.lineCount()
	p.infoCard(title, chip, rows, borderStyle)
	if chip == "" || title == "" {
		return p
	}
	boxW := max(p.w-2, 24)
	innerW := boxW - 2
	leftW := lipgloss.Width(" " + theme.CardTitle.Render(title))
	cw := lipgloss.Width(chip)
	if innerW-leftW-(cw+1) >= 1 {
		cx := 2 + innerW - 1 - cw
		p.ctx.addContentHit(2, hitCardButton, chipIdx, "", cx, cardY+1, cw, 1)
	}
	return p
}

// renderStyledTable renders a Charm Lip Gloss v2 rounded table spanning the
// content width with wrapping cells, styled headers, row dividers, and row
// selection. It returns the rendered lines (prefixed with a 1-column left
// margin to align with infoCard) and the exact [startLine, endLine) range for
// each data row so mouse hit regions and viewport cursors stay aligned even
// when cells wrap onto multiple lines.
func renderStyledTable(
	headers []string, rows [][]string, w, selectedIdx int, focused bool,
) ([]string, [][2]int) {
	boxW := max(w-2, 24)
	borderStyle := theme.CardBorder
	if focused {
		borderStyle = theme.CardBorderFocus
	}

	safeRows := make([][]string, len(rows))
	for r, row := range rows {
		cp := make([]string, len(row))
		for c, cell := range row {
			val := theme.PlainText(cell)
			if c == 0 {
				if focused && r == selectedIdx {
					val = "▸ " + val
				} else {
					val = "  " + val
				}
			}
			cp[c] = val
		}
		safeRows[r] = cp
	}

	safeHeaders := make([]string, len(headers))
	for i, h := range headers {
		if i == 0 {
			safeHeaders[i] = "  " + theme.PlainText(h)
		} else {
			safeHeaders[i] = theme.PlainText(h)
		}
	}

	t := table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(borderStyle).
		BorderTop(true).
		BorderBottom(true).
		BorderLeft(true).
		BorderRight(true).
		BorderHeader(true).
		BorderColumn(true).
		BorderRow(true).
		Width(boxW).
		Wrap(true).
		Headers(safeHeaders...).
		Rows(safeRows...).
		StyleFunc(func(row, _ int) lipgloss.Style {
			if row == table.HeaderRow {
				return theme.TableHeader.Padding(0, 1)
			}
			if focused && row == selectedIdx {
				return theme.TableSelected.Padding(0, 1)
			}
			return theme.TableRow.Padding(0, 1)
		})

	raw := strings.Split(t.Render(), "\n")
	lines := make([]string, len(raw))
	for i, line := range raw {
		lines[i] = " " + line
	}

	// Parse [start, end) line ranges for each data row using the rounded border
	// glyphs (header separator '├', row separators '├', bottom border '╰').
	ranges := make([][2]int, 0, len(rows))
	if len(rows) > 0 {
		inBody := false
		rowStart := -1
		for i, line := range raw {
			plain := strings.TrimSpace(ansi.Strip(line))
			if strings.HasPrefix(plain, "├") {
				if !inBody {
					inBody = true
					rowStart = i + 1
				} else {
					if rowStart >= 0 && rowStart < i {
						ranges = append(ranges, [2]int{rowStart, i})
					}
					rowStart = i + 1
				}
			} else if strings.HasPrefix(plain, "╰") {
				if inBody && rowStart >= 0 && rowStart < i {
					ranges = append(ranges, [2]int{rowStart, i})
				}
				break
			}
		}
	}
	return lines, ranges
}

// wrapCardLines wraps text to fit inside an infoCard of inner width innerW,
// prefixing each line with a leading space and applying style.
func wrapCardLines(style lipgloss.Style, text string, innerW int) []string {
	wrapW := max(12, innerW-2)
	wrapped := ansi.Wrap(text, wrapW, "")
	raw := strings.Split(wrapped, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		out = append(out, " "+style.Render(line))
	}
	return out
}

// wrapMonoCardLines wraps long unbreakable strings (like SSH fingerprints or
// Tor onion addresses) into fixed-width monospace lines inside an infoCard.
func wrapMonoCardLines(text string, innerW int) []string {
	lineW := max(12, innerW-2)
	var out []string
	for len(text) > 0 {
		end := min(lineW, len(text))
		out = append(out, " "+theme.Mono.Render(text[:end]))
		text = text[end:]
	}
	return out
}

// kvGrid formats key-value pairs into aligned rows suitable for infoCard.
// Uses a 2-column layout when innerW >= 54 and falls back to 1 column on
// narrow panes.
func kvGrid(pairs [][2]string, innerW int) []string {
	if len(pairs) == 0 {
		return nil
	}
	if innerW < 54 {
		maxK := 0
		for _, kv := range pairs {
			if w := lipgloss.Width(kv[0]); w > maxK {
				maxK = w
			}
		}
		rows := make([]string, 0, len(pairs))
		for _, kv := range pairs {
			lbl := pad(kv[0], maxK+2)
			rows = append(rows, " "+theme.Label.Render(lbl)+theme.Value.Render(kv[1]))
		}
		return rows
	}

	colW := (innerW - 3) / 2
	leftMaxK, rightMaxK := 0, 0
	for i, kv := range pairs {
		w := lipgloss.Width(kv[0])
		if i%2 == 0 && w > leftMaxK {
			leftMaxK = w
		} else if i%2 == 1 && w > rightMaxK {
			rightMaxK = w
		}
	}
	rows := make([]string, 0, (len(pairs)+1)/2)
	for i := 0; i < len(pairs); i += 2 {
		l := pairs[i]
		lCell := theme.Label.Render(pad(l[0], leftMaxK+2)) + theme.Value.Render(l[1])
		lCell = clampLine(lCell, colW)
		if i+1 < len(pairs) {
			r := pairs[i+1]
			rCell := theme.Label.Render(pad(r[0], rightMaxK+2)) + theme.Value.Render(r[1])
			rCell = clampLine(rCell, colW)
			rows = append(rows, " "+lCell+" "+rCell)
		} else {
			rows = append(rows, " "+lCell)
		}
	}
	return rows
}

func (p *paneBuilder) blank() *paneBuilder {
	p.lines = append(p.lines, "")
	return p
}

func (p *paneBuilder) line(s string) *paneBuilder {
	p.lines = append(p.lines, s)
	return p
}

func (p *paneBuilder) field(
	label, value string,
) *paneBuilder {
	p.lines = append(p.lines,
		" "+theme.Label.Render(label)+
			theme.Value.Render(value))
	return p
}

func (p *paneBuilder) labelLine(
	label string,
) *paneBuilder {
	p.lines = append(p.lines,
		" "+theme.Label.Render(label))
	return p
}

func (p *paneBuilder) mono(text string) *paneBuilder {
	p.lines = append(p.lines,
		" "+theme.Mono.Render(text))
	return p
}

// monoWrap renders a long string across multiple lines,
// splitting at lineW characters per line. Used for key
// fingerprints and other long values.
func (p *paneBuilder) monoWrap(text string) *paneBuilder {
	lineW := p.w - 2
	if lineW < 16 {
		lineW = 16
	}
	for len(text) > 0 {
		end := lineW
		if end > len(text) {
			end = len(text)
		}
		p.mono(text[:end])
		text = text[end:]
	}
	return p
}

func (p *paneBuilder) dim(text string) *paneBuilder {
	p.lines = append(p.lines,
		" "+theme.Dim.Render(text))
	return p
}

func (p *paneBuilder) warn(text string) *paneBuilder {
	p.lines = append(p.lines,
		" "+theme.Warning.Render(text))
	return p
}

func (p *paneBuilder) warnWrap(
	text string,
) *paneBuilder {
	lineW := p.w - 2
	if lineW < 16 {
		lineW = 16
	}
	for len(text) > 0 {
		end := lineW
		if end > len(text) {
			end = len(text)
		}
		p.warn(text[:end])
		text = text[end:]
	}
	return p
}

// valueWrap renders prose at theme.Value style, breaking
// at word boundaries to fit the pane width. Use for
// long explanatory text on flow screens (e.g. confirm
// screens with paragraphs of warnings) instead of
// hand-wrapping with multiple p.line() calls.
func (p *paneBuilder) valueWrap(
	text string,
) *paneBuilder {
	return p.wrappedLines(text, theme.Value)
}

// dimWrap renders prose at theme.Dim style, breaking
// at word boundaries to fit the pane width.
func (p *paneBuilder) dimWrap(
	text string,
) *paneBuilder {
	return p.wrappedLines(text, theme.Dim)
}

// warnWrapWords wraps prose at theme.Warning style,
// breaking at word boundaries. Use for warning blocks
// that span multiple lines. (warnWrap above is
// character-based and used for long opaque tokens like
// error messages — this is for prose warnings.)
func (p *paneBuilder) warnWrapWords(
	text string,
) *paneBuilder {
	return p.wrappedLines(text, theme.Warning)
}

// wrappedLines is the shared word-wrap implementation
// for valueWrap and warnWrapWords. Splits text on
// whitespace and packs words into lines that fit
// within p.w - 2 columns. Empty lines in the input
// (double newlines) become blank pane lines.
func (p *paneBuilder) wrappedLines(
	text string, style lipgloss.Style,
) *paneBuilder {
	lineW := p.w - 3 // leading space + right margin
	if lineW < 16 {
		lineW = 16
	}
	// Honor explicit paragraph breaks in the input.
	paragraphs := strings.Split(text, "\n")
	for pi, para := range paragraphs {
		if pi > 0 {
			p.lines = append(p.lines, "")
		}
		if para == "" {
			continue
		}
		words := strings.Fields(para)
		var current string
		for _, w := range words {
			if current == "" {
				current = w
				continue
			}
			if len(current)+1+len(w) > lineW {
				p.lines = append(p.lines,
					" "+style.Render(current))
				current = w
				continue
			}
			current += " " + w
		}
		if current != "" {
			p.lines = append(p.lines,
				" "+style.Render(current))
		}
	}
	return p
}

func (p *paneBuilder) success(
	text string,
) *paneBuilder {
	p.lines = append(p.lines,
		" "+theme.Success.Render(text))
	return p
}

func (p *paneBuilder) input(
	label string, view string, focused bool,
) *paneBuilder {
	labelStyle := theme.Header
	marker := " "
	if focused {
		marker = theme.NavActive.Render("▸")
	}
	p.lines = append(p.lines,
		" "+labelStyle.Render(label))
	p.lines = append(p.lines,
		marker+" "+view)
	return p
}

func (p *paneBuilder) appendError(
	errMsg string,
) *paneBuilder {
	if errMsg != "" {
		p.lines = append(p.lines, "")
		p.warnWrap(errMsg)
	}
	return p
}

func (p *paneBuilder) render() string {
	return strings.Join(p.lines, "\n")
}

// fitText adds text as rows that fit the pane, broken between words. The
// text's own line breaks are kept and its empty lines dropped. A word longer
// than a row is split. Control characters other than line breaks become
// spaces, so command output inside an error cannot move the cursor or clear
// the screen. With maxRows above zero, at most that many rows are added and
// the last one ends with "…". It reports whether text was left out.
func (p *paneBuilder) fitText(
	style lipgloss.Style, text string, maxRows int,
) bool {
	width := max(p.w-2, 16)
	text = strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	var rows []string
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			rows = append(rows, strings.Split(ansi.Wrap(line, width, ""), "\n")...)
		}
	}
	cut := maxRows > 0 && len(rows) > maxRows
	if cut {
		rows = rows[:maxRows]
		rows[maxRows-1] = ansi.Truncate(rows[maxRows-1]+" …", width, "…")
	}
	for _, row := range rows {
		p.lines = append(p.lines, " "+style.Render(row))
	}
	return cut
}

// renderWithBottomButtons draws the content with the button row on the last
// of h rows. Rows are counted as drawn: one entry may hold several. Content
// that does not fit above the buttons loses its last rows, so the buttons
// are always visible.
func (p *paneBuilder) renderWithBottomButtons(
	labels []string, activeIdx int,
	focused bool, h int,
	disabled ...int,
) string {
	btnSample := renderButtons(labels, activeIdx, focused, p.w, disabled...)
	btnH := lipgloss.Height(btnSample)
	rows := strings.Split(strings.Join(p.lines, "\n"), "\n")
	room := max(h-btnH, 0)
	rows = rows[:min(len(rows), room)]
	for len(rows) < room {
		rows = append(rows, "")
	}
	btnLine := renderButtonsWithHits(
		p.ctx, len(rows), hitButton, "",
		labels, activeIdx, focused, p.w, disabled...)
	return strings.Join(append(rows, btnLine), "\n")
}

// ── Shared button renderer ───────────────────────────────

func renderButtons(
	labels []string, activeIdx int,
	focused bool, w int,
	disabled ...int,
) string {
	return renderButtonsWithHits(nil, 0, hitNone, "", labels, activeIdx, focused, w, disabled...)
}

func renderButtonsWithHits(
	ctx *ScreenContext, localY int, kind hitKind, arg string,
	labels []string, activeIdx int,
	focused bool, w int,
	disabled ...int,
) string {
	btnW := w - 2
	if btnW < 20 {
		btnW = 20
	}
	numBtns := len(labels)
	if numBtns == 0 {
		return ""
	}
	totalGap := (numBtns - 1) * 2
	perBtn := (btnW - totalGap) / numBtns
	if perBtn < 8 {
		perBtn = 8
	}

	// Buttons share the row equally. When that would wrap a label, each
	// button takes the width of its own label instead, if the row has room.
	widths := make([]int, numBtns)
	needed, wraps := totalGap, false
	for i, label := range labels {
		widths[i] = perBtn
		own := lipgloss.Width(label) + 2 // one column of padding each side
		needed += own
		wraps = wraps || own > perBtn
	}
	if wraps && needed <= btnW {
		spare := (btnW - needed) / numBtns
		for i, label := range labels {
			widths[i] = lipgloss.Width(label) + 2 + spare
		}
	}

	var parts []string
	curX := 1 // PaddingLeft(1)
	for i, label := range labels {
		isDisabled := slices.Contains(disabled, i)
		var rendered string
		if isDisabled {
			rendered = lipgloss.NewStyle().
				Foreground(theme.ColorGrayed).
				Background(theme.ColorSurface).
				Width(widths[i]).
				AlignHorizontal(lipgloss.Center).
				Render(label)
		} else if focused && activeIdx == i {
			rendered = theme.BtnFocused.
				Width(widths[i]).
				AlignHorizontal(lipgloss.Center).
				Render(label)
		} else {
			rendered = theme.BtnNormal.
				Width(widths[i]).
				AlignHorizontal(lipgloss.Center).
				Render(label)
		}
		btnVisW := lipgloss.Width(rendered)
		btnVisH := lipgloss.Height(rendered)
		if !isDisabled && kind != hitNone {
			ctx.addContentHit(2, kind, i, arg, curX, localY, btnVisW, btnVisH)
		}
		if i > 0 {
			parts = append(parts, lipgloss.NewStyle().PaddingLeft(2).Render(rendered))
		} else {
			parts = append(parts, rendered)
		}
		curX += btnVisW + 2
	}
	return lipgloss.NewStyle().PaddingLeft(1).Render(lipgloss.JoinHorizontal(lipgloss.Top, parts...))
}
