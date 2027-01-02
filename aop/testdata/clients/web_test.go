package clients_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"example.org/aopclients/probe"
	"github.com/gin-gonic/gin"
	"github.com/go-resty/resty/v2"
	"github.com/hyperf/hf/aop"
	"github.com/labstack/echo/v4"
)

var (
	_ = aop.Weave((*gin.RouterGroup).GET, aop.WithAspect(aop.Func(probe.Trace)))
	_ = aop.Weave((*gin.Engine).ServeHTTP, aop.WithAspect(aop.Func(probe.Trace)))
	_ = aop.Weave((*gin.Context).JSON, aop.WithAspect(aop.Func(probe.BumpStatus)))

	_ = aop.Weave((*echo.Echo).ServeHTTP, aop.WithAspect(aop.Func(probe.Trace)))
	// Echo's concrete *context type is unexported; Match().In() weaves it directly.
	_ = aop.Weave(
		aop.Match("context.JSON").In("github.com/labstack/echo/v4"),
		aop.WithAspect(aop.Func(probe.BumpStatus)),
	)

	_ = aop.Weave((*resty.Client).R, aop.WithAspect(aop.Func(probe.Trace)))
	_ = aop.Weave((*resty.Request).Execute, aop.WithRequireError(), aop.WithAspect(aop.Func(probe.RewriteURL)))
)

func TestGin(t *testing.T) {
	expectCalls(t, "GET", "ServeHTTP", "JSON")
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/ping", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"msg": "pong"})
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ping", nil))
	wantStatus := http.StatusOK
	if *mode == "woven" {
		wantStatus = http.StatusCreated
	}
	if rec.Code != wantStatus || !strings.Contains(rec.Body.String(), `"pong"`) {
		t.Fatalf("gin response = %d %q, want %d", rec.Code, rec.Body.String(), wantStatus)
	}
}

func TestEcho(t *testing.T) {
	expectCalls(t, "ServeHTTP", "JSON")
	e := echo.New()
	e.GET("/ping", func(c echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"msg": "pong"})
	})
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ping", nil))
	wantStatus := http.StatusOK
	if *mode == "woven" {
		wantStatus = http.StatusCreated
	}
	if rec.Code != wantStatus || !strings.Contains(rec.Body.String(), `"pong"`) {
		t.Fatalf("echo response = %d %q, want %d", rec.Code, rec.Body.String(), wantStatus)
	}
}

func TestResty(t *testing.T) {
	expectCalls(t, "R", "Execute")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.URL.RawQuery))
	}))
	defer srv.Close()

	resp, err := resty.New().R().Get(srv.URL + "/check")
	if err != nil {
		t.Fatal(err)
	}
	want := ""
	if *mode == "woven" {
		want = "woven=1"
	}
	if got := resp.String(); got != want {
		t.Fatalf("resty query = %q, want %q", got, want)
	}
}
