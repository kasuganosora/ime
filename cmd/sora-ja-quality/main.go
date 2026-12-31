// Command sora-ja-quality evaluates a compiled Sora Japanese pack against the
// frozen quality-gate sample and prints per-group decoder/visible-list metrics.
// It is an offline QA tool; it is not part of the input runtime.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/kasuganosora/ime/tools/jaquality"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "sora-ja-quality:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("sora-ja-quality", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	data := fs.String("data", "", "compiled pack directory containing manifest.json")
	datasetPath := fs.String("dataset", "", "quality dataset JSON (default: embedded frozen set)")
	jsonOut := fs.Bool("json", false, "print the JSON report")
	gate := fs.Bool("gate", false, "exit non-zero when the holdout gate fails")
	visibleMax := fs.Int("visible-max", 32, "visible candidate budget for the fallback-aware list")
	params := fs.String("params", "", "JSON object overriding effective decoder parameters")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *data == "" {
		return fmt.Errorf("-data is required")
	}
	var (
		ds    *jaquality.Dataset
		dsSHA string
		err   error
	)
	if *datasetPath == "" {
		ds, dsSHA, err = jaquality.DefaultDataset()
	} else {
		ds, dsSHA, err = jaquality.LoadDatasetFile(*datasetPath)
	}
	if err != nil {
		return err
	}
	res, err := jaquality.LoadResources(*data)
	if err != nil {
		return err
	}
	overrides, err := jaquality.ParseParamOverrides(*params)
	if err != nil {
		return err
	}
	report, err := jaquality.EvaluatePackage(ds, dsSHA, res, overrides, *visibleMax, jaquality.DefaultGateThresholds)
	if err != nil {
		return err
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else {
		fmt.Print(report.Text())
	}
	if *gate && !report.Gate.Passed {
		return fmt.Errorf("holdout quality gate not met")
	}
	return nil
}
