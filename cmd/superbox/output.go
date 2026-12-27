package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/render"
)

type choice struct {
	value   string
	allowed []string
}

func (c *choice) String() string { return c.value }
func (c *choice) Type() string   { return "string" }

func (c *choice) Set(value string) error {
	if !slices.Contains(c.allowed, value) {
		return errors.New("use " + strings.Join(c.allowed, ", "))
	}
	c.value = value
	return nil
}

func outputFlag(cmd *cobra.Command, formats ...string) *choice {
	c := &choice{formats[0], formats}
	cmd.Flags().VarP(c, "output", "o", "output format: "+strings.Join(formats, ", "))
	complete(cmd, "output", formats...)
	return c
}

func writeReport(w io.Writer, format, name string, report *v1alpha1.Report) error {
	switch format {
	case "text":
		return render.Text(w, name, report)
	case "svg":
		return render.SVG(w, name, report)
	case "json":
		return writeJSON(w, report)
	default:
		return fmt.Errorf("unknown output format %q", format)
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func complete(cmd *cobra.Command, flag string, values ...string) {
	_ = cmd.RegisterFlagCompletionFunc(flag, cobra.FixedCompletions(values, cobra.ShellCompDirectiveNoFileComp))
}

func wallNames(walls []v1alpha1.Wall) []string {
	names := make([]string, len(walls))
	for i, w := range walls {
		names[i] = string(w)
	}
	return names
}

func parseWalls(names []string) ([]v1alpha1.Wall, error) {
	walls := make([]v1alpha1.Wall, len(names))
	for i, name := range names {
		walls[i] = v1alpha1.Wall(name)
		if !slices.Contains(v1alpha1.Walls, walls[i]) {
			return nil, fmt.Errorf("unknown wall %q: use %s", name, joinWalls(v1alpha1.Walls))
		}
	}
	return walls, nil
}

func joinWalls(walls []v1alpha1.Wall) string { return strings.Join(wallNames(walls), ", ") }
