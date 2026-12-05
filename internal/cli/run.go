package cli

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tuan-nguyenduc/swapsafe/internal/generator"
	"github.com/tuan-nguyenduc/swapsafe/internal/prober"
	"github.com/tuan-nguyenduc/swapsafe/internal/report"
	api "github.com/tuan-nguyenduc/swapsafe/pkg/api/v1alpha1"
)

// sink is one --output value: a format, and where it goes.
type sink struct {
	format string
	path   string // empty means stdout
}

// parseOutputs reads the --output values. Repeating the flag only means
// something if each format can go somewhere of its own, so a value may name
// a file: "sarif=swapsafe.sarif".
func parseOutputs(values []string) ([]sink, error) {
	var sinks []sink
	seen := map[string]bool{}

	for _, v := range values {
		format, path, _ := strings.Cut(v, "=")
		if !slices.Contains(report.Formats(), format) {
			return nil, fmt.Errorf("--output %q: want %s, each optionally followed by =<file>",
				v, strings.Join(report.Formats(), ", "))
		}
		if path == "" && seen[format] {
			return nil, fmt.Errorf("--output %s given twice without a file; "+
				"two formats cannot share stdout", format)
		}
		if path == "" {
			seen[format] = true
		}
		sinks = append(sinks, sink{format: format, path: path})
	}
	return sinks, nil
}

// write renders to the sink's file, or to stdout when it names none.
func (s sink) write(stdout io.Writer, res api.Results, opts report.Options) error {
	if s.path == "" {
		return report.Write(stdout, s.format, res, opts)
	}

	f, err := os.Create(s.path) // #nosec G304 -- the path is the user's own flag
	if err != nil {
		return fmt.Errorf("creating %s: %w", s.path, err)
	}
	if err := report.Write(f, s.format, res, opts); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", s.path, err)
	}
	return nil
}

func newRunCommand() *cobra.Command {
	var (
		in      inputFlags
		opts    prober.Options
		outputs []string
		failOn  string
	)

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Probe both endpoints and report the differences",
		Long: "run sends the same requests to the ingress-nginx endpoint and to the Gateway\n" +
			"endpoint, compares the answers, and reports every difference that matters.\n\n" +
			"It connects to the addresses you give it but presents each route's own\n" +
			"hostname as the Host header and the SNI name, so a Gateway can be checked\n" +
			"before DNS points at it. Nothing is written to any cluster, and only GET,\n" +
			"HEAD and OPTIONS are sent.\n\n" +
			"--baseline and --candidate take a host, a host:port, or a URL. Only the host\n" +
			"and port are used: the scheme of each request comes from the rule that asked\n" +
			"for it, so checking ssl-redirect sends plain HTTP to the same endpoint. With\n" +
			"no port, http goes to 80 and https to 443.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			threshold, err := api.ParseSeverity(failOn)
			if err != nil {
				return fmt.Errorf("--fail-on: %w", err)
			}
			sinks, err := parseOutputs(outputs)
			if err != nil {
				return err
			}

			collected, err := in.collect(cmd.Context())
			if err != nil {
				return err
			}
			gen := generator.Generate(collected.Routes)

			res, err := probe(cmd.Context(), collected, gen, opts)
			if err != nil {
				return err
			}

			reportOpts := report.Options{SourceFile: in.ingressFile}
			for _, s := range sinks {
				if err := s.write(cmd.OutOrStdout(), res, reportOpts); err != nil {
					return err
				}
			}

			if n := exceeds(res.Findings, threshold); n > 0 {
				return exitError{
					code: ExitFindings,
					msg:  fmt.Sprintf("%d findings at or above %s", n, threshold),
				}
			}
			return nil
		},
	}

	in.register(cmd)
	f := cmd.Flags()
	f.StringVar(&opts.Baseline, "baseline", "", "ingress-nginx address to connect to, e.g. 203.0.113.10")
	f.StringVar(&opts.Candidate, "candidate", "", "Gateway address to connect to, e.g. 203.0.113.20")
	f.StringSliceVar(&outputs, "output", []string{report.FormatTable},
		"output format, repeatable, and each may name a file: "+
			strings.Join(report.Formats(), ", ")+"; for example --output table --output sarif=out.sarif")
	f.StringVar(&failOn, "fail-on", string(api.SeverityCritical),
		"exit 2 when a finding reaches this severity: critical, major, minor, info")
	f.IntVar(&opts.Concurrency, "concurrency", prober.DefaultConcurrency, "requests in flight at once")
	f.Float64Var(&opts.RatePerSecond, "rate", prober.DefaultRatePerSecond, "requests per second, per endpoint")
	f.DurationVar(&opts.Timeout, "timeout", prober.DefaultTimeout, "per-request timeout")
	f.BoolVar(&opts.InsecureSkipVerify, "insecure-skip-verify", false, "do not verify TLS certificates")
	f.BoolVar(&opts.AllowUnsafeMethods, "allow-unsafe-methods", false,
		"send methods that can change state on a live system")
	f.BoolVar(&opts.CheckBodies, "check-bodies", false,
		"probe the baseline twice per request to find bodies that are not stable, at one extra request each")
	f.BoolVar(&opts.IncludeBodies, "include-bodies", false,
		"keep up to 4 KiB of each response body in the report")

	_ = cmd.MarkFlagRequired("baseline")
	_ = cmd.MarkFlagRequired("candidate")

	return cmd
}
