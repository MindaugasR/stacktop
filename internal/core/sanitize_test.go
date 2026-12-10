package core

import (
	"strconv"
	"strings"
	"testing"
)

func TestCleanText(t *testing.T) {
	if got := cleanText("plain text — with ünïcode"); got != "plain text — with ünïcode" {
		t.Errorf("%q", got)
	}
	if got := cleanText("a\tb"); got != "a b" {
		t.Errorf("%q", got)
	}
	if got := cleanText("red \x1b[31mtext\x1b[0m here, nothing else is wrong with it"); strings.ContainsRune(got, 0x1b) || !strings.Contains(got, "text") {
		t.Errorf("%q", got)
	}
	bin := "\x1f\x8b\x08\x00\xd1\x9a\xff\xfe\x01\x02\x03\x04\x05garbage"
	if got := cleanText(bin); got != "\u2039binary data, "+strconv.Itoa(len(bin))+" bytes\u203a" {
		t.Errorf("%q", got)
	}
	mixed := "e7Y\xd1\xff3\xfe\xfe\\u0012W!\\\"\x91(1&4\xaa\\u0003_\xe2^<:\xf0x\xb1\\u0000Tz^\\u000e\x00S\\u0011"
	if got := cleanText(mixed); !strings.HasPrefix(got, "e7Y \u2039binary data") {
		t.Errorf("%q", got)
	}
	// json-encoded gzip inside a normal log line: the readable start stays
	gz := `[2026-12-10 08:29:01] testing.DEBUG: Response {"httpCode":200,"data":{"content":"\u001f\xef\xbf\xbd\b\u0000\u0000\u0000\u0000\u0000\u0000\u0003SMo\u0010\u0017\u0001\u0002\u0003"}}`
	if got := cleanText(gz); !strings.HasPrefix(got, `[2026-12-10 08:29:01] testing.DEBUG: Response {"httpCode":200,"data":{"content":"`) || !strings.Contains(got, "binary data") {
		t.Errorf("%q", got)
	}
	// the application already turned the bad bytes into U+FFFD: still garbage
	rep := `[2026-12-10 08:31:24] testing.DEBUG: Response {"httpCode":200,"data":{"content":"\u001f\ufffd\b\u0000\u0000\u0000\u0000\u0003SMo\ufffd0\u0010\ufffd\ufffd+\u0001c\ufffdM\ufffd(\ufffdZ\ufffdR\u0005\ufffd\ufffd&tU\u0010\ufffdh\ufffd?\u0015"}}`
	rep = strings.NewReplacer(`\ufffd`, "\xef\xbf\xbd").Replace(rep) // the real character, as the application wrote it
	if got := cleanText(rep); !strings.Contains(got, "binary data") || strings.Contains(got, "\u0003SMo") {
		t.Errorf("%q", got)
	}
	if got := cleanText(`one \u0000 escape in an otherwise normal and fairly long line of text that goes on`); strings.Contains(got, "binary") {
		t.Errorf("%q", got)
	}
	if got := cleanText("one bad \xff byte in a long enough ordinary line of text"); strings.Contains(got, "binary") || !strings.Contains(got, "\ufffd") {
		t.Errorf("%q", got)
	}
}
