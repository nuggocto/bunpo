//go:build ignore

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
)

func main() {
	started, done := map[string]bool{}, map[string]string{}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var ev struct {
			Action, Package, Test, Output string
			Elapsed                       float64
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.Action == "output" || ev.Action == "build-output" {
			_, _ = os.Stdout.WriteString(ev.Output)
		}
		if ev.Package == "" || ev.Test != "" {
			continue
		}
		switch ev.Action {
		case "start":
			started[ev.Package] = true
		case "pass":
			done[ev.Package] = fmt.Sprintf("%d", max(0, int64(math.Round(ev.Elapsed*1000))))
		case "fail":
			done[ev.Package] = "-"
		}
	}
	for pkg := range started {
		if _, ok := done[pkg]; !ok {
			os.Exit(1)
		}
	}
	if sc.Err() != nil || len(done) == 0 || len(os.Args) != 2 {
		os.Exit(1)
	}
	var b strings.Builder
	for _, pkg := range slices.Sorted(maps.Keys(done)) {
		fmt.Fprintf(&b, "%s %s\n", pkg, done[pkg])
	}
	tmp := os.Args[1] + ".tmp"
	if os.WriteFile(tmp, []byte(b.String()), 0o644) != nil || os.Rename(tmp, os.Args[1]) != nil {
		os.Exit(1)
	}
}
