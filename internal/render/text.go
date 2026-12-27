package render

import (
	"fmt"
	"io"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

var (
	title = lipgloss.NewStyle().Bold(true)
	faint = lipgloss.NewStyle().Faint(true)
	good  = lipgloss.NewStyle().Foreground(lipgloss.Green)
	bad   = lipgloss.NewStyle().Foreground(lipgloss.Red).Bold(true)
	doubt = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
)

var claim = map[v1alpha1.Wall]string{
	v1alpha1.WallNetwork: "reaches only what it may",
	v1alpha1.WallKernel:  "has a kernel of its own",
	v1alpha1.WallFiles:   "mounts nothing from the host",
	v1alpha1.WallKeys:    "holds no credentials",
}

// Clean disarms text from the cluster. Names, paths and addresses were chosen by whoever created
// the box, others may edit a BoxReport, and either could steer a terminal.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return unicode.ReplacementChar
	}, s)
}

func Text(w io.Writer, name string, r *v1alpha1.Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n\n", title.Render(Clean(name)), faint.Render("kernel: "+Clean(string(r.Kernel))+"   revision: "+Clean(short(r.Revision))))
	for _, wall := range r.Walls {
		label := title.Render(string(wall.Wall))
		if wall.Status == v1alpha1.StatusProved {
			label = title.Width(9).Render(string(wall.Wall)) + faint.Render(claim[wall.Wall])
		}
		fmt.Fprintf(&b, "%s %s\n", statusStyle(wall.Status).Width(10).Render(string(wall.Status)), label)
		for _, reason := range wall.Reasons {
			fmt.Fprintf(&b, "%s- %s\n", strings.Repeat(" ", 11), Clean(reason))
		}
	}

	if len(r.Checks) > 0 {
		t := table.New().
			Border(lipgloss.HiddenBorder()).BorderTop(false).BorderBottom(false).BorderLeft(false).BorderRight(false).BorderHeader(false).BorderColumn(false).
			Headers("CHECK", "RESULT", "FROM THE BOX", "FROM OUTSIDE").
			StyleFunc(func(row, col int) lipgloss.Style {
				style := lipgloss.NewStyle().PaddingRight(3)
				switch {
				case row == table.HeaderRow:
					return style.Faint(true)
				case col == 1:
					return checkStyle(r.Checks[row].Result).PaddingRight(3)
				default:
					return style
				}
			})
		for _, c := range r.Checks {
			t.Row(Clean(c.Name), Clean(string(c.Result)), Clean(c.Box), Clean(c.Control))
		}
		fmt.Fprintf(&b, "\n%s\n", t.Render())
	}

	_, err := lipgloss.Fprint(w, b.String())
	return err
}

func statusStyle(s v1alpha1.Status) lipgloss.Style {
	switch s {
	case v1alpha1.StatusProved:
		return good
	case v1alpha1.StatusBroken:
		return bad
	default:
		return doubt
	}
}

func checkStyle(c v1alpha1.CheckResult) lipgloss.Style {
	switch c {
	case v1alpha1.CheckBlocked:
		return good
	case v1alpha1.CheckLeaked:
		return bad
	default:
		return doubt
	}
}

func short(revision string) string {
	const keep = len("sha256:") + 12
	if len(revision) > keep {
		return revision[:keep]
	}
	return revision
}
