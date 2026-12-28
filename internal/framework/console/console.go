// Package console is a small Artisan-style CLI kernel: named commands with
// descriptions, a `list` command, and `help <command>`. Each binary (goisan,
// and optionally the app itself) owns a Kernel.
package console

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// Command is one CLI subcommand. Run receives the arguments that follow the
// command name.
type Command struct {
	Name        string
	Description string
	Run         func(ctx context.Context, args []string, out io.Writer) error
}

// Kernel dispatches CLI invocations.
type Kernel struct {
	name     string
	out      io.Writer
	errOut   io.Writer
	commands map[string]Command
}

// New creates a Kernel for the named binary (e.g. "goisan").
func New(name string) *Kernel {
	return &Kernel{
		name:     name,
		out:      os.Stdout,
		errOut:   os.Stderr,
		commands: make(map[string]Command),
	}
}

// SetOutput redirects stdout/stderr (used by tests).
func (k *Kernel) SetOutput(out, errOut io.Writer) {
	if out != nil {
		k.out = out
	}
	if errOut != nil {
		k.errOut = errOut
	}
}

// Register adds commands; duplicate names panic at boot.
func (k *Kernel) Register(cmds ...Command) {
	for _, c := range cmds {
		if c.Name == "" || c.Run == nil {
			panic("console: command requires a name and Run")
		}
		if _, exists := k.commands[c.Name]; exists {
			panic("console: duplicate command " + c.Name)
		}
		k.commands[c.Name] = c
	}
}

// Commands returns all registered commands sorted by name.
func (k *Kernel) Commands() []Command {
	out := make([]Command, 0, len(k.commands))
	for _, c := range k.commands {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Run executes args (without the binary name) and returns a process exit code.
func (k *Kernel) Run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		k.printList()
		return 0
	}
	switch args[0] {
	case "list":
		k.printList()
		return 0
	case "help", "--help", "-h":
		if len(args) > 1 {
			if err := k.printHelp(args[1]); err != nil {
				_, _ = fmt.Fprintf(k.errOut, "%s: %v\n", k.name, err)
				return 1
			}
			return 0
		}
		k.printList()
		return 0
	case "--version", "-v", "version":
		_, _ = fmt.Fprintf(k.out, "%s\n", k.name)
		return 0
	}
	name := args[0]
	cmd, ok := k.commands[name]
	if !ok {
		_, _ = fmt.Fprintf(k.errOut, "%s: command %q is not defined. Run `%s list`.\n", k.name, name, k.name)
		return 1
	}
	if err := cmd.Run(ctx, args[1:], k.out); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(k.errOut, "%s %s: %v\n", k.name, name, err)
		return 1
	}
	return 0
}

func (k *Kernel) printList() {
	_, _ = fmt.Fprintf(k.out, "%s — available commands:\n\n", k.name)
	cmds := k.Commands()
	width := 0
	for _, c := range cmds {
		if len(c.Name) > width {
			width = len(c.Name)
		}
	}
	for _, c := range cmds {
		_, _ = fmt.Fprintf(k.out, "  %-*s  %s\n", width, c.Name, c.Description)
	}
	_, _ = fmt.Fprintf(k.out, "\n  %-*s  %s\n", width, "list", "List all commands")
	_, _ = fmt.Fprintf(k.out, "  %-*s  %s\n", width, "help", "Show help for a command")
}

func (k *Kernel) printHelp(name string) error {
	cmd, ok := k.commands[name]
	if !ok {
		return fmt.Errorf("unknown command %q", name)
	}
	_, _ = fmt.Fprintf(k.out, "Usage: %s %s [arguments]\n\n%s\n", k.name, cmd.Name, cmd.Description)
	return nil
}

// FlagSet builds a flag set wired to the kernel output, ready for commands to
// register flags on. It parses args and returns the remaining positionals.
func FlagSet(name string, out io.Writer, args []string, register func(*flag.FlagSet)) ([]string, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(out)
	if register != nil {
		register(fs)
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	return fs.Args(), nil
}

// UsageError wraps user-input errors so the kernel prints them without a
// stack-trace style prefix. It is optional sugar for commands.
type UsageError struct{ Msg string }

func (u UsageError) Error() string { return u.Msg }

// Usagef builds a UsageError.
func Usagef(format string, args ...any) error {
	return UsageError{Msg: fmt.Sprintf(format, args...)}
}

// TrimArgs removes empty leading arguments left over from shells.
func TrimArgs(args []string) []string {
	i := 0
	for i < len(args) && strings.TrimSpace(args[i]) == "" {
		i++
	}
	return args[i:]
}
