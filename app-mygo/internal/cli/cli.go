// Package cli is the command line of ServerMaster besides the window: `mcp`, `actions`, `call` and `tokens`. The first
// three talk to the running app over the control socket (the approval dialogs are in the app); `tokens` works on the
// app's database directly, which is safe while the app runs (WAL, busy timeout) because the app reads the token list
// on every request.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/vpsmaster/app-mygo/docs"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/vpsmaster/app-mygo/internal/ipc"
	"github.com/vpsmaster/app-mygo/internal/mcp"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/tokens"
)

// Commands are the subcommand names.
var Commands = []string{"mcp", "actions", "call", "tokens", "docs", "plugin"}

// IsCommand says whether the first argument is a subcommand (anything else starts the window).
func IsCommand(arg string) bool {
	for _, c := range Commands {
		if c == arg {
			return true
		}
	}
	return false
}

// Env is what the commands use from the outside; tests replace it.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	Socket         string // default socket path
	DBPath         string // default database path
	Exe            string // path of this program, for the MCP snippet
}

// DefaultEnv is the real environment.
func DefaultEnv() Env {
	exe, _ := os.Executable()
	return Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv,
		Socket: ipc.SocketPath(), DBPath: store.DefaultPath(), Exe: exe}
}

// Run runs a subcommand (args[0] is its name) and returns the exit code: 0 done, 1 failed, 2 wrong usage.
func Run(ctx context.Context, args []string, e Env) int {
	if len(args) == 0 {
		return usage(e)
	}
	var err error
	switch args[0] {
	case "mcp":
		err = runMCP(ctx, args[1:], e)
	case "actions":
		err = runActions(ctx, args[1:], e)
	case "call":
		err = runCall(ctx, args[1:], e)
	case "tokens":
		err = runTokens(args[1:], e)
	case "docs":
		err = runDocs(args[1:], e)
	case "plugin":
		err = runPlugin(args[1:], e)
	default:
		return usage(e)
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.As(err, new(usageError)):
		fmt.Fprintln(e.Stderr, "servermaster:", err)
		return 2
	}
	fmt.Fprintln(e.Stderr, "servermaster:", err)
	return 1
}

type usageError string

func (u usageError) Error() string { return string(u) }

func usage(e Env) int {
	fmt.Fprint(e.Stderr, `usage:
  servermaster                       open the window
  servermaster mcp [--token T]       MCP server on stdin/stdout (for AI tools)
  servermaster actions [--json]      list what the app can do
  servermaster call <domain.op> [--json '{...}']
  servermaster docs [schema|examples|example <name>|path]   the custom command specification
  servermaster plugin lint <dir|package> | test <dir> | pack <dir> [-o file]   tools for writing plugins
  servermaster tokens create <name> [--write] [--actions a,b] [--servers x,y] | list | revoke <name>
the token comes from --token or $SERVERMASTER_TOKEN
`)
	return 2
}

// parse is flag parsing that lets flags and positional arguments mix.
func parse(fs *flag.FlagSet, args []string, e Env) ([]string, error) {
	fs.SetOutput(e.Stderr)
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

type common struct {
	token, socket *string
}

func addCommon(fs *flag.FlagSet, e Env) common {
	return common{
		token:  fs.String("token", "", "access token (default $SERVERMASTER_TOKEN)"),
		socket: fs.String("socket", e.Socket, "control socket of the app"),
	}
}

func (c common) client(e Env) (*ipc.Client, error) {
	tok := *c.token
	if tok == "" && e.Getenv != nil {
		tok = e.Getenv("SERVERMASTER_TOKEN")
		if tok == "" {
			tok = e.Getenv("VPSMASTER_TOKEN") // the name before the rename
		}
	}
	if tok == "" {
		return nil, usageError("no access token: use --token or set SERVERMASTER_TOKEN (make one with `servermaster tokens create <name>`)")
	}
	cl := ipc.NewClient(*c.socket, tok)
	cl.Channel = "cli"
	return cl, nil
}

func runMCP(ctx context.Context, args []string, e Env) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	c := addCommon(fs, e)
	if _, err := parse(fs, args, e); err != nil {
		return err
	}
	cl, err := c.client(e)
	if err != nil {
		return err
	}
	cl.Channel = "mcp"
	return (&mcp.Server{Up: cl, Name: "servermaster"}).Run(ctx, e.Stdin, e.Stdout)
}

func runActions(ctx context.Context, args []string, e Env) error {
	fs := flag.NewFlagSet("actions", flag.ContinueOnError)
	c := addCommon(fs, e)
	asJSON := fs.Bool("json", false, "print JSON")
	if _, err := parse(fs, args, e); err != nil {
		return err
	}
	cl, err := c.client(e)
	if err != nil {
		return err
	}
	list, err := cl.List(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.Stdout, list)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	w := tabwriter.NewWriter(e.Stdout, 0, 4, 2, ' ', 0)
	for _, a := range list {
		fmt.Fprintf(w, "%s\t%s\t%s\n", a.Name, a.Risk, a.Summary)
	}
	return w.Flush()
}

func runCall(ctx context.Context, args []string, e Env) error {
	fs := flag.NewFlagSet("call", flag.ContinueOnError)
	c := addCommon(fs, e)
	body := fs.String("json", "", "arguments as a JSON object (- reads stdin)")
	pos, err := parse(fs, args, e)
	if err != nil {
		return err
	}
	if len(pos) != 1 || !strings.Contains(pos[0], ".") {
		return usageError("usage: servermaster call <domain.op> [--json '{...}']")
	}
	raw := json.RawMessage(*body)
	if *body == "-" {
		b, err := io.ReadAll(e.Stdin)
		if err != nil {
			return err
		}
		raw = b
	}
	if len(raw) > 0 && !json.Valid(raw) {
		return usageError("--json is not valid JSON")
	}
	cl, err := c.client(e)
	if err != nil {
		return err
	}
	res, err := cl.Call(ctx, pos[0], raw)
	if err != nil {
		if code := ipc.CodeOf(err); code != "" {
			return fmt.Errorf("%s: %v", code, err)
		}
		return err
	}
	return printJSON(e.Stdout, res)
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func runTokens(args []string, e Env) error {
	if len(args) == 0 {
		return usageError("usage: servermaster tokens create <name> | list | revoke <name>")
	}
	sub, args := args[0], args[1:]
	fs := flag.NewFlagSet("tokens "+sub, flag.ContinueOnError)
	dbp := fs.String("db", e.DBPath, "the app's database")
	write := fs.Bool("write", false, "the token may call actions that change things (each still asks for approval)")
	acts := fs.String("actions", "", "comma-separated actions it may call: server.list,billing.* (default: all)")
	servers := fs.String("servers", "", "comma-separated server aliases it may touch (default: all)")
	asJSON := fs.Bool("json", false, "print JSON")
	pos, err := parse(fs, args, e)
	if err != nil {
		return err
	}
	need := map[string]int{"create": 1, "revoke": 1, "list": 0}
	n, ok := need[sub]
	if !ok {
		return usageError("usage: servermaster tokens create <name> | list | revoke <name>")
	}
	if len(pos) != n {
		return usageError(fmt.Sprintf("tokens %s: expected %d name argument(s)", sub, n))
	}
	if _, err := os.Stat(*dbp); err != nil && sub != "create" {
		return fmt.Errorf("no ServerMaster database at %s", *dbp)
	}
	if err := os.MkdirAll(filepath.Dir(*dbp), 0o700); err != nil {
		return err
	}
	st, err := store.Open(*dbp)
	if err != nil {
		return err
	}
	defer st.Close()
	ts := tokens.New(st)
	switch sub {
	case "create":
		secret, err := ts.Create(pos[0], tokens.Options{Write: *write, Actions: split(*acts), Servers: split(*servers)})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(e.Stdout, map[string]any{"name": pos[0], "token": secret, "mcp": MCPConfig(e.Exe, secret)})
		}
		fmt.Fprintf(e.Stdout, "token %q created. It is shown only now:\n\n  %s\n\nMCP configuration:\n%s\n", pos[0], secret, mustIndent(MCPConfig(e.Exe, secret)))
	case "list":
		list := ts.List()
		if *asJSON {
			for i := range list {
				list[i].Hash = ""
			}
			return printJSON(e.Stdout, list)
		}
		w := tabwriter.NewWriter(e.Stdout, 0, 4, 2, ' ', 0)
		for _, t := range list {
			fmt.Fprintf(w, "%s\t%s\tactions: %s\tservers: %s\t%s\n", t.Name, map[bool]string{true: "read+write", false: "read-only"}[t.Write],
				orAll(t.Actions), orAll(t.Servers), t.Created.Local().Format("2006-01-02"))
		}
		return w.Flush()
	case "revoke":
		if err := ts.Revoke(pos[0]); err != nil {
			return err
		}
		fmt.Fprintf(e.Stdout, "token %q revoked\n", pos[0])
	}
	return nil
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func orAll(l []string) string {
	if len(l) == 0 {
		return "all"
	}
	return strings.Join(l, ",")
}

// MCPConfig is the entry for the "mcpServers" of an MCP client that starts this program.
func MCPConfig(exe, secret string) map[string]any {
	return map[string]any{"mcpServers": map[string]any{"servermaster": map[string]any{
		"command": exe, "args": []string{"mcp"}, "env": map[string]string{"SERVERMASTER_TOKEN": secret}}}}
}

func mustIndent(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

// MCPSnippet is MCPConfig as indented JSON, for the settings page.
func MCPSnippet(exe, secret string) string { return mustIndent(MCPConfig(exe, secret)) }

// runDocs prints the documentation of the custom commands that is built into the program: the specification
// (default), the JSON Schema of the manifest, the examples. It needs no token and no running app.
func runDocs(args []string, e Env) error {
	what := ""
	if len(args) > 0 {
		what = args[0]
	}
	switch what {
	case "", "spec":
		fmt.Fprint(e.Stdout, docs.Spec())
	case "schema":
		fmt.Fprint(e.Stdout, docs.Schema())
	case "examples":
		for _, n := range docs.Examples() {
			fmt.Fprintln(e.Stdout, n)
		}
	case "example":
		if len(args) < 2 || docs.Example(args[1]) == "" {
			return usageError("docs example <name>: one of " + strings.Join(docs.Examples(), ", "))
		}
		fmt.Fprint(e.Stdout, docs.Example(args[1]))
	case "path":
		fmt.Fprintln(e.Stdout, docs.ShippedPath(e.Exe))
	default:
		return usageError("docs [schema|examples|example <name>|path]")
	}
	return nil
}
