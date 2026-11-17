package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
)

// servermaster plugin lint|test|pack: the tools for writing a plugin. They work on files and never touch the app, the
// network or the installed plugins (installing is done in the app's plugins page).

const pluginUsage = "usage: servermaster plugin lint <dir|package> [--json] | test <dir> | pack <dir> [-o file]"

func runPlugin(args []string, e Env) error {
	if len(args) == 0 {
		return usageError(pluginUsage)
	}
	switch args[0] {
	case "lint":
		return runPluginLint(args[1:], e)
	case "test":
		return runPluginTest(args[1:], e)
	case "pack":
		return runPluginPack(args[1:], e)
	}
	return usageError(pluginUsage)
}

// appActionNames are the actions the app has of its own, for the "name taken" check.
func appActionNames() []string {
	var out []string
	for _, a := range actions.Default(&actions.Env{}).List() {
		out = append(out, a.Name())
	}
	return out
}

func runPluginLint(args []string, e Env) error {
	fs := flag.NewFlagSet("plugin lint", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the findings as JSON")
	pos, err := parse(fs, args, e)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError("usage: servermaster plugin lint <dir|package> [--json]")
	}
	opt := plugin.LintOptions{ExistingActions: appActionNames()}
	var found []plugin.Finding
	fi, err := os.Stat(pos[0])
	if err != nil {
		return err
	}
	if fi.IsDir() {
		found = plugin.LintDir(pos[0], opt)
	} else {
		st := &pkg.Store{Root: filepath.Join(os.TempDir(), "servermaster-lint-unused")}
		c, cerr := st.FromArchiveFile(pos[0])
		if cerr != nil {
			var fe *pkg.FindingsError
			if errors.As(cerr, &fe) {
				for _, p := range fe.Problems {
					found = append(found, plugin.Finding{Severity: plugin.SevError, Code: "package", Message: p})
				}
			} else {
				return cerr
			}
		} else {
			defer c.Close()
			found = plugin.LintDir(c.Dir, opt)
			if c.Review.Danger {
				found = append(found, plugin.Finding{Severity: plugin.SevInfo, Code: "dangerous", Message: "the package runs third-party code (" + strings.Join(c.Review.Reasons, ", ") + "): users get a risk confirmation when they import it"})
			}
		}
	}
	errs := 0
	for _, f := range found {
		if f.Severity == plugin.SevError {
			errs++
		}
	}
	if *asJSON {
		if found == nil {
			found = []plugin.Finding{}
		}
		b, _ := json.MarshalIndent(map[string]any{"ok": errs == 0, "errors": errs, "findings": found}, "", "  ")
		fmt.Fprintln(e.Stdout, string(b))
	} else {
		for _, f := range found {
			fmt.Fprintln(e.Stdout, f.String())
		}
		if errs == 0 {
			fmt.Fprintln(e.Stdout, "ok: no errors")
		}
	}
	if errs > 0 {
		return fmt.Errorf("%d errors", errs)
	}
	return nil
}

func runPluginTest(args []string, e Env) error {
	fs := flag.NewFlagSet("plugin test", flag.ContinueOnError)
	pos, err := parse(fs, args, e)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError("usage: servermaster plugin test <dir>")
	}
	res, err := plugin.RunTestsDir(pos[0])
	if err != nil {
		return err
	}
	failed := 0
	for _, r := range res {
		if r.Pass {
			fmt.Fprintf(e.Stdout, "pass  %s: %s (%d requests, %s)\n", r.File, r.Case, r.Requests, r.Duration.Round(1e6))
			continue
		}
		failed++
		fmt.Fprintf(e.Stdout, "FAIL  %s: %s\n", r.File, r.Case)
		for _, f := range r.Failures {
			fmt.Fprintf(e.Stdout, "      %s\n", f)
		}
	}
	if len(res) == 0 {
		fmt.Fprintln(e.Stdout, "no tests: add tests/*.yaml")
		return nil
	}
	fmt.Fprintf(e.Stdout, "%d cases, %d failed\n", len(res), failed)
	if failed > 0 {
		return fmt.Errorf("%d cases failed", failed)
	}
	return nil
}

func runPluginPack(args []string, e Env) error {
	fs := flag.NewFlagSet("plugin pack", flag.ContinueOnError)
	out := fs.String("o", "", "output file (default <id>-<version>.zip in the current directory)")
	pos, err := parse(fs, args, e)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return usageError("usage: servermaster plugin pack <dir> [-o file]")
	}
	st := &pkg.Store{Root: filepath.Join(os.TempDir(), "servermaster-pack-unused")}
	p, err := st.Pack(pos[0])
	if err != nil {
		return err
	}
	name := *out
	if name == "" {
		name = fmt.Sprintf("%s-%s.zip", p.ID, p.Version)
	}
	if err := os.WriteFile(name, p.Zip, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(e.Stdout, "%s\n  %d files, %d bytes\n  package hash (content): %s\n  zip SHA-256:            %s\n", name, len(p.Files), len(p.Zip), p.Hash, p.ZipSHA256)
	return nil
}
