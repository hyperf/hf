package view_test

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/hyperf/hf/carbon"
	"github.com/hyperf/hf/constants"
	"github.com/hyperf/hf/rpn"
	"github.com/hyperf/hf/translation"
	"github.com/hyperf/hf/view/blade"
)

func TestHyperfPresentation(t *testing.T) {
	home := os.Getenv("HYPERF_PHP_HOME")
	if home == "" {
		t.Skip("set HYPERF_PHP_HOME to run the Hyperf 3.2.9 reference")
	}
	cmd := exec.Command(filepath.Join(home, "bin", "php"), "../php/m6-presentation.php")
	cmd.Env = append(cmd.Environ(), "TMPDIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("PHP reference: %v %s", err, out)
	}
	var want map[string]string
	if err = json.Unmarshal(out, &want); err != nil {
		t.Fatalf("decode PHP: %v %s", err, out)
	}
	t.Logf("Hyperf 3.2.9 %s", out)

	var start carbon.Time
	if err = json.Unmarshal([]byte(`"2025-02-01T01:02:03.123456+08:00"`), &start); err != nil {
		t.Fatal(err)
	}
	alias := start
	next := start.AddDays(1)
	codes := constants.New(map[int]string{20: "order.paid"}, "")
	tr := translation.New("en", map[string]map[string]string{"en": {
		"order.paid":  ":Name paid :amount",
		"order.items": "{0} empty|{1} one|[2,*] :count items",
		"order.state": "paid",
	}, "zh": {"order.state": "已付款"}})
	total, err := rpn.Calculate("[0] 3 / 3 *", map[string]string{"0": "-1"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	renderer, err := blade.New(map[string]string{
		"order": `<p>@if($paid){{ $name }}@else unpaid @endif</p>`,
		"link":  `<a href="{{ $url }}">link</a>`,
	})
	if err != nil {
		t.Fatal(err)
	}
	html, err := renderer.Render("order", map[string]any{"paid": true, "name": "<Ada & Ben>"})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := rpn.Calculate("[0]", map[string]string{"0": "-1"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	link, err := renderer.Render("link", map[string]string{"url": "legacy:order-1"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{
		"initial": start, "tomorrow": next, "message": codes.Key(20), "unknown": codes.Key(999),
		"translation": tr.Get("fr", codes.Key(20), map[string]string{"name": "ada", "amount": "10"}),
		"items":       tr.Choice("en", "order.items", 3, nil), "total": total, "view": html,
		"alias": alias, "region": tr.Get("zh_TW", "order.state", nil), "binding": binding, "link": link,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err = json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	for _, diff := range []struct{ key, php, goValue string }{
		{"alias", "2025-02-01T17:02:03.123456Z", "2025-01-31T17:02:03.123456Z"},
		{"region", "paid", "已付款"},
		{"binding", "[0]", "-1.00"},
		{"link", `<a href="legacy:order-1">link</a>`, `<a href="#ZgotmplZ">link</a>`},
	} {
		if want[diff.key] != diff.php || got[diff.key] != diff.goValue {
			t.Fatalf("%s: unexpected PHP %q Go %q", diff.key, want[diff.key], got[diff.key])
		}
		t.Logf("asserted delta %s: PHP %q Go %q", diff.key, diff.php, diff.goValue)
		delete(want, diff.key)
		delete(got, diff.key)
	}
	if len(got) != 8 || !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	t.Logf("matched %d fields including explicit unknown fallback, arithmetic scale and escaped HTML", len(got))
}
