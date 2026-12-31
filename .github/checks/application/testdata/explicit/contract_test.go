package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"example.org/demo/modules/contract"
	"example.org/demo/wired"
	"github.com/hyperf/hf/hftest"
	"github.com/hyperf/hf/openapi"
)

func TestPreviewContract(t *testing.T) {
	t.Setenv("HF_ENV", "test")
	t.Setenv("HF_CONFIG_DIR", "config")
	client := hftest.New(t, wired.Build)
	// The expected document is maintained independently of Operation.
	want, err := os.ReadFile("testdata/preview.openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.Call(t.Context(), "catalog schema")
	if err != nil || !bytes.Equal([]byte(got), bytes.TrimSpace(want)) {
		t.Fatalf("OpenAPI drift: %v\n%s", err, got)
	}
	for _, tc := range []struct {
		body, media string
		status      int
	}{
		{`{"title":"茶"}`, "application/json", 200},
		{`{}`, "application/json", 422},
		{`{"title":" "}`, "application/json", 422},
		{`{`, "application/json", 400},
		{`{"title":"` + strings.Repeat("x", 16385) + `"}`, "application/json", 413},
		{`{}`, "text/plain", 415},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/products/SK-42/preview", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.media)
		rec := client.Do(r)
		hftest.AssertStatus(t, rec, tc.status)
		if tc.status == 200 {
			var reply map[string]string
			if json.Unmarshal(rec.Body.Bytes(), &reply) != nil || len(reply) != 2 || reply["sku"] != "SK-42" || reply["title"] != "茶" {
				t.Fatalf("unexpected response: %s", rec.Body)
			}
		}
	}
	// Both typos must be rejected, even when the generated JSON would parse.
	for _, mutate := range []func(*openapi.Operation){
		func(op *openapi.Operation) { op.Body.Required = []string{"absent"} },
		func(op *openapi.Operation) { op.Path = "/products/{sku}/{sku}" },
	} {
		op := contract.Operation()
		mutate(&op)
		if _, err := openapi.Generate("catalog", "1.0.0", op); err == nil {
			t.Fatal("invalid schema accepted")
		}
	}
}
