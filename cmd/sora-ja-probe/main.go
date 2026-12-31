// Command sora-ja-probe is a minimal diagnostics entry for a compiled Sora
// Japanese pack. It prints decoder candidates, costs and segmentations without
// involving the Chinese session or any desktop integration.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/kasuganosora/ime/core/japanese"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "sora-ja-probe:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("sora-ja-probe", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	data := fs.String("data", "", "compiled pack directory containing manifest.json")
	kana := fs.String("kana", "", "kana reading to convert")
	limit := fs.Int("limit", 8, "maximum candidates to print")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *data == "" || *kana == "" {
		return fmt.Errorf("-data and -kana are required")
	}
	if *limit <= 0 {
		return fmt.Errorf("-limit must be positive")
	}
	rt, err := japanese.LoadRuntime(*data)
	if err != nil {
		return err
	}
	cands := rt.Convert(*kana)
	fmt.Printf("pack=%s kana=%s candidates=%d\n", rt.PackID(), *kana, len(cands))
	for i, c := range cands {
		if i >= *limit {
			break
		}
		fmt.Printf("%d\tsurface=%s\tcost=%d\tsegments=%d\n", i+1, c.Surface, c.Cost, len(c.Segments))
		for j, seg := range c.Segments {
			flags := make([]string, 0, 2)
			if seg.Unlisted {
				flags = append(flags, "unlisted")
			}
			if seg.SpellingCorrection {
				flags = append(flags, "spelling-corrected")
			}
			flagText := ""
			if len(flags) > 0 {
				flagText = " flags=" + strings.Join(flags, ",")
			}
			fmt.Printf("    [%d] surface=%s reading=%s cost=%d lid=%d rid=%d kind=%d%s\n",
				j, seg.Surface, seg.Reading, seg.Cost, seg.Lid, seg.Rid, seg.Kind, flagText)
		}
	}
	return nil
}
