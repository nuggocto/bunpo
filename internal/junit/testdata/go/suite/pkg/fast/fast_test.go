package fast

import (
	"strings"
	"testing"
)

func TestAdds(t *testing.T) {
	if 1+1 != 2 {
		t.Fatal("1 + 1 != 2")
	}
}

func TestUpcases(t *testing.T) {
	if strings.ToUpper("hi") != "HI" {
		t.Fatal("upcase failed")
	}
}
