// Package implementation is the implementation resource of the command line:
// get implementation checks whether one type fulfills an interface, list
// implementation lists the types that do.
//
// Fulfillment is structural, the way Go does it, for every language whose
// grammar declares an Interface rule (Go, TypeScript, Java): a type fulfills
// an interface when it has a method of every name the interface declares. It
// is by name only, parameter and return types are not compared.
package implementation

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the implementation commands.
func Resource(c *cli.CLI) []cli.Command {
	var typ, iface string
	return []cli.Command{
		{
			Verb: cli.Get, Kind: "implementation", Key: "interface",
			Short:   "Check whether a type (--type) fulfills an interface by method name, and which methods it misses",
			Example: "  " + cli.Self + " get implementation Store --type Local",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&typ, "type", "", "the type to check")
				_ = cobra.MarkFlagRequired(f, "type") // fails only for a flag not registered
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				got, err := m.GetImplementation(ctx, key, typ)
				if err != nil {
					return nil, err
				}
				return &check{Implementation: got, Fulfills: len(got.Missing) == 0}, nil
			},
		},
		{
			Verb: cli.List, Kind: "implementation",
			Short:   "List the types that fulfill an interface (--interface) by method name",
			Example: "  " + cli.Self + " list implementation --interface Store",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&iface, "interface", "", "the interface")
				_ = cobra.MarkFlagRequired(f, "interface") // fails only for a flag not registered
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				got, err := m.ListImplementation(ctx, iface)
				return (*list)(got), err
			},
		},
	}
}

// locationNote is the note that the interface is declared in more than one
// file, "" when it is not.
func locationNote(iface string, locations []string) string {
	if len(locations) < 2 {
		return ""
	}
	return fmt.Sprintf("Note: %s is itself defined in %d files (%s) -- checked against whichever of them matched first\n",
		iface, len(locations), strings.Join(locations, ", "))
}

// check is what get implementation prints: whether Type fulfills Interface,
// whose methods are Methods, and the methods it is Missing.
type check struct {
	*model.Implementation
	Fulfills bool `json:"fulfills"`
}

// String says whether the type fulfills the interface or what it misses.
func (ch *check) String() string {
	s := fmt.Sprintf("%s fulfills %s (%s)\n", ch.Type, ch.Interface, strings.Join(ch.Methods, ", "))
	if !ch.Fulfills {
		s = fmt.Sprintf("%s does NOT fulfill %s -- missing: %s\n", ch.Type, ch.Interface, strings.Join(ch.Missing, ", "))
	}
	return s + locationNote(ch.Interface, ch.Locations)
}

// Keys is the type when it fulfills the interface, none when it does not.
func (ch *check) Keys() []string {
	if !ch.Fulfills {
		return nil
	}
	return []string{ch.Type}
}

// list is what list implementation prints: the Types that fulfill
// Interface, whose methods are Methods.
type list model.Implementation

// String is a line per type that fulfills the interface.
func (l *list) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d type(s) fulfill %s (%s):\n", len(l.Types), l.Interface, strings.Join(l.Methods, ", "))
	for _, t := range l.Types {
		sb.WriteString(" - " + t + "\n")
	}
	return sb.String() + locationNote(l.Interface, l.Locations)
}

// Keys are the types that fulfill the interface.
func (l *list) Keys() []string { return l.Types }
