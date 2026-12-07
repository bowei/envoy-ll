package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/envoy-little-lang/ell/internal/decompiler"
	"github.com/envoy-little-lang/ell/internal/diag"
	"github.com/envoy-little-lang/ell/internal/envoyio"
	"github.com/envoy-little-lang/ell/internal/schema"
)

func printInspectUsage(w io.Writer) {
	_, _ = io.WriteString(w, `Usage:
  ell inspect (--admin-url <url> | --xds-server <host:port> --node-id <id>) [flags]

Pull live Envoy configuration from an Envoy Admin /config_dump HTTP endpoint or
an xDS v3 SotW ADS gRPC control plane and decompile it to canonical .ell.

Flags:
  --admin-url <url>             Envoy Admin base URL (e.g., http://127.0.0.1:9901)
  --xds-server <host:port>      Envoy xDS v3 SotW ADS gRPC server address
  --node-id <id>                Envoy core.v3.Node.id (required with --xds-server)
  --node-cluster <name>         Optional Envoy core.v3.Node.cluster (with --xds-server)
  --timeout <duration>          End-to-end HTTP or gRPC collection timeout (default: 10s)
  --tls                         Enable TLS for --xds-server or require HTTPS for --admin-url
  --ca-cert <path>              PEM CA certificate bundle for TLS verification
  --include-eds                 Include EDS resources (default: false for Admin, true for ADS)
  --include-static              Include static resources from /config_dump (default: true)
  --include-dynamic             Include dynamic active resources from /config_dump (default: true)
  -o <path>                     Write output atomically to path (default: stdout)
  --descriptor-set <pb>         Additional FileDescriptorSet .pb file (repeatable)
  --no-sugar                    Emit pure Tier-2 typed blocks instead of Tier-1 sugar
  --no-aliases                  Disable automatic %type_alias shortening
  --no-let                      Disable automatic %let deduplication
  --no-string-split             Disable automatic long-string splitting
  --merge-comments <file.ell>   Re-attach comments from an existing .ell file
  --stats                       Print Tier-1/2/3 coverage summary to stderr
  --diag-format <fmt>           Diagnostic format on stderr: text, json, sarif (default: text)
  --color <mode>                ANSI color mode: auto, always, never (default: auto)
  -h, --help                    Show help
`)
}

func runInspect(ctx context.Context, args []string, ioCfg IO, gopts globalOpts) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	var (
		adminURL          string
		xdsServer         string
		nodeID            string
		nodeCluster       string
		timeout           time.Duration
		useTLS            bool
		caCertPath        string
		includeEDS        trackedBoolFlag
		includeStatic     bool
		includeDynamic    bool
		outPath           string
		descriptorSets    stringSliceFlag
		noSugar           bool
		noAliases         bool
		noLet             bool
		noStringSplit     bool
		mergeCommentsPath string
		showStats         bool
	)
	fs.StringVar(&adminURL, "admin-url", "", "Envoy Admin HTTP/HTTPS base URL")
	fs.StringVar(&xdsServer, "xds-server", "", "Envoy xDS v3 SotW ADS gRPC server address")
	fs.StringVar(&nodeID, "node-id", "", "Envoy core.v3.Node.id (required for --xds-server)")
	fs.StringVar(&nodeCluster, "node-cluster", "", "optional Envoy core.v3.Node.cluster")
	fs.DurationVar(&timeout, "timeout", envoyio.DefaultAdminTimeout, "end-to-end collection timeout")
	fs.BoolVar(&useTLS, "tls", false, "enable TLS for gRPC or require HTTPS for admin URL")
	fs.StringVar(&caCertPath, "ca-cert", "", "optional PEM CA certificate bundle")
	fs.Var(&includeEDS, "include-eds", "include EDS resources (default: false for Admin, true for ADS)")
	fs.BoolVar(&includeStatic, "include-static", true, "include static resources from config_dump")
	fs.BoolVar(&includeDynamic, "include-dynamic", true, "include dynamic active resources from config_dump")
	fs.StringVar(&outPath, "o", "", "output file path")
	fs.Var(&descriptorSets, "descriptor-set", "protobuf FileDescriptorSet path")
	fs.BoolVar(&noSugar, "no-sugar", false, "emit Tier-2 typed blocks instead of Tier-1 sugar")
	fs.BoolVar(&noAliases, "no-aliases", false, "disable automatic %type_alias shortening")
	fs.BoolVar(&noLet, "no-let", false, "disable automatic %let deduplication")
	fs.BoolVar(&noStringSplit, "no-string-split", false, "disable automatic long-string splitting")
	fs.StringVar(&mergeCommentsPath, "merge-comments", "", "existing .ell file whose comments should be preserved")
	fs.BoolVar(&showStats, "stats", false, "print decompilation tier stats to stderr")
	diagFmtStr, colorStr := registerCommonDiagFlags(fs, gopts)

	positionals, help, err := parseFlagsInterspersed(fs, args)
	if help {
		printInspectUsage(ioCfg.Stdout)
		return ExitOK
	}
	if err != nil {
		return finishOutcome(usageErrorOutcome(err.Error(), "run 'ell inspect --help' for usage"), ioCfg, gopts)
	}

	gopts, diagErr := resolveCommonDiagFlags(*diagFmtStr, *colorStr, gopts)
	if diagErr != nil {
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{*diagErr}, usageErr: true}, ioCfg, gopts)
	}

	if len(positionals) > 0 {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("ell inspect takes no positional arguments, got %q", strings.Join(positionals, " ")),
			"specify --admin-url or --xds-server",
		), ioCfg, gopts)
	}

	adminURL = strings.TrimSpace(adminURL)
	xdsServer = strings.TrimSpace(xdsServer)

	if adminURL == "" && xdsServer == "" {
		d := diag.Diagnostic{
			Code:     CodeInvalidAdminURL,
			Severity: diag.SeverityError,
			Message:  "ell inspect requires either --admin-url or --xds-server",
			Hint:     "example: ell inspect --admin-url http://127.0.0.1:9901  or  ell inspect --xds-server 127.0.0.1:18000 --node-id my-node",
		}
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
	}
	if adminURL != "" && xdsServer != "" {
		d := diag.Diagnostic{
			Code:     CodeInvalidAdminURL,
			Severity: diag.SeverityError,
			Message:  "--admin-url and --xds-server are mutually exclusive",
			Hint:     "specify only one live Envoy source per invocation",
		}
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
	}
	if timeout <= 0 {
		return finishOutcome(usageErrorOutcome(
			fmt.Sprintf("--timeout must be positive, got %s", timeout),
			"example: --timeout 10s",
		), ioCfg, gopts)
	}

	reg, regDiags := loadRegistry(descriptorSets)
	if len(regDiags) > 0 {
		return finishOutcome(runOutcome{diags: regDiags}, ioCfg, gopts)
	}

	opts := decompiler.DefaultDecompileOptions()
	opts.Registry = reg
	opts.NoSugar = noSugar
	opts.DisableTypeAliases = noAliases
	opts.DisableLetExtraction = noLet
	opts.DisableStringSplit = noStringSplit
	opts.IncludeStatic = includeStatic
	opts.IncludeDynamic = includeDynamic
	opts.PreserveByteUnits = true

	sources := make(map[string][]byte)

	if adminURL != "" {
		eds := false
		if includeEDS.set {
			eds = includeEDS.val
		}
		client, clientErr := ioCfg.NewAdminClient(envoyio.AdminOptions{
			BaseURL:    adminURL,
			IncludeEDS: eds,
			Timeout:    timeout,
			TLS:        useTLS,
			CACertPath: caCertPath,
		})
		if clientErr != nil {
			return finishOutcome(envoyIOErrorOutcome(clientErr), ioCfg, gopts)
		}

		rawDump, fetchDiags := client.FetchConfigDump(ctx)
		if diag.HasErrors(fetchDiags) {
			return finishOutcome(runOutcome{diags: fetchDiags, sources: sources}, ioCfg, gopts)
		}

		opts.Format = schema.FormatConfigDump
		res, decompDiags := decompiler.Decompile(ctx, rawDump, opts)
		allDiags := append(fetchDiags, decompDiags...)
		return finalizeDecompileOutput(res, allDiags, sources, mergeCommentsPath, showStats, outPath, ioCfg, gopts)
	}

	// SotW ADS gRPC mode (--xds-server).
	if strings.TrimSpace(nodeID) == "" {
		d := diag.Diagnostic{
			Code:     CodeMissingNodeID,
			Severity: diag.SeverityError,
			Message:  "--node-id is required when --xds-server is specified",
			Hint:     "specify a node identifier via --node-id <id>",
		}
		return finishOutcome(runOutcome{diags: []diag.Diagnostic{d}, usageErr: true}, ioCfg, gopts)
	}

	eds := true
	if includeEDS.set {
		eds = includeEDS.val
	}

	adsOpts := envoyio.DefaultADSOptions()
	adsOpts.ServerAddr = xdsServer
	adsOpts.NodeID = nodeID
	adsOpts.NodeCluster = nodeCluster
	adsOpts.IncludeEDS = eds
	adsOpts.Timeout = timeout
	adsOpts.TLS = useTLS
	adsOpts.CACertPath = caCertPath
	adsOpts.Registry = reg

	client, clientErr := ioCfg.NewADSClient(adsOpts)
	if clientErr != nil {
		return finishOutcome(envoyIOErrorOutcome(clientErr), ioCfg, gopts)
	}

	snap, fetchDiags := client.FetchSnapshot(ctx)
	if diag.HasErrors(fetchDiags) || snap == nil {
		return finishOutcome(runOutcome{diags: fetchDiags, sources: sources}, ioCfg, gopts)
	}

	allDiags := append([]diag.Diagnostic(nil), fetchDiags...)

	// Emit a stderr advisory when SDS secrets were retrieved via ADS without
	// echoing any secret payloads.
	if len(snap.SecretNames) > 0 {
		allDiags = append(allDiags, diag.Diagnostic{
			Code:     CodeInfoADSSecretsFetched,
			Severity: diag.SeverityInfo,
			Message: fmt.Sprintf(
				"retrieved %d SDS secret(s) via ADS (%s); treat decompiled output as sensitive material",
				len(snap.SecretNames), strings.Join(snap.SecretNames, ", "),
			),
			Hint: "avoid committing secret material or write output with restricted file permissions",
		})
	}

	res, decompDiags := decompiler.DecompileEnvelopes(ctx, snap.Envelopes, opts)
	allDiags = append(allDiags, decompDiags...)
	return finalizeDecompileOutput(res, allDiags, sources, mergeCommentsPath, showStats, outPath, ioCfg, gopts)
}

func envoyIOErrorOutcome(err error) runOutcome {
	var ioErr *envoyio.IOError
	if errors.As(err, &ioErr) {
		cat := envoyio.ClassifyError(err)
		return runOutcome{
			diags:    []diag.Diagnostic{ioErr.Diagnostic},
			usageErr: cat == envoyio.CategoryUsage,
			envoyErr: cat == envoyio.CategoryEnvoyFailure,
		}
	}
	return runOutcome{
		diags: []diag.Diagnostic{{
			Code:     envoyio.CodeAdminConnError,
			Severity: diag.SeverityError,
			Message:  err.Error(),
		}},
		envoyErr: true,
	}
}
