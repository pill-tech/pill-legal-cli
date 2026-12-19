// Package cli parses arguments, dispatches to the fixed command registry and
// maps failures to the structured stderr error contract.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"time"

	"github.com/pill-tech/pill-legal-cli/internal/cache"
	"github.com/pill-tech/pill-legal-cli/internal/envelope"
	"github.com/pill-tech/pill-legal-cli/internal/httpx"
	"github.com/pill-tech/pill-legal-cli/internal/providers"
)

// Exit codes.
const (
	ExitOK       = 0
	ExitInternal = 1
	ExitUsage    = 2
	ExitNetwork  = 3
	ExitUpstream = 4
	ExitParse    = 5
	ExitNotFound = 6
)

// Main runs the CLI and returns the process exit code.
func Main(version string, args []string, stdout, stderr io.Writer) int {
	httpx.UserAgent = "pill-legal/" + version + " (+https://github.com/pill-tech/pill-legal-cli)"
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, Help(version))
		return ExitOK
	}
	if args[0] == "--version" || args[0] == "-v" || args[0] == "version" {
		fmt.Fprintln(stdout, version)
		return ExitOK
	}
	cmd, rest, err := resolve(args)
	if err != nil {
		return fail(stderr, strings.Join(args[:min(2, len(args))], " "), err)
	}
	name := cmd.Group
	if cmd.Name != "" {
		name += " " + cmd.Name
	}
	pa, err := parseArgs(cmd, rest)
	if err != nil {
		return fail(stderr, name, err)
	}
	root, err := cache.Dir()
	if err != nil {
		return fail(stderr, name, fmt.Errorf("resolving cache directory (set XDG_CACHE_HOME to an absolute writable path): %w", err))
	}
	rt := &providers.Runtime{CacheRoot: root}
	ctx, stop := signal.NotifyContext(context.Background(), stopSignals()...)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	env, err := cmd.Run(ctx, rt, pa)
	if err != nil {
		return fail(stderr, name, err)
	}
	if err := envelope.Write(stdout, env); err != nil {
		return fail(stderr, name, err)
	}
	return ExitOK
}

// Run is Main with an injected runtime (tests).
func Run(ctx context.Context, rt *providers.Runtime, args []string, stdout, stderr io.Writer) int {
	cmd, rest, err := resolve(args)
	if err != nil {
		return fail(stderr, "", err)
	}
	pa, err := parseArgs(cmd, rest)
	if err != nil {
		return fail(stderr, cmd.Group, err)
	}
	env, err := cmd.Run(ctx, rt, pa)
	if err != nil {
		return fail(stderr, cmd.Group, err)
	}
	if err := envelope.Write(stdout, env); err != nil {
		return fail(stderr, cmd.Group, err)
	}
	return ExitOK
}

func resolve(args []string) (providers.Command, []string, error) {
	group := args[0]
	var inGroup []providers.Command
	for _, c := range providers.Registry() {
		if c.Group == group {
			inGroup = append(inGroup, c)
		}
	}
	if len(inGroup) == 0 {
		return providers.Command{}, nil, &providers.UsageError{Msg: "unknown command " + quote(group) + "; run pill-legal --help"}
	}
	if len(inGroup) == 1 && inGroup[0].Name == "" {
		return inGroup[0], args[1:], nil
	}
	if len(args) < 2 {
		return providers.Command{}, nil, &providers.UsageError{Msg: group + " needs a subcommand: " + subNames(inGroup)}
	}
	for _, c := range inGroup {
		if c.Name == args[1] {
			return c, args[2:], nil
		}
	}
	return providers.Command{}, nil, &providers.UsageError{Msg: "unknown " + group + " subcommand " + quote(args[1]) + "; expected " + subNames(inGroup)}
}

func subNames(cs []providers.Command) string {
	var n []string
	for _, c := range cs {
		n = append(n, c.Name)
	}
	return strings.Join(n, "|")
}

// parseArgs accepts --flag value / --flag=value anywhere, only for the
// command's declared flags. "--" ends flag parsing.
func parseArgs(c providers.Command, in []string) (providers.Args, error) {
	allowed := map[string]bool{}
	for _, f := range c.Flags {
		allowed[f] = true
	}
	a := providers.Args{Flags: map[string]string{}}
	for i := 0; i < len(in); i++ {
		s := in[i]
		if s == "--" {
			a.Pos = append(a.Pos, in[i+1:]...)
			break
		}
		if strings.HasPrefix(s, "--") && len(s) > 2 {
			k, v, hasV := strings.Cut(s[2:], "=")
			if !allowed[k] {
				return a, &providers.UsageError{Msg: "unknown flag --" + k + " for " + c.Usage}
			}
			if _, dup := a.Flags[k]; dup {
				return a, &providers.UsageError{Msg: "flag --" + k + " given twice"}
			}
			if !hasV {
				if i+1 >= len(in) {
					return a, &providers.UsageError{Msg: "flag --" + k + " needs a value"}
				}
				i++
				v = in[i]
			}
			a.Flags[k] = v
			continue
		}
		if strings.HasPrefix(s, "-") && len(s) > 1 {
			return a, &providers.UsageError{Msg: "unknown flag " + s + " for " + c.Usage}
		}
		a.Pos = append(a.Pos, s)
	}
	if len(a.Pos) < c.MinArgs || len(a.Pos) > c.MaxArgs {
		return a, &providers.UsageError{Msg: "usage: pill-legal " + c.Usage}
	}
	for _, r := range c.Required {
		if _, ok := a.Flags[r]; !ok {
			return a, &providers.UsageError{Msg: "flag --" + r + " is required; usage: pill-legal " + c.Usage}
		}
	}
	return a, nil
}

func fail(w io.Writer, command string, err error) int {
	d := envelope.ErrorDetail{Command: command, Message: err.Error()}
	code := ExitInternal
	var ue *providers.UsageError
	var pe *providers.ParseError
	var nf *providers.NotFoundError
	var he *httpx.Error
	switch {
	case errors.As(err, &ue):
		d.Code, code = "usage", ExitUsage
	case errors.As(err, &nf):
		d.Code, code = "not_found", ExitNotFound
	case errors.As(err, &pe):
		d.Code, code = "parse", ExitParse
	case errors.As(err, &he):
		d.Code = he.Code
		d.Message = he.Message
		d.HTTPStatus = he.Status
		d.RetryAfterSeconds = int(he.RetryAfter / time.Second)
		switch he.Code {
		case "http_status", "rate_limited", "challenge":
			code = ExitUpstream
			if he.Status == 404 || he.Status == 410 {
				d.Code, code = "not_found", ExitNotFound
			}
		case "parse", "too_large":
			code = ExitParse
		default:
			code = ExitNetwork
		}
	default:
		d.Code = "internal"
	}
	envelope.WriteError(w, d)
	return code
}

func quote(s string) string {
	if len(s) > 60 {
		s = s[:60]
	}
	return fmt.Sprintf("%q", s)
}

// Help renders usage for every command.
func Help(version string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "pill-legal %s — read-only lookups against official legal data services\n\nUsage:\n", version)
	cmds := providers.Registry()
	for _, c := range cmds {
		fmt.Fprintf(&b, "  pill-legal %s\n", c.Usage)
	}
	b.WriteString("\nGlobal: --version, --help\nOutput: one JSON envelope on stdout; structured JSON error on stderr with non-zero exit.\nSee SECURITY.md for every outbound domain.\n")
	return b.String()
}
