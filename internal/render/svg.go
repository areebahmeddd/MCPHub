package render

import (
	"io"
	"text/template"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
)

const (
	minHeight  = 360
	lineHeight = 21
	// What fits beside the drawing at the sizes in the style sheet.
	maxName   = 38
	maxReason = 74
)

// The sides of the drawing are one shape, turned around its center.
var sides = []struct {
	Wall   v1alpha1.Wall
	Angle  int
	DX, DY int
	Anchor string
}{
	{v1alpha1.WallNetwork, 0, 0, -1, "middle"},
	{v1alpha1.WallKernel, 90, 1, 0, "start"},
	{v1alpha1.WallFiles, 180, 0, 1, "middle"},
	{v1alpha1.WallKeys, 270, -1, 0, "end"},
}

func SVG(w io.Writer, name string, r *v1alpha1.Report) error {
	type side struct {
		Wall          v1alpha1.Wall
		Status        v1alpha1.Status
		Angle, LX, LY int
		Anchor        string
	}
	type line struct {
		Y    int
		Text string
	}
	type row struct {
		Rule, Y int
		Wall    v1alpha1.Wall
		Status  v1alpha1.Status
		Lines   []line
	}

	drawn := make([]side, 0, len(sides))
	for _, s := range sides {
		status := r.Status(s.Wall)
		distance := 98
		if status == v1alpha1.StatusBroken {
			distance = 130
		}
		drawn = append(drawn, side{s.Wall, status, s.Angle, s.DX * distance, s.DY*(distance+4) + 5, s.Anchor})
	}

	var rows []row
	proved, y := 0, 76
	for _, wall := range r.Walls {
		out := row{Rule: y, Y: y + 30, Wall: wall.Wall, Status: wall.Status}
		reasons := wall.Reasons
		if wall.Status == v1alpha1.StatusProved {
			proved++
			reasons = []string{claim[wall.Wall]}
		}
		y = out.Y
		for _, reason := range reasons {
			y += lineHeight
			out.Lines = append(out.Lines, line{y, clip(reason, maxReason)})
		}
		y += 18
		rows = append(rows, out)
	}

	height := max(y+14, minHeight)
	return svgTemplate.Execute(w, map[string]any{
		"Name":   clip(name, maxName),
		"Kernel": Clean(string(r.Kernel)),
		"Height": height,
		"Inner":  height - 1,
		"Middle": height / 2,
		"Sides":  drawn,
		"Rows":   rows,
		"Proved": proved,
	})
}

func clip(s string, limit int) string {
	runes := []rune(Clean(s))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit-1]) + "…"
}

// The html function escapes text for XML as well.
var svgTemplate = template.Must(template.New("svg").Parse(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 960 {{.Height}}" role="img" aria-labelledby="t">
<title id="t">X-ray of {{.Name | html}}: {{range $i, $s := .Sides}}{{if $i}}, {{end}}{{$s.Wall}} {{$s.Status}}{{end}}</title>
<style>
svg{color:#0b0d12}
text{font:14px system-ui,"Segoe UI",sans-serif;fill:currentColor}
.card{fill:#fff;stroke:#d5dbe8}.rule{stroke:#e6eaf2}.box{fill:#f4f6fb}
.h{font-size:15px;font-weight:600}.name{font-size:19px;font-weight:600}.dim{color:#56607a}
.wall{stroke:currentColor;stroke-width:7;stroke-linecap:round;fill:none}
.out{stroke:currentColor;stroke-width:2.5;stroke-linecap:round;stroke-linejoin:round;fill:none}
.pill{fill:currentColor;fill-opacity:.1}.tag{font-size:13px;font-weight:600}
.proved{color:#1240e0}.unproved{color:#8a5d00}.broken{color:#c8102e}
@media (prefers-color-scheme:dark){svg{color:#eef1fb}.card{fill:#0d111c;stroke:#283049}.rule{stroke:#1e2539}.box{fill:#141a2a}.dim{color:#9aa5c0}.pill{fill-opacity:.16}.proved{color:#8aa4ff}.unproved{color:#e3b341}.broken{color:#ff7a88}}
</style>
<rect class="card" x=".5" y=".5" width="959" height="{{.Inner}}" rx="12"/>
<g transform="translate(182 {{.Middle}})">
<rect class="box" x="-80" y="-80" width="160" height="160"/>
{{- /* A broken side has a gap, with an arrow going out through it. */}}
{{range .Sides}}<g class="{{.Status}}"><g transform="rotate({{.Angle}})">
{{- if eq .Status "broken"}}<path class="wall" d="M-80 -80H-28M28 -80H80"/><path class="out" d="M0 -64V-112M-7 -105L0 -112L7 -105"/>
{{- else}}<path class="wall" d="M-80 -80H80"{{if eq .Status "unproved"}} stroke-dasharray="1 15.9"{{end}}/>{{end}}</g>
<text class="h" x="{{.LX}}" y="{{.LY}}" text-anchor="{{.Anchor}}">{{.Wall}}</text></g>
{{end}}<text class="h" y="-2" text-anchor="middle">agent</text>
<text class="dim" y="17" text-anchor="middle">{{.Kernel | html}} kernel</text>
</g>
<text class="name" x="390" y="48">{{.Name | html}}</text>
<text class="dim" x="928" y="48" text-anchor="end">{{.Proved}} of {{len .Rows}} walls proved</text>
{{range .Rows}}<path class="rule" d="M390 {{.Rule}}H928"/>
<text class="h" x="390" y="{{.Y}}">{{.Wall}}</text>
<g class="{{.Status}}" transform="translate(848 {{.Y}})"><rect class="pill" y="-17" width="80" height="24" rx="12"/><text class="tag" x="40" text-anchor="middle">{{.Status}}</text></g>
{{range .Lines}}<text class="dim" x="390" y="{{.Y}}">{{.Text | html}}</text>
{{end}}{{end}}</svg>
`))
