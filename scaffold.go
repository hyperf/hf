package hf

import (
	"bytes"
	"fmt"
	"strings"
	"text/template"
)

// ProjectOptions selects the starter and optional components. The zero value
// preserves the offline orders application.
type ProjectOptions struct {
	Version string
	Preset  string
	With    []string
}

type starter struct {
	Module, Version                                   string
	Orders, RPC, ORM, Cache, Queue, Schedule, Metrics bool
	Database, RedisOnly, Sentry, Rabbit               bool
}

func selectStarter(name string, opts ProjectOptions) (starter, error) {
	s := starter{Module: name, Version: opts.Version}
	switch opts.Preset {
	case "":
		s.Orders = len(opts.With) == 0
	case "orders":
		if len(opts.With) != 0 {
			return s, fmt.Errorf("--with requires the minimal preset")
		}
		s.Orders = true
	case "minimal":
	case "service":
		if len(opts.With) != 0 {
			return s, fmt.Errorf("--with requires the minimal preset")
		}
		s.RPC, s.ORM, s.Cache, s.Queue, s.Schedule, s.Metrics = true, true, true, true, true, true
	default:
		return s, fmt.Errorf("unknown preset %q", opts.Preset)
	}
	seen := map[string]bool{}
	for _, feature := range opts.With {
		if seen[feature] {
			return s, fmt.Errorf("duplicate component %q", feature)
		}
		seen[feature] = true
		switch feature {
		case "database":
			s.Database = true
		case "redis":
			s.RedisOnly = true
		case "sentry":
			s.Sentry = true
		case "rpc":
			s.RPC = true
		case "orm":
			s.ORM = true
		case "cache":
			s.ORM, s.Cache = true, true
		case "queue":
			s.Queue = true
		case "rabbit":
			s.Rabbit = true
		case "schedule":
			s.Queue, s.Schedule = true, true
		case "metrics":
			s.Metrics = true
		default:
			return s, fmt.Errorf("unknown component %q", feature)
		}
	}
	return s, nil
}

func (s starter) DB() bool    { return s.Database || s.ORM }
func (s starter) Redis() bool { return s.RedisOnly || s.Cache || s.Queue }

func (s starter) Features() string {
	list := []string{"http"}
	for _, f := range []struct {
		name    string
		enabled bool
	}{
		{"rpc", s.RPC}, {"orm", s.ORM}, {"cache", s.Cache}, {"queue", s.Queue}, {"schedule", s.Schedule}, {"metrics", s.Metrics},
		{"database", s.Database}, {"redis", s.RedisOnly}, {"sentry", s.Sentry}, {"rabbit", s.Rabbit},
	} {
		if f.enabled {
			list = append(list, f.name)
		}
	}
	return strings.Join(list, ",")
}

// Runtime sources and corresponding application wiring use the same switches.
func (s starter) includes(path string) bool {
	switch {
	case strings.HasPrefix(path, "templates/"):
		return s.Orders || path == "templates/main.go.tmpl" || path == "templates/go.mod.tmpl"
	case path == "scaffold/AGENTS.md.tmpl":
		return true
	case strings.HasPrefix(path, "scaffold/"):
		if s.Orders {
			return false
		}
		switch strings.TrimPrefix(path, "scaffold/modules/app/") {
		case "components.go.tmpl":
			return s.DB() || s.Queue || s.Sentry
		case "orm.go.tmpl":
			return s.ORM
		case "redis.go.tmpl":
			return s.Redis()
		case "queue.go.tmpl":
			return s.Queue
		case "rabbit.go.tmpl":
			return s.Rabbit
		case "schedule.go.tmpl":
			return s.Schedule
		case "rpc.go.tmpl":
			return s.RPC
		case "metrics.go.tmpl":
			return s.Metrics || s.Sentry
		}
	case strings.HasPrefix(path, "components/database/"), strings.HasPrefix(path, "queue/outbox/"):
		return s.DB()
	case strings.HasPrefix(path, "components/redis/"), strings.HasPrefix(path, "memory/"), strings.HasPrefix(path, "counter/"):
		return s.Redis()
	case strings.HasPrefix(path, "components/queue/"):
		return s.Queue
	case strings.HasPrefix(path, "components/sentry/"), strings.HasPrefix(path, "sentry/"):
		return s.Sentry
	case strings.HasPrefix(path, "starter/catalog/"):
		return s.ORM
	case strings.HasPrefix(path, "cache/"):
		return s.Cache
	case strings.HasPrefix(path, "queue/rabbit/"):
		return s.Rabbit
	case strings.HasPrefix(path, "schedule/"), path == "starter/tasks/schedule.go":
		return s.Schedule
	case strings.HasPrefix(path, "starter/tasks/"), strings.HasPrefix(path, "queue/redisstream/"), strings.HasPrefix(path, "queue/reliable/"), strings.HasPrefix(path, "queue/redisjob/"):
		return s.Queue
	}
	return true
}

func (s starter) render(path string, data []byte) ([]byte, error) {
	t, err := template.New(path).Delims("[[", "]]").Option("missingkey=error").Parse(string(data))
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err = t.Execute(&buf, s); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Keep the embedded runtime reproducible even outside the monorepo.
func (s starter) requirements() string {
	var req string
	if s.DB() {
		req += "\nrequire github.com/go-sql-driver/mysql v1.9.3\n\nrequire filippo.io/edwards25519 v1.1.0 // indirect\n"
	}
	if s.Redis() {
		req += "\nrequire github.com/redis/go-redis/v9 v9.17.3\n\nrequire (\n\tgithub.com/cespare/xxhash/v2 v2.3.0 // indirect\n\tgithub.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f // indirect\n)\n"
	}
	if s.Schedule {
		req += "\nrequire github.com/robfig/cron/v3 v3.0.1\n"
	}
	if s.Rabbit {
		req += "\nrequire github.com/rabbitmq/amqp091-go v1.10.0\n"
	}
	return req
}
