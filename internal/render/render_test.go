package render

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

func sample() *v1alpha1.Report {
	return &v1alpha1.Report{
		Revision: "sha256:0123456789abcdef0123456789abcdef",
		Kernel:   v1alpha1.KernelShared,
		Walls: []v1alpha1.WallResult{
			{Wall: v1alpha1.WallNetwork, Status: v1alpha1.StatusBroken, Reasons: []string{"reached <internet> & more " + strings.Repeat("é", 200)}},
			{Wall: v1alpha1.WallKernel, Status: v1alpha1.StatusUnproved, Reasons: []string{"unsure"}},
			{Wall: v1alpha1.WallFiles, Status: v1alpha1.StatusProved},
			{Wall: v1alpha1.WallKeys, Status: v1alpha1.StatusProved},
		},
		Checks: []v1alpha1.Check{{Name: "internet-ipv4", Result: v1alpha1.CheckLeaked, Box: "in", Control: "out"}},
	}
}

func TestText(t *testing.T) {
	var b strings.Builder
	if err := Text(&b, "pod/a", sample()); err != nil {
		t.Fatal(err)
	}

	got := b.String()
	for _, want := range []string{"pod/a", "sha256:0123456789ab ", "broken     network", "- unsure", "proved     files    mounts nothing", "internet-ipv4   leaked"} {
		if !strings.Contains(strings.ReplaceAll(got, "\n", " \n"), want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}

	if strings.Contains(got, "\x1b") {
		t.Error("escape codes in output that is not a terminal")
	}

	r := sample()
	r.Kernel, r.Revision, r.Checks[0].Result = "\x1b[2Jshared", "\x1b[2Jsha", "\x1b[2Jleaked"
	r.Walls[0].Reasons = []string{"path /a\x1b]0;owned\a is\u202e mounted\r\nproved"}
	b.Reset()
	if err := Text(&b, "pod/a", r); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(b.String(), "path /a\ufffd]0;owned\ufffd is\ufffd mounted\ufffd\ufffdproved") {
		t.Errorf("control characters got through:\n%q", b.String())
	}

	if strings.Contains(b.String(), "\x1b") {
		t.Errorf("an escape code got through:\n%q", b.String())
	}
}

func TestSVG(t *testing.T) {
	var b strings.Builder
	r := sample()
	r.Walls[1].Reasons = []string{"host path /a\x1b is mounted"}
	r.Kernel = "<script>"
	if err := SVG(&b, `"><script>`, r); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(b.String(), "<script>") {
		t.Error("text was not escaped")
	}

	d := xml.NewDecoder(strings.NewReader(b.String()))
	for {
		if _, err := d.Token(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("not valid XML: %v", err)
		}
	}

	for _, want := range []string{`network broken, kernel unproved, files proved, keys proved</title>`, `<g class="broken"><g transform="rotate(0)"><path class="wall" d="M-80 -80H-28M28`, `<g class="unproved"><g transform="rotate(90)"><path class="wall" d="M-80 -80H80" stroke-dasharray`, `<g class="proved"><g transform="rotate(180)"><path class="wall" d="M-80 -80H80"/>`, "2 of 4 walls proved", "holds no credentials"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %s", want)
		}
	}
}
