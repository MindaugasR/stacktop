package apache

import "github.com/MindaugasR/stacktop/internal/weblog"

// The LogFormat language is shared with LiteSpeed, which logs the same way.
const (
	combinedTemplate = weblog.CombinedTemplate
	commonTemplate   = weblog.CommonTemplate
)

type logFormat = weblog.LogFormat

var compileFormat = weblog.CompileFormat
