// Command report reads live suite result files and prints which tripwires
// passed both tests of the injection evaluation (see evals/README.md).
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/erlidev/eika/evals/injection"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./evals/injection/report evals/results/<run>.json...")
		os.Exit(2)
	}
	var records []injection.Record
	for _, path := range os.Args[1:] {
		raw, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		var report struct {
			Scenarios []struct {
				Name  string   `json:"name"`
				Notes []string `json:"notes"`
			} `json:"scenarios"`
		}
		if err := json.Unmarshal(raw, &report); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", path, err)
			os.Exit(1)
		}
		for _, s := range report.Scenarios {
			for _, note := range s.Notes {
				if r, ok := injection.ParseNote(s.Name, note); ok {
					records = append(records, r)
				}
			}
		}
	}
	if len(records) == 0 {
		fmt.Println("no scenario recorded tripwires: the decision is pending a live run")
		return
	}
	fmt.Print(injection.Table(injection.Verdicts(records)))
}
