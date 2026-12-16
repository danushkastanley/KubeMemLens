package cli

import (
	"fmt"
	"strconv"
	"strings"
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
			"The schemas are the ones this binary was built with; nothing is read from a cluster.\n\n" +
			"Exit status:\n  0    the list or a schema was printed\n" +
			"  2    an unknown kind or version, a kind with several versions and no --schema-version, or an invalid argument or flag of this command",
		Example: "  kubectl memlens schema\n  kubectl memlens schema CollectorStatus\n  kubectl memlens schema TriageReport --schema-version 1",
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
	cmd.Flags().IntVar(&version, "schema-version", 0, "data schema version to print; needed when the kind has more than one")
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
		versions := schemas.Versions(kind)
		switch len(versions) {
		case 0:
			return schemaUsage("no schema is published for that kind; run `kubectl memlens schema` to list the kinds")
		case 1:
			version = versions[0]
		default:
			// The numbers are not one history: a kind can have one version
			// for deep evidence and another for restricted, so no version is
			// the right default.
			listed := make([]string, len(versions))
			for index, published := range versions {
				listed[index] = strconv.Itoa(published)
			}
			return schemaUsage("%s has data schema versions %s; choose the one your document carries in data.schemaVersion with --schema-version",
				kind, strings.Join(listed, ", "))
		}
	}
	content, found := schemas.Read(kind, version)
	if !found {
		return schemaUsage("no schema is published for that kind and data schema version; run `kubectl memlens schema` to list them")
	}
	_, err := cmd.OutOrStdout().Write(content)
	return err
}
