package skips_test

import "testing"

func TestPasses(t *testing.T) {}

func TestIsSkipped(t *testing.T) {
	t.Skip("skipped on purpose")
}
