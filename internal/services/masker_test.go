package services

import (
	"strings"
	"testing"
)

func TestMask(t *testing.T) {
	m := NewMasker()
	cases := []struct{ in, mustNot, must string }{
		{"connect mysql://root:hunter2@db:3306/app", "hunter2", "mysql://root:***@db"},
		{"Authorization: Bearer abcdef1234567890", "abcdef1234567890", "Authorization: ***"},
		{`"cookie": "session=abc123"`, "abc123", ""},
		{"GET /x?token=s3cr3t&a=1 HTTP/1.1", "s3cr3t", "a=1"},
		{"password=hunter2 user=bob", "hunter2", "user=bob"},
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N", "eyJhbGci", "***jwt***"},
		{"key sk_live_abcdefghijklmnop1234", "abcdefghijklmnop", ""},
		{"aws AKIAIOSFODNN7EXAMPLE here", "AKIAIOSFODNN7EXAMPLE", "here"},
		{"Bearer abcdefghijklmnop", "abcdefghijklmnop", "Bearer ***"},
	}
	for _, c := range cases {
		got := m.Mask(c.in)
		if strings.Contains(got, c.mustNot) {
			t.Errorf("Mask(%q) = %q still contains %q", c.in, got, c.mustNot)
		}
		if c.must != "" && !strings.Contains(got, c.must) {
			t.Errorf("Mask(%q) = %q lacks %q", c.in, got, c.must)
		}
	}
	if got := m.Mask("GET /index.html 200 12ms"); got != "GET /index.html 200 12ms" {
		t.Errorf("innocent text changed: %q", got)
	}
}

func TestMaskSQLLiterals(t *testing.T) {
	got := MaskSQLLiterals(`SELECT * FROM t1 WHERE name = 'bob\'s' AND id = 42 AND x > 3.5`)
	want := `SELECT * FROM t1 WHERE name = ? AND id = ? AND x > ?`
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func BenchmarkMask(b *testing.B) {
	m := NewMasker()
	line := `203.0.113.7 - - [10/Oct/2026:13:55:36 +0000] "GET /api/users?page=2 HTTP/1.1" 200 1532 "-" "Mozilla/5.0"`
	b.ReportAllocs()
	for b.Loop() {
		m.Mask(line)
	}
}
