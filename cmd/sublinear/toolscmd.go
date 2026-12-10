package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/Nagato-Yuzuru/sublinear/internal/proxy"
)

func toolsCommand() *cobra.Command {
	var s settings
	cmd := &cobra.Command{
		Use:   "tools --app NAME",
		Short: "List Linear's tools and whether sublinear offers them",
		Long: "Connect to Linear as the app and list every tool its MCP server offers, with sublinear's decision.\n\n" +
			"An unreviewed tool is hidden until it gets a decision: in the catalog (internal/config/catalog.go)\n" +
			"for every installation, or in the config file's [tools] rules for this machine.\n" +
			"Unreviewed tools are listed first, with Linear's description.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			src, err := s.source()
			if err != nil {
				return err
			}
			self := &mcp.Implementation{Name: "sublinear", Version: buildVersion()}
			return listTools(cmd.Context(), connector(src, dialer(self)), cmd.OutOrStdout())
		},
	}
	s.register(cmd)
	return cmd
}

// decision is what sublinear does with one upstream tool, in the order listTools shows them.
type decision int

const (
	unreviewed decision = iota
	exposed
	hidden
)

func (d decision) String() string {
	return [...]string{"unreviewed", "exposed", "hidden"}[d]
}

// listTools connects and writes one line per upstream tool.
func listTools(ctx context.Context, connect proxy.Connect, w io.Writer) error {
	up, err := connect(ctx)
	if err != nil {
		return err //nolint:wrapcheck // the connector names the failure and the fix
	}
	defer func() { _ = up.Session.Close() }() //nolint:errcheck // the listing is complete or already failed

	type row struct {
		decision decision
		tool     *mcp.Tool
	}
	var rows []row
	for tool, err := range up.Session.Tools(ctx, nil) {
		if err != nil {
			return fmt.Errorf("list tools: %w", err)
		}
		d := hidden
		switch {
		case !up.Reviewed(tool.Name):
			d = unreviewed
		case up.Expose(tool.Name):
			d = exposed
		}
		rows = append(rows, row{decision: d, tool: tool})
	}
	slices.SortStableFunc(rows, func(a, b row) int { return cmp.Compare(a.decision, b.decision) })

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "DECISION\tTOOL\tREAD-ONLY\tDESCRIPTION") //nolint:errcheck // Flush reports write errors
	for _, r := range rows {
		readOnly := r.tool.Annotations != nil && r.tool.Annotations.ReadOnlyHint
		description := ""
		if r.decision == unreviewed {
			description, _, _ = strings.Cut(strings.TrimSpace(r.tool.Description), "\n")
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%t\t%s\n", r.decision, r.tool.Name, readOnly, description) //nolint:errcheck // Flush reports write errors
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write listing: %w", err)
	}
	return nil
}
