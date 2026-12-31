// Package async implements the order.changed v1 interoperability example
// with PHP Hyperf. It uses the example's MySQL tables and a fixed Redis
// keyspace. Importing async also registers the example's MySQL driver.
// Keep serialized PHP jobs on their own channel.
//
// For application jobs use [github.com/hyperf/hf/queue]. For delayed jobs
// with Redis-backed state see [github.com/hyperf/hf/queue/redisjob].
package async

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hyperf/hf/data"
	"github.com/redis/go-redis/v9"
	"io"
	"strconv"
	"time"
)

const Prefix = "m4:{orders}:"
const Waiting = Prefix + "waiting"
const Reserved = Prefix + "reserved"
const Failed = Prefix + "failed"
const Delayed = Prefix + "delayed"
const Timeout = Prefix + "timeout"

type Event struct {
	V        int     `json:"v"`
	Type     string  `json:"type"`
	ID       string  `json:"event_id"`
	Order    string  `json:"order_id"`
	Version  int     `json:"version"`
	Tenant   string  `json:"tenant"`
	Amount   string  `json:"amount"`
	Note     *string `json:"note"`
	Delivery string  `json:"delivery"`
	Attempts int     `json:"attempts"`
}

func Token() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}
func Decode(buf string) (Event, error) {
	var v Event
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(buf), &fields) != nil || len(fields) != 10 {
		return v, errors.New("invalid v1 object")
	}
	for _, k := range []string{"v", "type", "event_id", "order_id", "tenant", "version", "amount", "note", "delivery", "attempts"} {
		r, ok := fields[k]
		if !ok || (k != "note" && string(r) == "null") {
			return v, errors.New("invalid field " + k)
		}
	}
	d := json.NewDecoder(bytes.NewBufferString(buf))
	d.DisallowUnknownFields()
	if e := d.Decode(&v); e != nil {
		return v, e
	}
	n, err := strconv.ParseUint(v.Order, 10, 64)
	t, e := hex.DecodeString(v.Delivery)
	if d.Decode(new(any)) != io.EOF || err != nil || n == 0 || strconv.FormatUint(n, 10) != v.Order || v.V != 1 || v.Type != "order.changed" || v.Version < 1 || v.Version > 2147483647 || v.ID != fmt.Sprintf("order:%s:%d", v.Order, v.Version) || v.Attempts < 0 || v.Attempts > 2 || e != nil || len(t) != 16 || hex.EncodeToString(t) != v.Delivery || v.Amount == "" || v.Tenant == "" {
		return v, errors.New("invalid v1 envelope")
	}
	return v, nil
}

// Queue borrows the order fixture's database and Redis client. Its delivery
// format and acknowledgement protocol are specific to this example.
type Queue struct {
	DB *sql.DB
	R  *redis.Client
}

func eventRow(c context.Context, t *data.Scope, id string) (Event, int, error) {
	v := Event{V: 1, Type: "order.changed", ID: id}
	var count int
	err := t.QueryRowContext(c, "SELECT order_id,tenant,version,amount,note,published FROM m4_outbox WHERE event_id=? FOR UPDATE", id).Scan(&v.Order, &v.Tenant, &v.Version, &v.Amount, &v.Note, &count)
	return v, count, err
}
func (q Queue) Relay(c context.Context, id string, repair bool, checkpoint func(string)) (out string, err error) {
	o := data.Within(c, q.DB, func(t *data.Scope) error {
		v, count, e := eventRow(c, t, id)
		if e != nil {
			return e
		}
		if count > 0 && !repair {
			out = "already_published"
			return nil
		}
		var seen int
		if e = t.QueryRowContext(c, "SELECT count(*) FROM m4_inbox WHERE event_id=?", id).Scan(&seen); e != nil {
			return e
		}
		if seen > 0 {
			out = "already_applied"
			_, e = t.ExecContext(c, "UPDATE m4_outbox SET published=GREATEST(1,published) WHERE event_id=?", id)
			return e
		}
		v.Delivery = Token()
		b, e := json.Marshal(v)
		if e != nil {
			return e
		}
		checkpoint("before_push")
		if e = q.R.LPush(c, Waiting, b).Err(); e != nil {
			return e
		}
		checkpoint("after_push")
		out = "published"
		_, e = t.ExecContext(c, "UPDATE m4_outbox SET published=published+1 WHERE event_id=?", id)
		return e
	})
	return out, o.Err
}

// Each event is a complete snapshot. A late older version is recorded without
// overwriting newer state. This rule would not be safe for incremental charges.
func (q Queue) Apply(c context.Context, v Event, checkpoint func(string)) (string, error) {
	status := "applied"
	o := data.Within(c, q.DB, func(t *data.Scope) error {
		actual, _, e := eventRow(c, t, v.ID)
		if e != nil {
			return e
		}
		if actual.Order != v.Order || actual.Version != v.Version || actual.Tenant != v.Tenant || actual.Amount != v.Amount || (actual.Note == nil) != (v.Note == nil) || (v.Note != nil && *actual.Note != *v.Note) {
			return errors.New("outbox mismatch")
		}
		// Read the current row after waiting for the outbox lock. A snapshot
		// read may still miss a receipt committed while this transaction waited.
		var seen string
		e = t.QueryRowContext(c, "SELECT event_id FROM m4_inbox WHERE event_id=? FOR UPDATE", v.ID).Scan(&seen)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if e == nil {
			status = "duplicate"
			return nil
		}
		if _, e = t.ExecContext(c, "INSERT INTO m4_inbox(event_id,order_id,version) VALUES(?,?,?)", v.ID, v.Order, v.Version); e != nil {
			return e
		}
		checkpoint("after_inbox")
		if _, e = t.ExecContext(c, "INSERT INTO m4_projection(order_id,tenant,version,amount,effects) VALUES(?,?,0,0,0) ON DUPLICATE KEY UPDATE order_id=order_id", v.Order, v.Tenant); e != nil {
			return e
		}
		r, e := t.ExecContext(c, "UPDATE m4_projection SET version=?,amount=?,effects=effects+1 WHERE order_id=? AND tenant=? AND version<?", v.Version, v.Amount, v.Order, v.Tenant, v.Version)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if n == 0 {
			status = "stale"
		}
		return e
	})
	return status, o.Err
}

// Nonblocking atomic claim. Redis TIME is used for leases. Do not replace the
// opaque bytes on a normal ACK; Hyperf indexes the original message by value.
const reserveLua = `
local typ=redis.call('TYPE',KEYS[2]).ok
if typ~='none' and typ~='zset' then return redis.error_reply('reserved type') end
local raw=redis.call('RPOP',KEYS[1])
if not raw then return false end
if redis.call('ZSCORE',KEYS[2],raw) then
 redis.call('LPUSH',KEYS[1],raw)
 return false
end
redis.call('ZADD',KEYS[2],tonumber(redis.call('TIME')[1])+tonumber(ARGV[1]),raw)
return raw`

func (q Queue) Reserve(c context.Context, lease int) (string, error) {
	return q.R.Eval(c, reserveLua, []string{Waiting, Reserved}, lease).Text()
}

var ErrLease = errors.New("delivery no longer reserved")

func (q Queue) Ack(c context.Context, raw string) error {
	n, e := q.R.ZRem(c, Reserved, raw).Result()
	if e == nil && n != 1 {
		return ErrLease
	}
	return e
}

const switchLua = `
if not redis.call('ZSCORE',KEYS[1],ARGV[1]) then return 0 end
if ARGV[3]=='list' then redis.call('LPUSH',KEYS[2],ARGV[2])
else redis.call('ZADD',KEYS[2],tonumber(redis.call('TIME')[1])+tonumber(ARGV[3]),ARGV[2]) end
return redis.call('ZREM',KEYS[1],ARGV[1])`

func (q Queue) Reject(c context.Context, raw string, v Event, poison bool) (string, error) {
	target, delay, body, res := Failed, "list", raw, "failed"
	if !poison && v.Attempts < 2 {
		v.Attempts++
		v.Delivery = Token()
		b, e := json.Marshal(v)
		if e != nil {
			return "", e
		}
		target, delay, body, res = Delayed, strconv.Itoa(v.Attempts), string(b), "retry"
	}
	n, e := q.R.Eval(c, switchLua, []string{Reserved, target}, raw, body, delay).Int()
	if e == nil && n != 1 {
		e = ErrLease
	}
	return res, e
}

// Move expirations to timeout. Reload rotates the delivery token on recovery.
// Delayed entries follow Hyperf's latest-due-first batch order.
const moveLua = `
local rows=redis.call('ZREVRANGEBYSCORE',KEYS[1],redis.call('TIME')[1],'-inf','LIMIT',0,100)
for _,v in ipairs(rows) do
 redis.call('LPUSH',KEYS[2],v)
 redis.call('ZREM',KEYS[1],v)
end
return #rows`

func (q Queue) Tick(c context.Context) (map[string]int, error) {
	m := map[string]int{}
	for _, k := range []string{"delayed", "reserved"} {
		to := Waiting
		if k == "reserved" {
			to = Timeout
		}
		n, e := q.R.Eval(c, moveLua, []string{Prefix + k, to}).Int()
		if e != nil {
			return nil, e
		}
		m[k] = n
	}
	return m, nil
}
func (q Queue) Reload(c context.Context, from string) (int, error) {
	if from != "failed" && from != "timeout" {
		return 0, errors.New("unsupported source")
	}
	for i := 0; i < 100; i++ {
		raw, e := q.R.LIndex(c, Prefix+from, -1).Result()
		if errors.Is(e, redis.Nil) {
			return i, nil
		}
		if e != nil {
			return i, e
		}
		v, e := Decode(raw)
		if e != nil {
			return i, e
		}
		v.Delivery = Token()
		if from == "failed" {
			v.Attempts = 0
		}
		b, e := json.Marshal(v)
		if e != nil {
			return i, e
		}
		n, e := q.R.Eval(c, `if redis.call('LINDEX',KEYS[1],-1)~=ARGV[1] then return 0 end redis.call('LPUSH',KEYS[2],ARGV[2]);redis.call('RPOP',KEYS[1]);return 1`, []string{Prefix + from, Waiting}, raw, b).Int()
		if e != nil || n != 1 {
			return i, errors.Join(e, ErrLease)
		}
	}
	return 100, nil
}
func (q Queue) Handle(c context.Context, raw string, inject bool, checkpoint func(string)) (string, error) {
	v, e := Decode(raw)
	if e != nil {
		return q.Reject(c, raw, v, true)
	}
	if inject {
		return q.Reject(c, raw, v, false)
	}
	checkpoint("reserved")
	result, e := q.Apply(c, v, checkpoint)
	if e != nil {
		return q.Reject(c, raw, v, false)
	}
	checkpoint("before_ack")
	return result, q.Ack(c, raw)
}
func (q Queue) Consume(c context.Context, inject bool, checkpoint func(string)) (string, error) {
	if _, e := q.Tick(c); e != nil {
		return "", e
	}
	raw, e := q.Reserve(c, 3)
	if errors.Is(e, redis.Nil) {
		return "empty", nil
	}
	if e != nil {
		return "", e
	}
	work, cancel := context.WithTimeout(context.WithoutCancel(c), 2*time.Second)
	defer cancel()
	return q.Handle(work, raw, inject, checkpoint)
}
