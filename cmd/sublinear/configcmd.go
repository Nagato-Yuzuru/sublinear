package main

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Nagato-Yuzuru/sublinear/internal/config"
)

func configCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect the configuration",
	}
	cmd.AddCommand(configCheckCommand())
	return cmd
}

func configCheckCommand() *cobra.Command {
	var s settings
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Validate the configuration and print what it resolves to",
		Long: "Validate the configuration exactly as serve would load it, and print what it resolves to.\n" +
			"Run it after editing the config file: a session that starts with an invalid file offers no Linear tools.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			src, err := s.source()
			if err != nil {
				return err
			}
			cfg, err := config.Load(src)
			if err != nil {
				return err //nolint:wrapcheck // config.Load names the file and the failure
			}
			file := src.File
			if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) {
				file += " (absent; defaults apply)"
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "config:     %s\nupstream:   %s\ntoken file: %s\nclient id:  %s\ndeny:       %s\nallow:      %s\n",
				file, cfg.Upstream, cfg.TokenFile, cmp.Or(cfg.ClientID, "(none)"), list(cfg.Tools.Denials()), list(cfg.Tools.Allow))
			if err != nil {
				return fmt.Errorf("write report: %w", err)
			}
			return nil
		},
	}
	s.register(cmd)
	return cmd
}

func list(patterns []config.Pattern) string {
	if len(patterns) == 0 {
		return "(none)"
	}
	names := make([]string, len(patterns))
	for i, p := range patterns {
		names[i] = p.String()
	}
	return strings.Join(names, ", ")
}
