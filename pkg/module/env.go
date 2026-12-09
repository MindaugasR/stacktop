package module

import "io/fs"

// DetectEnv is the only window Detect has onto the machine. Keeping it an
// interface makes detectors testable with fixtures.
type DetectEnv interface {
	// ReadFile reads an absolute path.
	ReadFile(path string) ([]byte, error)
	// Stat stats an absolute path.
	Stat(path string) (fs.FileInfo, error)
	// Glob matches an absolute pattern.
	Glob(pattern string) ([]string, error)
	// Processes returns the command names of running processes (/proc/*/comm).
	Processes() []string
	// Getenv returns an environment variable.
	Getenv(key string) string
}
