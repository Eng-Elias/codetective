package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var version = "dev"

func main() {
	if err := rootCmd().Execute(); err != nil {
		os.Exit(2)
	}
}

func rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "codetective",
		Short: "Open-source AI code review — scanners + agents, one report",
	}
	root.AddCommand(scanCmd(), initCmd(), versionCmd())
	return root
}

func scanCmd() *cobra.Command {
	var base, head, format string
	var fullScan bool
	cmd := &cobra.Command{
		Use:   "scan [path]",
		Short: "Scan a repo: scanners -> normalize -> dedup -> report",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// TODO(v0.2 r2-r6): wire runners -> sarif normalize -> dedup ->
			// diff scope -> report -> exit code (0/1/2)
			fmt.Fprintln(os.Stderr, "scan not implemented yet (v0.2 scaffold)")
			return nil
		},
	}
	cmd.Flags().StringVar(&base, "base", "", "base ref for diff scoping")
	cmd.Flags().StringVar(&head, "head", "HEAD", "head ref for diff scoping")
	cmd.Flags().BoolVar(&fullScan, "full-scan", false, "ignore diff scoping")
	cmd.Flags().StringVar(&format, "format", "markdown", "output: markdown|json|sarif")
	return cmd
}

func initCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Write a starter codetective.yaml",
		RunE: func(cmd *cobra.Command, args []string) error {
			// TODO(v0.2 r5): write annotated starter config / TUI wizard
			fmt.Fprintln(os.Stderr, "init not implemented yet (v0.2 scaffold)")
			return nil
		},
	}
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println("codetective", version)
		},
	}
}
