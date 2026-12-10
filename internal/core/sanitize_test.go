package core

import (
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
	if got := cleanText(bin); !strings.HasPrefix(got, "\u2039binary data") {
		t.Errorf("%q", got)
	}
	mixed := "e7Y\xd1\xff3\xfe\xfe\\u0012W!\\\"\x91(1&4\xaa\\u0003_\xe2^<:\xf0x\xb1\\u0000Tz^\\u000e\x00S\\u0011"
	if got := cleanText(mixed); !strings.HasPrefix(got, "\u2039binary data") {
		t.Errorf("%q", got)
	}
	if got := cleanText("one bad \xff byte in a long enough ordinary line of text"); strings.Contains(got, "binary") || !strings.Contains(got, "\ufffd") {
		t.Errorf("%q", got)
	}
}
