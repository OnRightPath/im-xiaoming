// Command learning-eval runs a fixed engineering suite or summarizes an
// explicitly supplied, de-identified follow-up study. It never opens user logs.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
)

func main() {
	path := flag.String("study", "", "read a blinded follow-up dataset instead of running engineering checks")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if *path == "" {
		results, ok := runChecks()
		if err := enc.Encode(map[string]any{"engineering": results, "checksPassed": ok, "study": "not_supplied"}); err != nil || !ok {
			os.Exit(1)
		}
		return
	}
	report, err := readStudy(*path)
	if err == nil {
		err = enc.Encode(report)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

func readStudy(path string) (studyReport, error) {
	f, err := os.Open(path)
	if err != nil {
		return studyReport{}, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var study Study
	if err := dec.Decode(&study); err != nil {
		return studyReport{}, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return studyReport{}, fmt.Errorf("expected a single study")
	}
	return study.summarize()
}
