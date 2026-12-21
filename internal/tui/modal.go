package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/virtpriv/node/internal/theme"
)

// ModalSpec describes a centered floating confirmation dialog composited over
// the active screen via Lip Gloss v2 Compositor/Layer.
type ModalSpec struct {
	Title        string
	Body         string
	ConfirmLabel string
	CancelLabel  string
	Danger       bool
	FocusConfirm bool
}

// modalProvider is implemented by screens that display a floating modal dialog.
type modalProvider interface {
	ActiveModal() *ModalSpec
	HandleModalAction(confirm bool) (Screen, tea.Cmd)
	ToggleModalFocus(confirm bool)
}

func modalBindings() []key.Binding {
	return []key.Binding{
		bind(theme.KeyLeft+theme.KeyRight, "choose", "left", "right"),
		bind(theme.KeyEnter, "select", "enter"),
		bind("y", "confirm", "y"),
		bind("n/esc", "cancel", "n", "esc"),
	}
}

// renderModalLayer builds a floating dialog layer centered within the frame
// and registers high-Z hit targets for its Cancel/Confirm buttons and backdrop.
func renderModalLayer(
	spec *ModalSpec,
	frameW, frameH, offsetX, offsetY int,
	hits *hitMap,
) *lipgloss.Layer {
	if spec == nil {
		return nil
	}
	modalW := min(max(frameW-16, 40), 58)
	innerW := modalW - 6 // 2 border + 4 horizontal padding

	titleStyle := theme.Header
	borderStyle := theme.ModalBorder
	if spec.Danger {
		titleStyle = theme.Warning
		borderStyle = theme.ModalDanger
	}

	cancelLabel := spec.CancelLabel
	if cancelLabel == "" {
		cancelLabel = "Cancel"
	}
	confirmLabel := spec.ConfirmLabel
	if confirmLabel == "" {
		confirmLabel = "Confirm"
	}

	cancelStyle := theme.BtnNormal
	if !spec.FocusConfirm {
		cancelStyle = theme.BtnFocused
	}
	confirmStyle := theme.BtnNormal
	if spec.Danger {
		confirmStyle = theme.BtnDanger
	}
	if spec.FocusConfirm {
		if spec.Danger {
			confirmStyle = theme.BtnDangerFocused
		} else {
			confirmStyle = theme.BtnFocused
		}
	}

	cancelBtn := cancelStyle.Render(cancelLabel)
	confirmBtn := confirmStyle.Render(confirmLabel)
	const gap = "  "
	btnRow := cancelBtn + gap + confirmBtn
	btnRowW := lipgloss.Width(btnRow)
	btnPadLeft := max(0, innerW-btnRowW)
	alignedButtons := strings.Repeat(" ", btnPadLeft) + btnRow

	bodyWrapped := lipgloss.NewStyle().
		Foreground(theme.ColorText).
		Width(innerW).
		Render(spec.Body)

	content := strings.Join([]string{
		titleStyle.Render(spec.Title),
		"",
		bodyWrapped,
		"",
		alignedButtons,
	}, "\n")

	box := borderStyle.Width(modalW).Render(content)
	boxW := lipgloss.Width(box)
	boxH := lipgloss.Height(box)

	localX := max(0, (frameW-boxW)/2)
	localY := max(0, (frameH-boxH)/2)

	// Backdrop absorbs clicks outside the modal so underlying controls cannot
	// fire while a confirmation dialog is open.
	hits.Add(5, hitModalBackdrop, 0, "", offsetX, offsetY, frameW, frameH)

	// Register exact hit boxes for Cancel and Confirm buttons inside the modal.
	// ModalBorder has 1 top border + 1 top padding; buttons sit on the last
	// content line (boxH - 1 bottom border - 1 bottom padding - 1 = boxH - 3).
	btnY := offsetY + localY + boxH - 3
	btnStartX := offsetX + localX + 1 + 2 + btnPadLeft // border(1) + padding(2) + right-align pad
	cancelW := lipgloss.Width(cancelBtn)
	confirmW := lipgloss.Width(confirmBtn)
	hits.Add(10, hitModalCancel, 0, "", btnStartX, btnY, cancelW, 1)
	hits.Add(10, hitModalConfirm, 1, "", btnStartX+cancelW+len(gap), btnY, confirmW, 1)

	return lipgloss.NewLayer(box).X(localX).Y(localY).Z(10).ID("modal")
}
