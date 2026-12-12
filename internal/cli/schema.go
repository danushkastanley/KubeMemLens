package cli

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/danushkastanley/kube-memlens/internal/output"
	"github.com/danushkastanley/kube-memlens/schemas"
)

// newSchemaCommand prints the JSON Schemas this binary was built with. It
// reads nothing from a cluster.
func newSchemaCommand() *cobra.Command {
	var version int
	cmd := &cobra.Command{
		Use:   "schema [kind]",
		Short: "List the JSON Schemas for structured output, or print one",
		Long: "List the JSON Schema (draft 2020-12) published for each output document kind and data schema version, " +
			"or print the schema for one kind. " + schemas.Envelope + " is the envelope every document is written in. " +
			"The schemas are the ones this binary was built with; nothing is read from a cluster.",
		Example: "  kubectl memlens schema\n  kubectl memlens schema TriageReport\n  kubectl memlens schema Explanation --schema-version 6",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 {
				return schemaUsage("schema takes one kind, or none to list them")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			versionSet := cmd.Flags().Changed("schema-version")
			if len(args) == 0 {
				if versionSet {
					return schemaUsage("--schema-version needs a kind, for example: kubectl memlens schema Explanation --schema-version 6")
				}
				return listSchemas(cmd)
			}
			return printSchema(cmd, args[0], version, versionSet)
		},
	}
	cmd.Flags().IntVar(&version, "schema-version", 0, "data schema version to print; the highest published for the kind when not set")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &output.ExitError{Code: output.ExitUsage, Err: err}
	})
	return cmd
}

func schemaUsage(format string, args ...any) error {
	return &output.ExitError{Code: output.ExitUsage, Err: output.InvalidArgument(format, args...)}
}

func listSchemas(cmd *cobra.Command) error {
	table := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "KIND\tSCHEMA VERSION\tFILE")
	for _, entry := range schemas.List() {
		fmt.Fprintf(table, "%s\t%d\t%s\n", entry.Kind, entry.SchemaVersion, entry.File)
	}
	return table.Flush()
}

func printSchema(cmd *cobra.Command, kind string, version int, versionSet bool) error {
	if !versionSet {
		latest, found := schemas.Latest(kind)
		if !found {
			return schemaUsage("no schema is published for that kind; run `kubectl memlens schema` to list the kinds")
		}
		version = latest
	}
	content, found := schemas.Read(kind, version)
	if !found {
		return schemaUsage("no schema is published for that kind and data schema version; run `kubectl memlens schema` to list them")
	}
	_, err := cmd.OutOrStdout().Write(content)
	return err
}
