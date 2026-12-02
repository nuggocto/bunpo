package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/nuggocto/bunpo/internal/manifest"
)

func cmdVerify(args []string, stdin io.Reader, _ io.Writer, con *console, _ func(string) string) error {
	fs := newFlags("verify", "verify [--dir DIR] < tests.txt", con)
	dir := fs.String("dir", defaultDir, "directory holding every machine's manifest")

	if err := fs.parse(args); err != nil {
		return err
	}

	if fs.NArg() > 0 {
		return fs.fail("unexpected argument %q; the full test list comes on stdin", fs.Arg(0))
	}

	inv, err := readInventory(stdin)
	if err != nil {
		return err
	}

	root, err := openDir(*dir, false)
	if err != nil {
		return err
	}
	defer root.Close()

	manifests, err := readManifests(root)
	if err != nil {
		return err
	}

	if problems := manifest.Verify(manifests, inv.IDs()); len(problems) > 0 {
		return checkFailed("assignment check failed:\n  - %s", strings.Join(problems, "\n  - "))
	}

	if manifests[0].RunID != "" {
		con.success("assignment verified", "%d tests across %d machines, each assigned exactly once, all split from the same input and timings (run %s, digest %s…)",
			inv.Len(), len(manifests), formatRunIDInfo(manifests[0].RunID), manifests[0].Digest[:12])
	} else {
		con.success("assignment verified", "%d tests across %d machines, each assigned exactly once, all split from the same input and timings (digest %s…)",
			inv.Len(), len(manifests), manifests[0].Digest[:12])
	}
	con.info("this checks what each machine was asked to run, not what ran; check each runner's result and report separately")
	return nil
}

func readManifests(root *os.Root) ([]manifest.Manifest, error) {
	indexes, err := indexedFiles(root, "manifest-")
	if err != nil {
		return nil, err
	}

	manifests := make([]manifest.Manifest, 0, len(indexes))
	for _, i := range indexes {
		data, _, err := readFile(root, manifestName(i), manifest.MaxFileBytes)
		if err != nil {
			return nil, err
		}

		m, err := manifest.DecodeManifest(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", manifestName(i), err)
		}

		if m.Index != i {
			return nil, fmt.Errorf("%s is for machine %d", manifestName(i), m.Index)
		}

		manifests = append(manifests, m)
	}

	return manifests, nil
}
