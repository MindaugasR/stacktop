package logs

import (
	"regexp"
	"strings"

	"github.com/MindaugasR/stacktop/pkg/module"
)

var (
	// Laravel/Monolog: [2026-01-02 03:04:05] production.ERROR: message
	laravelRe = regexp.MustCompile(`^\[\d{4}-\d{2}-\d{2}[ T][^\]]*\]\s+\w+\.([A-Za-z]+):`)
	// Anything else: the earliest level-looking word wins ("sshd: error: ...",
	// "PHP Fatal error: ...", "[warn] ...").
	wordRe = regexp.MustCompile(`(?i)\b(fatal|critical|crit|emerg|emergency|alert|panic|error|err|warning|warn|notice|info|debug)\b`)
)

var wordLevels = map[string]module.Level{
	"fatal": module.LevelError, "critical": module.LevelError, "crit": module.LevelError,
	"emerg": module.LevelError, "emergency": module.LevelError, "alert": module.LevelError,
	"panic": module.LevelError, "error": module.LevelError, "err": module.LevelError,
	"warning": module.LevelWarn, "warn": module.LevelWarn,
	"notice": module.LevelInfo, "info": module.LevelInfo,
	"debug": module.LevelDebug,
}

// DetectLevel guesses the log level of a line, or LevelUnknown.
func DetectLevel(line string) module.Level {
	if m := laravelRe.FindStringSubmatch(line); m != nil {
		if l, ok := wordLevels[strings.ToLower(m[1])]; ok {
			return l
		}
	}
	if m := wordRe.FindString(line); m != "" {
		return wordLevels[strings.ToLower(m)]
	}
	return module.LevelUnknown
}
