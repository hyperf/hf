"""Isolated MySQL + Redis, one compiled shop, optional PHP interop."""
from contextlib import contextmanager, ExitStack
import http.client
import json
import os
from pathlib import Path
import select
import socket
import struct
import subprocess
import sys
import time

root = Path(__file__).resolve().parents[3]
app = str(Path(sys.argv[1]).resolve())
use_php = "--php" in sys.argv
env = {k:v for k,v in os.environ.items() if not k.startswith("HF_RPC_")}
env.update(HF_RPC_DEBUG="1", GORACE="atexit_sleep_ms=0", GOWORK="off")
if use_php:
    php = [env["HYPERF_PHP_HOME"]+"/bin/php","-d","swoole.use_shortname=Off","-d","display_errors=stderr",str(root/"php/m5.php")]
key = "9007199254741405" if use_php else "9007199254741404"

def check(cond, detail):
    if not cond:
        raise ValueError(detail)

@contextmanager
def start(command, settings):
    p = subprocess.Popen(command, env=settings, stdout=subprocess.PIPE, text=True)
    try:
        check(select.select([p.stdout], [], [], 16)[0], "startup timeout")
        line = p.stdout.readline().strip()
        check(line.startswith("LISTEN 127.0.0.1:"), line)
        yield line.split()[-1]
        if command[0] != app:
            check(p.wait(timeout=6)==0, "PHP server failure")
        else:
            check(p.poll() is None, "early exit")
    finally:
        if p.poll() is None:
            p.terminate()
        try:
            ret = p.wait(timeout=8)
        except subprocess.TimeoutExpired:
            p.kill()
            p.wait()
            raise
        if command[0]==app:
            check(ret==0, (command,ret))

def request(host,path,body=None,status=200):
    c=http.client.HTTPConnection(host,timeout=5)
    try:
        c.request("POST" if body is not None else "GET",path,json.dumps(body) if body is not None else None,{"Content-Type":"application/json"})
        r=c.getresponse()
        data=r.read()
        check(r.status==status,(r.status,data))
        return json.loads(data)
    finally:
        c.close()

def readn(c,n):
    b=bytearray()
    while len(b)<n:
        chunk=c.recv(n-len(b))
        check(chunk,"EOF")
        b.extend(chunk)
    return b

def nodes(url):
    return dict(env, HF_RPC_NODES=json.dumps([{"url":"http://"+url+"/rpc","weight":1}]))

with ExitStack() as stack:
    if use_php:
        mux=stack.enter_context(start(php+["mux"],env))
        subprocess.run(["go","test","-race","-count=1","-timeout=15s","-v","-run","^TestHyperfMultiplex$","./rpc/wire"],
                       cwd=root,env=dict(env,M5_MULTIPLEX_ADDR=mux),timeout=180,check=True)
        upstream=stack.enter_context(start(php+["server","3"],env))
    settings=nodes(upstream) if use_php else env
    host=stack.enter_context(start([app,"serve","127.0.0.1:0"],settings))
    tcp=stack.enter_context(start([app,"rpc-tcp","127.0.0.1:0"],env))
    order=dict(id=key, tenant="demo",note="双向 RPC",amount="1234567890123456.7890",
               placed_at="2024-02-29 23:59:59.123456",payload={"source":"m5"},version=1)
    saved=request(host,"/orders",order,201)
    check(saved["state"]=="committed",saved)
    q=dict(jsonrpc="2.0",method="/order/find",params={"id":key},id=9007199254740993,context={"request_id":"m5"})
    res=request(host,"/rpc",q)
    check(res["result"]==order and res["id"]==q["id"],res)
    expired=request(host,"/rpc",dict(q,context={"deadline_ms":1}))
    check(expired["error"]["code"]==-32001,expired)
    with socket.create_connection(("127.0.0.1",int(tcp.split(":")[1])),timeout=5) as sock:
        for i in [1,2]:
            req=json.dumps(dict(q,id=i)).encode()
            frame=struct.pack(">I",len(req))+req
            for part in [frame[:1],frame[1:3],frame[3:]]:
                sock.sendall(part)
            answer=json.loads(readn(sock,struct.unpack(">I",readn(sock,4))[0]))
            check(answer["id"]==i and answer["result"]==order,answer)
    cli=nodes(upstream if use_php else host)
    got=json.loads(subprocess.check_output([app,"rpc-find",key,"go-request"],env=cli,timeout=6))
    check(got["id"]=="go-request" and got["result"]["id"]==key,got)
    print("shop M5: committed order -> HTTP + TCP fragmented frames, string BIGINT/DECIMAL, exact numeric RPC ID, expired deadline rejected, rpc-find OK",flush=True)
    if use_php:
        check(got["result"]["engine"]=="php",got)
        bad=subprocess.run([app,"rpc-find","404","go-error"],env=cli,capture_output=True,text=True,timeout=6)
        check(bad.returncode!=0 and "404 Order not found" in bad.stderr,bad)
        info=json.loads(subprocess.check_output(php+["client",host,tcp,key],env=env,timeout=12))
        stats=request(host,"/rpc-metrics")
        spans=stats["spans"]
        parent=next(s for s in spans if s["method"]=="/order/quote")
        child=next(s for s in spans if s["role"]=="client")
        attempt=next(s for s in spans if s["role"]=="attempt")
        chain=info["chain"]
        check(parent["parent"]==info["parent"] and parent["trace"]==child["parent"] and child["trace"]==attempt["parent"],spans)
        check(attempt["trace"]==chain["result"]["caller"] and parent["trace"]==chain["context"]["traceparent"],chain)
        check(all(s["request_id"]=="php-m5" for s in (parent,child,attempt)),spans)
        check(stats["calls"]==10 and stats["duration_us"][-1]==10 and stats["errors"]==5,stats)
        print("PHP",info["php"],"Swoole",info["swoole"],"Hyperf JsonRpcTransporter -> Go TCP: 2/2")
        print("PHP -> Go -> PHP: same request_id; 3 linked Go spans; deadline narrowed; 404, -32602, -32601, -32001 matched")
        print("Go -> PHP HTTP: result and business error matched; RPC histogram calls=10 errors=5")
