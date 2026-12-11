package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/hosting"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/privatefile"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/webgui"
)

func run() error {
	hosted := flag.String("hosting-manifest", "", "Explicit verified hosting manifest; independent of shadow mode")
	adopt := flag.Bool("adopt-current-state", false, "CLI-only root-authorized recovery-metadata handoff; never restores business state")
	check := flag.Bool("check-ready", false, "Validate current GUI state/session and peer-authenticated helper readiness without a listener")
	root := flag.String("shadow-root", "", "Copied-environment root; production hosting is not enabled")
	listen := flag.String("listen", "127.0.0.1:8320", "Explicit loopback-only GUI listener")
	socket := flag.String("helper", "", "Private helper Unix socket")
	uid := flag.Uint("helper-uid", 0, "Expected helper service UID")
	peers := flag.String("trusted-peers", "", "Comma-separated explicit loopback reverse proxy peers")
	flag.Parse()
	if *hosted != "" {
		if *root != "" || *socket != "" {
			return errors.New("hosted and shadow GUI modes are mutually exclusive")
		}
		m, err := hosting.Load(*hosted, "cpa-gui")
		if err != nil {
			return err
		}
		if err := hosting.ConfirmLegacyExit(m); err != nil {
			return err
		}
		if *adopt {
			if *check {
				return errors.New("adoption and readiness are mutually exclusive")
			}
			ticket, err := hosting.ReadGUIAdoption(m)
			if err != nil {
				return err
			}
			return webgui.AdoptCurrentState(filepath.Join(m.GUIRoot, "data"), ticket.StateSHA, ticket.MetadataSHA)
		}
		if *check {
			s, err := webgui.New(webgui.Options{Data: filepath.Join(m.GUIRoot, "data"), Usage: filepath.Join(m.BusinessRoot, "data/usage.jsonl"), Quota: filepath.Join(m.BusinessRoot, "data/oauth-accounts.json"), Exposed: filepath.Join(m.BusinessRoot, "config/exposed-codex-models.json"), Origin: "https://cpa.chipha.de", Helper: webgui.UnixHelper{Path: m.Helper(), UID: 0}, TrustedPeers: m.TrustedPeers})
			if err != nil {
				return err
			}
			return s.CheckReady(context.Background())
		}
		if err := hosting.ConfirmRuntimeOwner(m); err != nil {
			return err
		}
		return serveGUI(webgui.Options{Data: filepath.Join(m.GUIRoot, "data"), Usage: filepath.Join(m.BusinessRoot, "data/usage.jsonl"), Quota: filepath.Join(m.BusinessRoot, "data/oauth-accounts.json"), Exposed: filepath.Join(m.BusinessRoot, "config/exposed-codex-models.json"), Origin: "https://cpa.chipha.de", Helper: webgui.UnixHelper{Path: m.Helper(), UID: 0}, TrustedPeers: m.TrustedPeers, ScheduledTests: m.Mode == "production"}, m.GUIListen)
	}
	if *adopt || *check {
		return errors.New("GUI adoption/readiness requires verified hosting")
	}
	if !filepath.IsAbs(*root) || filepath.Clean(*root) != *root || *root == "/" || *root == "" || *uid > 4294967295 {
		return errors.New("explicit private shadow root required")
	}
	for _, live := range []string{"/opt/unified-ai-gateway", "/opt/cpa-gui-shadow", "/var/lib/cpa-admin"} {
		if *root == live || strings.HasPrefix(*root, live+"/") {
			return errors.New("GUI shadow refuses known production data paths")
		}
	}
	resolved, err := filepath.EvalSymlinks(*root)
	if err != nil || resolved != *root {
		return errors.New("real shadow root required")
	}
	marker, err := privatefile.Read(filepath.Join(*root, ".cpa-shadow-root"), 128, false)
	if err != nil || strings.TrimSpace(string(marker)) != "cpa-shadow-validation-v1" {
		return errors.New("shadow marker required")
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || host != "127.0.0.1" && host != "::1" {
		return errors.New("loopback GUI listener required")
	}
	var trusted []string
	if *peers != "" {
		trusted = strings.Split(*peers, ",")
	}
	base := filepath.Join(*root, "opt/unified-ai-gateway")
	return serveGUI(webgui.Options{Data: filepath.Join(*root, "opt/cpa-gui-shadow/data"), Usage: filepath.Join(base, "data/usage.jsonl"), Quota: filepath.Join(base, "data/oauth-accounts.json"), Exposed: filepath.Join(base, "config/exposed-codex-models.json"), Origin: "https://cpa.chipha.de", Helper: webgui.UnixHelper{Path: *socket, UID: uint32(*uid)}, TrustedPeers: trusted}, *listen)
}
func serveGUI(options webgui.Options, listen string) error {
	server, err := webgui.New(options)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return errors.New("cannot open shadow GUI listener")
	}
	service := &http.Server{Handler: server, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	if options.ScheduledTests {
		go server.WarmUsageProjection(ctx)
	}
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		server.RunScheduledTests(ctx)
	}()
	defer func() {
		cancel()
		<-workerDone
	}()
	drained := make(chan error, 1)
	go func() { <-ctx.Done(); drained <- service.Shutdown(context.Background()) }()
	err = service.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return <-drained
	}
	return err
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "CPA Go GUI:", err)
		os.Exit(1)
	}
}
