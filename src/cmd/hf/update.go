package main

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	bundle "github.com/hyperf/hf/src"
	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

const hfPackage = bundle.Framework + "/src/cmd/hf"
const updateUsage = `hf update [--check [--json] | --force] [--channel main|stable | --version VERSION]
hf update --rollback`

type updateOptions struct {
	check, json, rollback, force bool
	channel, pin                 string
}

func exactHFVersion(v string) bool {
	return v != "" && module.CanonicalVersion(v) == v && semver.Build(v) == "" && module.Check(bundle.Framework, v) == nil
}

func parseUpdate(args []string) (updateOptions, error) {
	var opts updateOptions
	invalid := errors.New(updateUsage)
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch arg {
		case "--check":
			opts.check = true
		case "--json":
			opts.json = true
		case "--force":
			opts.force = true
		case "--rollback":
			opts.rollback = true
		default:
			name, value, ok := strings.Cut(arg, "=")
			if !ok && len(args) > 0 {
				value, args = args[0], args[1:]
			}
			switch {
			case name == "--channel" && opts.channel == "" && (value == "main" || value == "stable"):
				opts.channel = value
			case name == "--version" && opts.pin == "" && exactHFVersion(value):
				opts.pin = value
			default:
				return opts, invalid
			}
		}
	}
	if opts.json && !opts.check || opts.pin != "" && opts.channel != "" ||
		opts.force && (opts.check || opts.rollback) ||
		opts.rollback && (opts.check || opts.pin != "" || opts.channel != "") {
		return opts, invalid
	}
	return opts, nil
}

// Go stores a resolved pseudo-version, not the branch originally requested.
// A local VCS build may have the same version but lacks the module checksum.
func (o updateOptions) selectChannel(current string, installed bool) (string, error) {
	switch {
	case o.pin != "":
		return "version", nil
	case o.channel != "":
		return o.channel, nil
	case installed && exactHFVersion(current):
		if module.IsPseudoVersion(current) {
			return "main", nil
		}
		if semver.Prerelease(current) == "" {
			return "stable", nil
		}
	}
	return "", errors.New("cannot infer an update channel for this build; specify --channel main, --channel stable or --version VERSION")
}

type updateReport struct {
	Current   string `json:"current"`
	Target    string `json:"target"`
	Channel   string `json:"channel"`
	Path      string `json:"path"`
	Available bool   `json:"update_available"`
}

func (r *updateReport) validate(pin string) error {
	if !exactHFVersion(r.Target) || pin != "" && r.Target != pin {
		return errors.New("unexpected hf module version")
	}
	// Go's @latest also falls back to pre-releases and untagged commits.
	if r.Channel == "stable" && semver.Prerelease(r.Target) != "" {
		return errors.New("no stable hf release available")
	}
	if pin == "" && exactHFVersion(r.Current) && semver.Compare(r.Target, r.Current) < 0 {
		return fmt.Errorf("refusing to downgrade %s to %s automatically; use --version %s", r.Current, r.Target, r.Target)
	}
	r.Available = r.Current != r.Target
	return nil
}

// Keep all Go work out of the application. Preserve the user's module proxy,
// credentials and checksum policy. Never echo Go stderr containing proxy URLs.
func updateGo(ctx context.Context, dir string, stderr io.Writer, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Stderr = stderr
	cmd.Env = append(cmd.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GO111MODULE=on", "GOFLAGS=",
		"GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH, "GOBIN="+dir)
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("go %s failed: %w (check the Go toolchain, module access, checksum settings and free space)", args[0], err)
	}
	return out, nil
}

func (r *updateReport) resolve(ctx context.Context, pin string) error {
	query := r.Channel
	if query == "stable" {
		query = "latest"
	}
	if pin != "" {
		query = pin
	}
	dir, err := os.MkdirTemp("", "hf-query-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	data, err := updateGo(ctx, dir, nil, "list", "-m", "-json", bundle.Framework+"@"+query)
	if err != nil {
		return err
	}
	var mod struct {
		Path, Version  string
		Replace, Error json.RawMessage
	}
	if json.Unmarshal(data, &mod) != nil || mod.Path != bundle.Framework || mod.Replace != nil || mod.Error != nil {
		return errors.New("unexpected hf module metadata")
	}
	r.Target = mod.Version
	return r.validate(pin)
}

func checkInvocation(name, path string) error {
	entry, err := exec.LookPath(name)
	if err != nil {
		return err
	}
	called, err := os.Lstat(entry)
	if err != nil {
		return err
	}
	actual, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !called.Mode().IsRegular() || !os.SameFile(called, actual) || filepath.Base(path) != "hf" {
		return errors.New("run the installed hf directly, without symlinks or aliases")
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	for _, part := range []string{"/Cellar/", "/homebrew/", "/nix/store/", "/snap/", "/usr/bin/", "/.asdf/", "/mise/installs/"} {
		if strings.Contains(dir+"/", part) {
			return errors.New("managed hf installation: use your package manager")
		}
	}
	return nil
}

func (p updateProgress) matchesHF(info *debug.BuildInfo, target string) bool {
	if info.Path != hfPackage || info.Main.Path != bundle.Framework || info.Main.Replace != nil {
		return false
	}
	p.verification(1)
	if target != "" && info.Main.Version != target {
		return false
	}
	p.verification(2)
	var goos, arch string
	for _, s := range info.Settings {
		switch s.Key {
		case "GOOS":
			goos = s.Value
		case "GOARCH":
			arch = s.Value
		}
	}
	return goos == runtime.GOOS && arch == runtime.GOARCH
}

// Verify provenance before invoking the executable. A backup may also be a
// locally built or stamped distribution whose version is set by the linker.
func (p updateProgress) verifyHF(ctx context.Context, path, target string) (string, error) {
	p.verification(0)
	if p.tty {
		defer fmt.Fprintln(p.out)
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil || !p.matchesHF(info, target) {
		return "", errors.New("unexpected hf executable, module, version or platform")
	}
	if target == "" && info.Main.Sum != "" {
		target = info.Main.Version
	}
	p.verification(3)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version")
	cmd.Dir = filepath.Dir(path)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	fields := strings.Fields(string(out))
	if err != nil || len(fields) != 4 || fields[0] != "hf" || target != "" && fields[1] != target ||
		fields[2] != info.GoVersion || fields[3] != runtime.GOOS+"/"+runtime.GOARCH {
		return "", errors.New("hf version self-check failed")
	}
	p.verification(4)
	return fields[1], nil
}

const updateHelp = `Update the current hf executable without changing application dependencies.
--check       Resolve and display the target without installing it.
--json        Print the check result as JSON.
--force       Reinstall even if the target version is already installed.
--channel     Follow main or stable. Local and preview builds require an explicit target.
--version     Install an exact Go module version, including an older version.
--rollback    Swap hf with the local .hf.previous backup without using Go or the network.`

func update(args []string) error {
	opts, err := parseUpdate(args)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	path, err := os.Executable()
	if err != nil {
		return err
	}
	original, err := os.Stat(path)
	if err != nil {
		return err
	}
	r := updateReport{Path: path, Current: cliVersion()}
	var progress updateProgress
	if !opts.check && !opts.rollback {
		progress = newUpdateProgress()
	}
	if !opts.rollback {
		info, ok := debug.ReadBuildInfo()
		installed := version != "" || ok && info.Main.Sum != "" && info.Path == hfPackage &&
			info.Main.Path == bundle.Framework && info.Main.Replace == nil
		r.Channel, err = opts.selectChannel(r.Current, installed)
		if err != nil {
			return err
		}
		progress.step(1, "Resolving version")
		if err = r.resolve(ctx, opts.pin); err != nil {
			return err
		}
		if opts.json {
			return json.NewEncoder(os.Stdout).Encode(r)
		}
		fmt.Printf("hf %s -> %s (%s) %s\n", r.Current, r.Target, r.Channel, r.Path)
		if !r.Available && !opts.force {
			fmt.Println("already up to date")
			return nil
		}
		if opts.check {
			fmt.Println("update available")
			return nil
		}
	}
	if err = checkInvocation(os.Args[0], path); err == nil {
		err = checkHFPath(path)
	}
	if err != nil {
		if opts.rollback {
			return err
		}
		return fmt.Errorf("%w; use your installer or run go install %s@%s in a user-owned GOBIN", err, hfPackage, r.Target)
	}
	var candidate string
	if !opts.rollback {
		tmp, err := os.MkdirTemp(filepath.Dir(path), ".hf-build-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		var cache string
		if progress.tty {
			// Archive size is optional. Go alone resolves and verifies the download.
			if out, err := updateGo(ctx, tmp, nil, "env", "GOMODCACHE"); err == nil {
				cache = strings.TrimSpace(string(out))
			}
		}
		err = progress.build(cache, r.Target, func(status *buildProgress) error {
			_, err := updateGo(ctx, tmp, status, "install", "-v", "-trimpath", hfPackage+"@"+r.Target)
			return err
		})
		if err != nil {
			return err
		}
		candidate = filepath.Join(tmp, "hf")
		if _, err = progress.verifyHF(ctx, candidate, r.Target); err != nil {
			return err
		}
	}
	progress.step(4, "Backing up and replacing hf")
	var installed string
	err = replaceHF(ctx, path, candidate, original, func(file string) error {
		progress.step(5, "Checking installed hf")
		v, err := (updateProgress{}).verifyHF(ctx, file, r.Target)
		if err == nil && installed != "" && installed != v {
			return errors.New("hf version changed during rollback")
		}
		installed = v
		return err
	})
	if err != nil {
		return err
	}
	fmt.Printf("installed hf %s at %s\nbackup: %s\n", installed, path, filepath.Join(filepath.Dir(path), ".hf.previous"))
	return nil
}
