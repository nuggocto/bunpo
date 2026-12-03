package slow

import (
	"testing"
	"time"
)

func TestWaits(t *testing.T) {
	time.Sleep(150 * time.Millisecond)
}
