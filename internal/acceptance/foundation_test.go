package acceptance_test

import (
	"io"
	"os"
	"reflect"
	"testing"

	"github.com/hyperf/hf/codec/json"
	"github.com/hyperf/hf/logger"
	"github.com/hyperf/hf/macroable"
	"github.com/hyperf/hf/stringable"
)

func TestFoundationReference(t *testing.T) {
	raw, err := os.ReadFile("testdata/foundation-php.json")
	if err != nil {
		t.Fatal(err)
	}
	type Receipt struct {
		ID     string  `json:"id"`
		Amount string  `json:"amount"`
		Extra  *string `json:"extra"`
	}
	type reference struct {
		Same, Separate                bool
		Original, Title, Macro, Camel string
		Length                        int
		Receipt                       Receipt
		Cast                          int `json:"integer_from_string"`
	}
	php, err := json.Decode[reference](raw)
	if err != nil {
		t.Fatal(err)
	}
	f, err := logger.New(map[string]logger.Channel{"main": {Writer: io.Discard}, "audit": {Writer: io.Discard}})
	if err != nil {
		t.Fatal(err)
	}
	orders, e1 := f.Get("orders", "main")
	again, e2 := f.Get("orders", "main")
	audit, e3 := f.Get("orders", "audit")
	if e1 != nil || e2 != nil || e3 != nil || !php.Same || !php.Separate || orders != again || orders == audit {
		t.Fatal("channel identity")
	}
	s := stringable.Value(" 订单-A42 ")
	var r macroable.Registry[stringable.Value, string, string]
	if err = r.Register("tagged", func(v stringable.Value, prefix string) (string, error) {
		return prefix + ":" + v.Trim().After("-").String(), nil
	}); err != nil {
		t.Fatal(err)
	}
	tag, err := r.Call("tagged", s, "receipt")
	if err != nil || tag != php.Macro || s.String() != php.Original || s.Trim().Length() != php.Length || s.Trim().Before("-").String() != php.Title || stringable.Value("order_line-item").Camel().String() != php.Camel {
		t.Fatal("string or macro", tag, err)
	}
	data, err := json.Encode(Receipt{ID: "9007199254740993", Amount: "10.00"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := json.Decode[Receipt](data)
	if err != nil || !reflect.DeepEqual(v, php.Receipt) {
		t.Fatal(v, err)
	}
	if _, err = json.Decode[int]([]byte(`"42"`)); err == nil || php.Cast != 42 {
		t.Fatal("expected PHP scalar cast difference")
	}
	t.Log("logger identity, Unicode, bound macro and JSON agree. PHP scalar cast accepted, typed Go JSON rejected")
}
