package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

type toolCommand struct {
	Name  string `json:"name"`
	Usage string `json:"usage"`
}

// Keep help and the machine-readable list on the same inventory. Variations
// of a command share one entry, even when their arguments differ.
const aopCheckUsage = "hf aop check [--strict] [--json] [PACKAGE]"
const genUsage = "hf aop gen [--style struct|func] [--name NAME] [--dry-run] [PACKAGE] TARGET"

var toolCommands = []toolCommand{
	{"aop check", aopCheckUsage},
	{"aop clean", "hf aop clean [PACKAGE]"},
	{"aop explain", "hf aop explain [-from PATTERN] [PACKAGE] <Type.method|function>"},
	{"aop gen", genUsage},
	{"aop preview", "hf aop preview [-from PATTERN] [PACKAGE] <Type.method|function>"},
	{"aop sync", "hf aop sync [--check] [PACKAGE]"},
	{"aop usages", "hf aop usages [-from PATTERN] [PACKAGE] <aspect|annotation>"},
	{"build", "hf build [--force|-f] [--json] [DIR]"},
	{"check", "hf check [--json] [DIR]"},
	{"component add", "hf component add IMPORT_PATH [DIR]"},
	{"component check", "hf component check [DIR]"},
	{"component install", "hf component install [--dry-run [--json]] IMPORT_PATH@VERSION [DIR]"},
	{"component list", "hf component list [DIR]"},
	{"component publish", "hf component publish IMPORT_PATH [DIR]"},
	{"component remove", "hf component remove [--dry-run [--json]] IMPORT_PATH [DIR]"},
	{"describe aspects", "hf describe aspects [--json] [DIR]"},
	{"describe listeners", "hf describe listeners [--json] [DIR]"},
	{"describe routes", "hf describe routes [--method METHOD] [--path PREFIX] [--json] [DIR]"},
	{"dev", devUsage},
	{"doctor", "hf doctor [--json] [DIR]\nhf doctor --system [--json]"},
	{"explain", `hf explain COMMAND|"command NAME"|SYMBOL|"METHOD /path"|"rpc METHOD"|"job NAME"|"options PATH" [DIR]`},
	{"generate", "hf generate [DIR]"},
	{"go", "hf go <build|run|test> [--aop-annotate] [ARG...]"},
	{"help", "hf help"},
	{"inspect", "hf inspect [DIR]"},
	{"list", "hf list [--json]"},
	{"make api", "hf make api [--pkg PACKAGE] NAME [DIR]"},
	{"make aspect", "hf make aspect [--pkg PACKAGE] NAME [DIR]"},
	{"make command", "hf make command [--pkg PACKAGE] NAME [DIR]"},
	{"make component", "hf make component [--pkg PACKAGE] NAME [DIR]"},
	{"make consumer", "hf make consumer [--pkg PACKAGE] NAME [DIR]"},
	{"make job", "hf make job [--pkg PACKAGE] NAME [DIR]"},
	{"make listener", "hf make listener [--pkg PACKAGE] NAME [DIR]"},
	{"make middleware", "hf make middleware [--pkg PACKAGE] NAME [DIR]"},
	{"make migration", "hf make migration VERSION TABLE KEY:TYPE,COLUMN:TYPE,... [DIR]\nhf make migration --from-db VERSION TABLE [DIR]"},
	{"make model", "hf make model NAME TABLE KEY:TYPE,COLUMN:TYPE,... [DIR]\nhf make model --from-db NAME TABLE [--bool=COLUMN,...] [DIR]"},
	{"make module", "hf make module [--pkg PACKAGE] NAME [DIR]"},
	{"make request", "hf make request [--patch] [--pkg PACKAGE] NAME [DIR]"},
	{"make rpc", "hf make rpc [--pkg PACKAGE] NAME [DIR]"},
	{"make service", "hf make service [--pkg PACKAGE] NAME [DIR]"},
	{"new", "hf new [--json] [--preset orders|minimal|service] [--with rpc,orm,cache,queue,schedule,metrics,database,redis,sentry,rabbit,cache-store,queue-core,queue-redis,schedule-local] [--require VERSION] DIR [MODULE]"},
	{"run", "hf run COMMAND [ARG...]"},
	{"serve", "hf serve [address]"},
	{"skills", skillsUsage},
	{"skills install", skillsInstallUsage},
	{"skills uninstall", skillsUninstallUsage},
	{"skills update", skillsUpdateUsage},
	{"test", "hf test [ARG...]"},
	{"update", updateUsage},
	{"upgrade", "hf upgrade --plan [--json] [DIR]"},
	{"version", "hf version [--json]"},
	{"watch", "hf watch DIR -- COMMAND [ARG...]"},
	{"weave", "hf weave [PACKAGE]"},
	{"weave-check", "hf weave-check [PACKAGE]"},
}

var usage = func() string {
	lines := make([]string, 0, len(toolCommands))
	for _, cmd := range toolCommands {
		lines = append(lines, cmd.Usage)
	}
	return strings.Join(lines, "\n")
}()

func listTools(w io.Writer, args []string) error {
	if len(args) == 0 {
		_, err := fmt.Fprintln(w, usage)
		return err
	}
	if len(args) != 1 || args[0] != "--json" {
		return errors.New("usage: hf list [--json]")
	}
	return json.NewEncoder(w).Encode(struct {
		Commands []toolCommand `json:"commands"`
	}{toolCommands})
}

const (
	appListUsage  = "hf list --app [--json] [DIR]"
	toolHelpUsage = "hf help COMMAND [SUBCOMMAND]"
	appHelpUsage  = "hf help --app COMMAND [SUBCOMMAND ...] [--dir DIR]"
)

// Only canonical paths and their groups own a trailing help flag.
func toolHelpPath(words []string) bool {
	for _, cmd := range toolCommands {
		path := strings.Fields(cmd.Name)
		if len(words) <= len(path) && slices.Equal(path[:len(words)], words) {
			return true
		}
	}
	return false
}

func writeHelp(w io.Writer, args []string) error {
	if len(args) == 0 {
		_, err := fmt.Fprintln(w, strings.Join([]string{usage, toolHelpUsage, appListUsage, appHelpUsage}, "\n"))
		return err
	}
	if slices.Equal(args, []string{"--json"}) {
		return listTools(w, args)
	}
	if args[0] == "--app" {
		return helpApplication(w, args[1:])
	}
	for _, cmd := range toolCommands {
		if !slices.Equal(strings.Fields(cmd.Name), args) {
			continue
		}
		text := cmd.Usage
		if strings.Contains(text, "[--pkg PACKAGE]") {
			text += "\n\nUse --pkg before the business name to choose a Go package and its modules/ directory. Routes, commands and configuration keys keep the business name. Existing directories are never overwritten."
		}
		switch cmd.Name {
		case "new":
			text += `

Without options, create the orders example. --with selects minimal unless a preset is given.
Use cache-store for Redis caching, queue-core for a driverless registry, queue-redis for
Redis Streams and schedule-local for local ticks. Redis clients are shared.
cache adds the ORM catalog, queue adds example and durable jobs, and schedule includes queue.
Repeat --with or separate names with commas. Do not repeat names or combine schedule with
schedule-local. The orders and service presets do not accept --with.`
		case "help":
			text += "\n" + toolHelpUsage + "\n" + appHelpUsage
		case "list":
			text += "\n" + appListUsage
		case "update":
			text += "\n" + updateHelp
		case "aop check":
			text += "\n\nInspect generated wrappers and compile-time advice in the current module (default ./...). No files are repaired. Missing, stale and orphan wrappers fail the check. --strict also rejects compile-time advice without aop.Require. Verify the built executable separately."
		case "aop gen":
			text += "\n\nGenerate compile-time advice for an existing target in its own package. Build with hf go or hf build to apply the binding. Use hf make aspect to create a module with a //hyperf:weave wrapper."
		case "build":
			text += "\n\nCheck the assembly and build dist/app and dist/SHA256SUMS. Use --force or -f to replace an existing dist/ only if it contains just app and its matching SHA256SUMS. Set HF_APP_VERSION and HF_APP_COMMIT to stamp public release identifiers."
		case "dev":
			text += "\n\nWatch source and configuration, rebuild and serve HTTP. Optionally select jobs run, jobs work, schedule or worker, e.g. hf dev --with \"jobs run,worker\"."
		case "skills":
			text += "\n" + skillsInstallUsage + "\n" + skillsUpdateUsage + "\n" + skillsUninstallUsage +
				"\n\nInspect the current project or use -g for your account. Use --agent claude for .claude/skills instead of .agents/skills."
		case "skills install":
			text += "\n\nThe bundled catalog provides hf-assistant. Use --offline for the bundled catalog or signed cache, --version X.Y.Z to pin it." +
				"\nUse one installer per skills directory. If switching from npx skills, back up local edits and remove the old entry with npx skills first."
		case "skills update":
			text += "\n\nCheck or update skills independently of the hf executable. Preview added and removed entries with --dry-run. --rollback restores the previous local copy." +
				"\nBack up local edits outside the skills directory before resolving conflicts."
		case "skills uninstall":
			text += "\n\nRemove unmodified managed files only. Resolve local edits first."
		case "make command":
			text += "\n\nQuote a multi-word name, e.g. hf make command \"report daily\". To add a distinct report_daily command, use hf make command --pkg daily report_daily."
		case "make aspect":
			text += "\n\nCreate a module with a typed //hyperf:weave wrapper. Call the generated Service.Process method to run the advice. For compile-time advice on an existing target, use hf aop gen."
		case "make api":
			text += "\n\nGenerate an in-memory notebook API and refresh the assembly."
		}
		_, err := fmt.Fprintln(w, text)
		return err
	}
	if len(args) == 1 {
		var group []string
		for _, cmd := range toolCommands {
			if strings.HasPrefix(cmd.Name, args[0]+" ") {
				group = append(group, cmd.Usage)
			}
		}
		if len(group) > 0 {
			_, err := fmt.Fprintln(w, strings.Join(group, "\n"))
			return err
		}
	}
	return fmt.Errorf("unknown tool command %q\nRun hf list to list tool commands.", strings.Join(args, " "))
}
