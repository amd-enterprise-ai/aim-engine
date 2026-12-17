// MIT License
//
// Copyright (c) 2026 Advanced Micro Devices, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package bundle

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

type sourceStatusOutput struct {
	Name         string   `json:"name"`
	SourceURI    string   `json:"sourceUri"`
	Revision     string   `json:"revision"`
	Files        int      `json:"files"`
	PresentFiles int      `json:"presentFiles"`
	TotalBytes   int64    `json:"totalBytes"`
	PresentBytes int64    `json:"presentBytes"`
	PartialBytes int64    `json:"partialBytes"`
	Complete     bool     `json:"complete"`
	RequiredBy   []string `json:"requiredBy"`
}

type statusOutput struct {
	Sources    []sourceStatusOutput `json:"sources"`
	Unresolved []aimbundle.Issue    `json:"unresolved,omitempty"`
}

func newStatusCommand(f *cmdutil.Factory) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show which model sources of a bundle are complete",
		Long: `Show which model sources of a bundle are complete, by comparing the files in
its cache with the sizes in the lock file. Needs no network; run
"aimctl bundle verify" to check the content.`,
		Example: `  aimctl bundle status -C ./my-bundle
  aimctl bundle status -o json`,
		Args: NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b := Locate(cmd)
			lock, err := aimbundle.ReadLock(b.Dir)
			if err != nil {
				return err
			}
			statuses := make([]aimbundle.SourceStatus, 0, len(lock.Sources))
			for _, source := range lock.Sources {
				statuses = append(statuses, aimbundle.Status(b.Cache, source))
			}
			switch output {
			case "json":
				return printStatusJSON(statuses, lock.Unresolved)
			case "":
			default:
				return fmt.Errorf("unknown output format %q: use json, or leave it out for a table", output)
			}

			console := f.Console
			rows := make([][]string, 0, len(statuses))
			complete := 0
			var presentBytes int64
			for _, status := range statuses {
				if status.Complete() {
					complete++
				}
				presentBytes += status.PresentBytes
				rows = append(rows, []string{
					status.Source.Name(), shortRevision(status.Source.Revision),
					fmt.Sprintf("%d/%d", status.PresentFiles, len(status.Source.Files)),
					ui.FormatBytes(status.Source.TotalBytes), describeStatus(status),
				})
			}
			console.Table([]string{"MODEL SOURCE", "REVISION", "FILES", "SIZE", "STATE"}, rows)
			console.Fields(
				[2]string{"Complete", fmt.Sprintf("%d of %s", complete, ui.Count(len(statuses), "model source"))},
				[2]string{"In the bundle", fmt.Sprintf("%s of %s", ui.FormatBytes(presentBytes), ui.FormatBytes(totalBytes(lock.Sources)))},
			)
			printUnresolved(console, lock.Unresolved)
			if complete < len(statuses) {
				console.Hint("Download what is missing:", command(b, "fetch"))
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "output format: json")
	return cmd
}

func describeStatus(status aimbundle.SourceStatus) string {
	switch {
	case status.Complete():
		return ui.SuccessText("✓ complete")
	case status.PresentBytes+status.PartialBytes == 0:
		return ui.Muted("○ missing")
	default:
		done := float64(status.PresentBytes+status.PartialBytes) / float64(max(1, status.Source.TotalBytes))
		return ui.WarnText(fmt.Sprintf("◐ %.0f%%, %s left", done*100, ui.FormatBytes(status.MissingBytes())))
	}
}

func printStatusJSON(statuses []aimbundle.SourceStatus, unresolved []aimbundle.Issue) error {
	out := statusOutput{Sources: []sourceStatusOutput{}, Unresolved: unresolved}
	for _, status := range statuses {
		out.Sources = append(out.Sources, sourceStatusOutput{
			Name:         status.Source.Name(),
			SourceURI:    status.Source.SourceURI,
			Revision:     status.Source.Revision,
			Files:        len(status.Source.Files),
			PresentFiles: status.PresentFiles,
			TotalBytes:   status.Source.TotalBytes,
			PresentBytes: status.PresentBytes,
			PartialBytes: status.PartialBytes,
			Complete:     status.Complete(),
			RequiredBy:   status.Source.RequiredBy,
		})
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(out)
}
