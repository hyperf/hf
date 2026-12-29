#!/usr/bin/env bash
# Move a generated component into an independently versioned Go module.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
unset HF_HTTP_ADDR HF_HTTP_MAX_JSON_BYTES HF_SHUTDOWN_GRACE HF_ORDER_DIR HF_JOB_DIR
go version
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
go build -mod=readonly -o "$work/hf" ./src/cmd/hf
cd "$work"
export GOPROXY=off GONOPROXY=none GOMODCACHE="$work/empty"
./hf new app example.org/catalog
mv app moved
cd moved
../hf make component welcome
../hf explain 'component welcome' | grep -F 'binds example.org/catalog/modules/component_welcome.Renderer'
[[ $(go run -mod=readonly . component welcome 42) == welcome:42 ]]
mv modules/component_welcome ../greetings
../hf generate
cat >../greetings/go.mod <<'MOD'
module example.org/greetings

go 1.26.0

require github.com/hyperf/hf v0.0.0
MOD
cat >../greetings/fallback.go <<'GO'
package component_welcome
import "context"

type Fallback struct{}
func (*Fallback) Render(context.Context,*Invocation)(string,error){return "wrong provider",nil}

//hyperf:provide 999
func FallbackProvider()*Fallback{return &Fallback{}}
GO
go mod edit -require=example.org/greetings@v0.1.0 -replace=example.org/greetings=../greetings
(cd ../greetings && sha256sum *.go go.mod) >../checksums
../hf component add example.org/greetings
[[ $(../hf component list) == example.org/greetings ]]
../hf explain 'GET /components/welcome/{value}' >../graph
grep -F 'shared example.org/greetings.NewService' ../graph
grep -F 'scoped example.org/greetings.NewInvocation' ../graph
if grep -q "$work" wired/manifest.json; then exit 1; fi
go mod tidy -diff
../hf check
cp ../greetings/zz_hyperf_weave.gen.go ../saved
echo '// stale component' >>../greetings/zz_hyperf_weave.gen.go
if ../hf check >../stale 2>&1;then exit 1;fi
grep -q 'stale component wrappers' ../stale
grep -q 'stale component' ../greetings/zz_hyperf_weave.gen.go
mv ../saved ../greetings/zz_hyperf_weave.gen.go
echo "stale external wrapper rejected without rewriting dependency"
cp wired/manifest.json ../original
cp wired/zz_hyperf.gen.go ../assembly
if ../hf component add example.org/greetings >../duplicate 2>&1; then exit 1; fi
if ../hf make component welcome >../collision 2>&1; then exit 1; fi
grep -Eq 'duplicate (command|route)' ../collision
[[ ! -e modules/component_welcome ]]
cmp wired/manifest.json ../original
cmp wired/zz_hyperf.gen.go ../assembly
echo "duplicate registration and colliding component rejected, generated files restored"

cat >integration_test.go <<'GO'
package main

import (
    "context"
    "errors"
    "fmt"
    "net/http/httptest"
    "strings"
    "sync"
    "testing"

    greetings "example.org/greetings"
    "example.org/catalog/wired"
    "github.com/hyperf/hf/src/di"
)
func TestM15Extension(t *testing.T){
    app,err:=wired.Build()
    if err!=nil{t.Fatal(err)}
    defer app.Close()
    ctx:=context.Background()
    if app.Config.Get("components.welcome.limit",0)!=64{t.Fatal("missing config")}
    service,e1:=di.Get[*greetings.Service](app.Container)
    renderer,e2:=di.Get[greetings.Renderer](app.Container)
    fresh,e3:=di.Make[greetings.Renderer](app.Container)
    if e1!=nil||e2!=nil||e3!=nil||renderer!=service||fresh==renderer{t.Fatal("alias or lifetime",e1,e2,e3)}
    if got,e:=fresh.Render(ctx,&greetings.Invocation{Value:"test"});e!=nil||got!="welcome:test"{t.Fatal("shared policy",got,e)}
    if _,e:=app.Call(ctx,"component welcome",strings.Repeat("界",65));!errors.Is(e,greetings.ErrInvalid){t.Fatal("expected short circuit",e)}
    var wg sync.WaitGroup
    for i:=range 32{
        wg.Add(1)
        go func(){
            defer wg.Done()
            id:=fmt.Sprint(i)
            got,e:=app.Call(ctx,"component welcome",id)
            if e!=nil||got!="welcome:"+id{t.Errorf("command %d got %q %v",i,got,e)}
            w:=httptest.NewRecorder()
            app.HTTP.ServeHTTP(w,httptest.NewRequest("GET","/components/welcome/"+id,nil))
            if w.Code!=200||w.Body.String()!="welcome:"+id{t.Errorf("HTTP %d got %d %q",i,w.Code,w.Body.String())}
        }()
    }
    wg.Wait()
    w:=httptest.NewRecorder()
    app.HTTP.ServeHTTP(w,httptest.NewRequest("GET","/components/welcome/"+strings.Repeat("z",65),nil))
    if w.Code!=422{t.Fatalf("expected HTTP 422, got %d",w.Code)}
    for path,want:=range map[string]string{"%E6%B7%B1%E5%9C%B3":"welcome:深圳","%2520":"welcome:%20","%20":"invalid value"}{
        w:=httptest.NewRecorder()
        app.HTTP.ServeHTTP(w,httptest.NewRequest("GET","/components/welcome/"+path,nil))
        if w.Body.String()!=want||(path=="%20"&&w.Code!=422){t.Fatalf("escaped path %s, got %d %q",path,w.Code,w.Body.String())}
    }
    if e:=app.Close();e!=nil{t.Fatal(e)}
    if _,e:=renderer.Render(ctx,&greetings.Invocation{Value:"demo"});e==nil{t.Fatal("stop hook did not run")}
    t.Log("ConfigProvider loaded, explicit binding beat priority 999, 32 CLI and 32 HTTP calls, 422 and stop verified")
}
GO
go test -race -mod=readonly -count=1 -v -run '^TestM15Extension$' .
rm integration_test.go
go build -mod=readonly -o ../catalog .
[[ $(../catalog component welcome plugin) == "welcome:plugin" ]]
# Removing a required component must put its registration back on failure.
mkdir modules/uses
cat >modules/uses/entry.go <<'GO'
package uses
import "example.org/greetings"
//hyperf:boot
func Require(component_welcome.Renderer)error{return nil}
GO
../hf generate
cp wired/manifest.json ../required
if ../hf component remove example.org/greetings >../missing 2>&1; then exit 1; fi
grep -q 'missing binding' ../missing
cmp wired/manifest.json ../required
../hf check
rm -r modules/uses
../hf component remove example.org/greetings
[[ -z $(../hf component list) ]]
! grep -q 'example.org/greetings' wired/manifest.json || exit 1
(cd ../greetings && sha256sum -c ../checksums)
go build -mod=readonly -o ../catalog .
if ../catalog component welcome plugin >../removed 2>&1;then exit 1;fi
../catalog order 42 | grep -F 'order-cn-42'
echo "required removal rolled back, unused component removed, external sources unchanged, original command retained"
