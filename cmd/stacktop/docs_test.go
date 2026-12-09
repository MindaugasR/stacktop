package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/MindaugasR/stacktop/internal/config"
	"github.com/MindaugasR/stacktop/internal/core"
)

var yamlBlock = regexp.MustCompile("(?s)```yaml\n(.*?)```")

// Every yaml example in the docs and examples must be a config stacktop accepts
// and may only name widgets that exist, so documentation cannot rot.
func TestDocsAndExamplesAreValidConfig(t *testing.T) {
	reg, err := core.DefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	check := func(where, src string) {
		c, err := config.Parse([]byte(src))
		if err != nil {
			t.Errorf("%s: %v\n%s", where, err, src)
			return
		}
		var refs []string
		for _, p := range c.Pages {
			for _, r := range p.Rows {
				refs = append(refs, r.Widgets...)
			}
		}
		for _, z := range c.Zoom {
			for _, p := range z.ResolvedPages("x") {
				for _, r := range p.Rows {
					refs = append(refs, r.Widgets...)
				}
			}
		}
		for _, ref := range refs {
			id, _, err := config.ParseWidgetRef(ref)
			if err != nil {
				t.Errorf("%s: %v", where, err)
			} else if _, ok := reg.Widget(id); !ok {
				t.Errorf("%s: unknown widget %q", where, id)
			}
		}
	}
	files, _ := filepath.Glob("../../docs/*.md")
	more, _ := filepath.Glob("../../docs/modules/*.md")
	files = append(files, more...)
	files = append(files, "../../README.md")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, m := range yamlBlock.FindAllStringSubmatch(string(b), -1) {
			check(filepath.Base(f)+"#"+string(rune('1'+i)), m[1])
		}
	}
	ex, _ := filepath.Glob("../../examples/*.yaml")
	for _, f := range ex {
		b, _ := os.ReadFile(f)
		check(filepath.Base(f), string(b))
		if _, err := config.Load(config.LoadOptions{ExplicitPath: f}); err != nil {
			t.Errorf("%s does not load: %v", filepath.Base(f), err)
		}
	}
	if len(ex) < 5 {
		t.Errorf("examples/ has only %d files", len(ex))
	}
}

func TestWidgetsDocListsEveryWidget(t *testing.T) {
	reg, _ := core.DefaultRegistry()
	b, err := os.ReadFile("../../docs/widgets.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range reg.WidgetIDs() {
		if !strings.Contains(string(b), "| `"+id+"` |") {
			t.Errorf("docs/widgets.md does not list %s", id)
		}
	}
}

var mdLink = regexp.MustCompile(`\]\(([^)#\s]+)(#[^)]*)?\)`)

// Relative links and images in the markdown must point at files that exist.
func TestDocLinksResolve(t *testing.T) {
	files, _ := filepath.Glob("../../docs/*.md")
	more, _ := filepath.Glob("../../docs/modules/*.md")
	files = append(append(files, more...), "../../README.md")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range mdLink.FindAllStringSubmatch(string(b), -1) {
			target := m[1]
			if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
				continue
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(f), target)); err != nil {
				t.Errorf("%s links to %s, which does not exist", filepath.Base(f), target)
			}
		}
	}
}
