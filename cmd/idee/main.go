package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/AbrahamCete/idee-cli/internal/cli"
	"github.com/AbrahamCete/idee-cli/internal/idee"
	"github.com/AbrahamCete/idee-cli/internal/mcp"
)

var version = ""

func resolveVersion() string {
	if v := strings.TrimSpace(version); v != "" {
		return v
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v := strings.TrimSpace(bi.Main.Version); v != "" && v != "(devel)" {
			return v
		}
		var rev, ts string
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.time":
				ts = s.Value
			}
		}
		if len(rev) >= 12 {
			if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
				return fmt.Sprintf("v0.0.0-%s-%s", parsed.UTC().Format("20060102150405"), rev[:12])
			}
			return rev[:12]
		}
	}
	return "dev"
}

func main() {
	ignoreSIGPIPE()
	log.SetOutput(io.Discard)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	isMCP := len(os.Args) > 1 && os.Args[1] == "mcp"
	grace := 300 * time.Millisecond
	if isMCP {
		grace = 1500 * time.Millisecond
	}
	appDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			stop()
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-appDone:
			case <-timer.C:
				os.Exit(cli.ExitUpstream)
			}
		case <-appDone:
		}
	}()

	var opts []idee.ClientOption
	for _, override := range []struct {
		env    string
		option func(string) idee.ClientOption
	}{
		{idee.ProcessesEnv, idee.WithProcessesBaseURL},
		{idee.FeaturesEnv, idee.WithFeaturesBaseURL},
	} {
		raw, ok := os.LookupEnv(override.env)
		if !ok {
			continue
		}
		validated, err := idee.ValidateLoopbackBaseURL(override.env, raw)
		if err != nil {
			code := cli.WriteErrorContext(ctx, os.Stderr, cli.EffectiveHumanFlag(os.Args[1:]), err)
			close(appDone)
			os.Exit(code)
		}
		opts = append(opts, override.option(validated))
	}

	ver := resolveVersion()
	app := &cli.App{
		Version: ver,
		Client:  idee.NewClient(opts...),
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		RunMCP: func(ctx context.Context, c *idee.Client, in io.Reader, out io.Writer) error {
			return mcp.ServeStdio(ctx, c, ver, in, out)
		},
	}
	code := app.Run(ctx, os.Args[1:])
	close(appDone)
	os.Exit(code)
}
