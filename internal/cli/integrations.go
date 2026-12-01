package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/primandproper/docent/internal/core"
	"github.com/primandproper/docent/internal/flags"
	"github.com/primandproper/docent/internal/grafana"
	"github.com/primandproper/docent/internal/integration"
	"github.com/primandproper/docent/internal/secrets"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// maxToken bounds what is read as a token: far longer than any real one.
const maxToken = 4096

// errUnknownIntegration is returned for a name that isn't an integration.
var errUnknownIntegration = errors.New("unknown integration")

// integration is what the commands need to know about one integration.
type integrationInfo struct {
	_ struct{}
	// name is what it is called on the command line and in the config.
	name string
	// title is its name as a reader knows it.
	title string
	// token is what its token is called where the reader gets one.
	token string
	// envVar holds the token, ahead of the credential store.
	envVar string
}

// integrations are the integrations there are, in the order they are listed.
var integrations = []integrationInfo{
	{name: flags.LaunchDarkly, title: "LaunchDarkly", token: "access token", envVar: flags.LaunchDarklyTokenEnvVar},
	{name: grafana.Name, title: "Grafana", token: "service account token", envVar: grafana.TokenEnvVar},
}

func (a *application) newIntegrationsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "integrations",
		Short: "List the integrations, or store and remove their tokens.",
		Long: "An integration lets a card show a live fact about what it links to. There are two:\n\n" +
			"  launchdarkly  a feature flag's status, on a `flag` link card\n" +
			"  grafana       an alert rule's state, or whether a dashboard still exists, on a\n" +
			"                `grafana` link card that names an `alert` or a `dashboard`\n\n" +
			"Storing a token is what turns one on. A token is kept in the operating system's\n" +
			"credential store, never in a config file. " + flags.LaunchDarklyTokenEnvVar + " and\n" +
			grafana.TokenEnvVar + ", when set, are used instead.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.listIntegrations(cmd.Context())
		},
	}

	cmd.AddCommand(
		&cobra.Command{
			Use:   "set <name>",
			Short: "Store an integration's token, read from a prompt or from standard input.",
			Long: "Set reads the token from a prompt that doesn't echo, or from standard input when\n" +
				"that isn't a terminal. It is never an argument, so it stays out of shell history:\n\n" +
				"  docent integrations set launchdarkly\n" +
				"  pbpaste | docent integrations set grafana",
			Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return a.setIntegration(cmd.Context(), args[0])
			},
		},
		&cobra.Command{
			Use:   "remove <name>",
			Short: "Remove an integration's stored token.",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return a.removeIntegration(cmd.Context(), args[0])
			},
		},
	)

	return cmd
}

func knownIntegration(name string) (*integrationInfo, error) {
	names := make([]string, 0, len(integrations))

	for i := range integrations {
		if integrations[i].name == name {
			return &integrations[i], nil
		}

		names = append(names, integrations[i].name)
	}

	return nil, fmt.Errorf("%q: %w (there are: %s)", name, errUnknownIntegration, strings.Join(names, ", "))
}

func (a *application) listIntegrations(ctx context.Context) error {
	services, err := a.coreFor("")
	if err != nil {
		return err
	}
	defer services.Close()

	var b strings.Builder

	for i, rows := range [][][2]string{launchDarklyRows(ctx, services), grafanaRows(ctx, services)} {
		if i > 0 {
			b.WriteString("\n")
		}

		b.WriteString(integrations[i].name + "\n")

		for j := range rows {
			fmt.Fprintf(&b, "  %-16s %s\n", rows[j][0], rows[j][1])
		}
	}

	_, err = io.WriteString(a.streams.Stdout, b.String())

	return err
}

// tokenRow says whether an integration has a token and where from. The token
// itself is never part of it. found is false when there is none or it
// couldn't be looked for; failed says which.
func tokenRow(name string, lookup func() (token, source string, err error)) (row string, found, failed bool) {
	switch _, source, err := lookup(); {
	case err != nil:
		return "unknown: " + err.Error(), false, true
	case source != "":
		return "set (" + source + ")", true, false
	default:
		return "not set; store one with `docent integrations set " + name + "`", false, false
	}
}

// launchDarklyRows describes the LaunchDarkly integration: whether it is on
// (it is when it has a token), where the token is from, and where it asks.
func launchDarklyRows(ctx context.Context, services *core.Core) [][2]string {
	configured := services.Config.LaunchDarkly()

	token, found, failed := tokenRow(flags.LaunchDarkly, func() (string, string, error) { return services.LaunchDarklyToken(ctx) })

	// Having a token is what turns the integration on.
	status := "off: it has no token"

	switch {
	case failed:
		status = "unknown: the token couldn't be looked for"
	case found:
		status = "on"
	case configured.Configured():
		status = "off: it is configured, but has no token"
	}

	host := services.LaunchDarklyHost()

	origin, problem := flags.Origin(host)
	if problem != "" {
		origin = host + " (" + problem + ")"
	}

	return [][2]string{{"status", status}, {"token", token}, {"host", origin}}
}

// grafanaRows describes the Grafana integration the same way. It has no host
// of its own, so a token alone isn't enough to ask anything.
func grafanaRows(ctx context.Context, services *core.Core) [][2]string {
	token, found, failed := tokenRow(grafana.Name, func() (string, string, error) { return services.GrafanaToken(ctx) })

	host := services.GrafanaHost()

	origin, problem := grafana.Origin(host)

	switch {
	case host == "":
		origin = "not set; add `integrations.grafana.host` to your config, or set " + grafana.HostEnvVar
	case problem != "":
		origin = host + " (" + problem + ")"
	}

	status := "off: it has no token"

	switch {
	case failed:
		status = "unknown: the token couldn't be looked for"
	case found && host == "":
		status = "off: it has a token, but no host to ask"
	case found && problem != "":
		status = "off: its host can't be used"
	case found:
		status = "on"
	case host != "":
		status = "off: it has a host, but no token"
	}

	return [][2]string{{"status", status}, {"token", token}, {"host", origin}}
}

func (a *application) setIntegration(ctx context.Context, name string) error {
	which, err := knownIntegration(name)
	if err != nil {
		return err
	}

	token, err := a.readSecret(which.title + " " + which.token + ": ")
	if err != nil {
		return err
	}

	switch {
	case token == "":
		return errors.New("no token was given")
	case !integration.ValidToken(token):
		return errors.New("that isn't a token: it has spaces or characters a token can't have")
	}

	services, err := a.coreFor("")
	if err != nil {
		return err
	}
	defer services.Close()

	if err = services.Secrets.SetSecret(ctx, name, token); err != nil {
		return err
	}

	a.log().WithValue("integration", name).Info("stored an integration's token")

	message := "Stored the " + which.title + " token in the credential store.\n"
	if services.Getenv(which.envVar) != "" {
		message += which.envVar + " is also set, and is used ahead of it.\n"
	}

	if name == grafana.Name && services.GrafanaHost() == "" {
		message += "Grafana has no host yet: add `integrations.grafana.host` to your config, or set " + grafana.HostEnvVar + ".\n"
	}

	_, err = io.WriteString(a.streams.Stdout, message)

	return err
}

func (a *application) removeIntegration(ctx context.Context, name string) error {
	which, err := knownIntegration(name)
	if err != nil {
		return err
	}

	services, err := a.coreFor("")
	if err != nil {
		return err
	}
	defer services.Close()

	message := "Removed the " + which.title + " token from the credential store.\n"

	switch err = services.Secrets.DeleteSecret(ctx, name); {
	case errors.Is(err, secrets.ErrNotFound):
		message = "There was no " + which.title + " token in the credential store.\n"
	case err != nil:
		return err
	default:
		a.log().WithValue("integration", name).Info("removed an integration's token")
	}

	_, err = io.WriteString(a.streams.Stdout, message)

	return err
}

// readSecret reads one line without showing it: from a prompt when standard
// input is a terminal, and from standard input as it comes otherwise.
func (a *application) readSecret(prompt string) (string, error) {
	in := a.streams.Stdin
	if in == nil {
		return "", errors.New("there is nowhere to read the token from")
	}

	if file, ok := in.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		fmt.Fprint(a.streams.Stderr, prompt) //nolint:errcheck // best effort

		secret, err := term.ReadPassword(int(file.Fd()))

		fmt.Fprintln(a.streams.Stderr) //nolint:errcheck // best effort

		if err != nil {
			return "", fmt.Errorf("reading the token: %w", err)
		}

		return strings.TrimSpace(string(secret)), nil
	}

	line, err := bufio.NewReader(io.LimitReader(in, maxToken)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("reading the token: %w", err)
	}

	return strings.TrimSpace(line), nil
}

// describeEnvironments renders the environment map in a stable order.
func describeEnvironments(environments map[string]string) string {
	pairs := make([]string, 0, len(environments))
	for from, to := range environments {
		pairs = append(pairs, from+" is "+to)
	}

	sort.Strings(pairs)

	return strings.Join(pairs, ", ")
}
