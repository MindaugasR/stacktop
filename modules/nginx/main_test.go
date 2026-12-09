package nginx

import (
	"os"
	"testing"
	"time"
)

// Fixtures and goldens are written in UTC; times render in the local zone.
func TestMain(m *testing.M) {
	time.Local = time.UTC
	os.Exit(m.Run())
}
