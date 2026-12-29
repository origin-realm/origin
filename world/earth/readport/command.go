package readport

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/origin-realm/origin/world/earth"
	"github.com/origin-realm/origin/world/earth/model"
)

type assetPaths []string

func (a *assetPaths) String() string { return fmt.Sprint([]string(*a)) }

func (a *assetPaths) Set(value string) error {
	*a = append(*a, value)
	return nil
}

// Run is the foreground `soliii-globe serve` command. The listener never
// writes. Only the operator's explicit -pace option starts the native clock.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("soliii-globe serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	archive := flags.String("out", "", "existing native world archive directory (read only)")
	port := flags.Int("port", 18765, "IPv4 loopback port; 0 chooses a free port")
	workers := flags.Int("workers", 0, "native read worker count (0 uses the model default)")
	rate := flags.Float64("pace", 0, "world seconds per wall second (0 is observe only)")
	until := flags.Int("until", 0, "optional last day for -pace; 0 uses the native clock limit")
	webRoot := flags.String("www", "", "optional audited static directory")
	entry := flags.String("entry", "", "relative HTML entry in -www")
	var assets assetPaths
	flags.Var(&assets, "asset", "relative static asset in -www (repeat to allow each file)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *archive == "" || *workers < 0 || *port < 0 || *port > 65535 {
		return fmt.Errorf("serve requires -out, nonnegative -workers, and -port between 0 and 65535")
	}
	if *rate < 0 || math.IsNaN(*rate) || math.IsInf(*rate, 0) || *until < 0 || (*rate == 0 && *until != 0) {
		return fmt.Errorf("-pace must be finite and nonnegative; -until requires positive -pace")
	}
	out, err := filepath.Abs(*archive)
	if err != nil {
		return err
	}
	stat, err := os.Stat(out)
	if err != nil {
		return err
	}
	if !stat.IsDir() {
		return fmt.Errorf("-out must be an archive directory")
	}
	var static http.Handler
	if *webRoot != "" || *entry != "" || len(assets) != 0 {
		if *webRoot == "" || *entry == "" {
			return fmt.Errorf("static mounting requires both -www and -entry")
		}
		static, err = LoadStatic(*webRoot, *entry, assets)
		if err != nil {
			return err
		}
	}
	runner := earth.Runner{Out: out, Workers: *workers}
	start := func(ctx context.Context, c *catalog, report func(error)) <-chan error {
		go watch(ctx, c, out, func() (Snapshot, error) { return openNative(runner) }, report)
		return nil
	}
	if *rate > 0 {
		period := float64(time.Second) * float64(model.SecondsPerDay) / *rate
		if period >= math.MaxInt64 {
			return fmt.Errorf("-pace gives an interval too long for the native clock")
		}
		start = pacing(runner, *rate, *until, time.Duration(max(1, math.Round(period))))
	}
	return serve(ctx, *port, static, start, stdout, stderr)
}

func openNative(runner earth.Runner) (Snapshot, error) {
	session, err := runner.OpenReadSession()
	if err != nil {
		return Snapshot{}, err
	}
	return nativeSnapshot(session), nil
}

func nativeSnapshot(session *earth.ReadSession) Snapshot {
	info := session.Info()
	return Snapshot{
		World:       World{ID: info.AionID, Run: string(info.RunID), Hash: string(info.WorldHash)},
		Coordinates: info.Coordinates, Source: info.Source, HeadDay: info.HeadDay,
		DayRef: session.DayRef, Read: session.Read, ReadWithFlux: session.ReadWithFlux,
		CellAt: func(day, row, col int) (earth.CellRead, *Flux, error) {
			detail, err := session.CellAt(day, row, col)
			return detail.CellRead, detail.Flux, err
		},
	}
}

func serve(ctx context.Context, port int, static http.Handler, start func(context.Context, *catalog, func(error)) <-chan error, stdout, stderr io.Writer) error {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer listener.Close()
	host := listener.Addr().String()
	if err := json.NewEncoder(stdout).Encode(map[string]string{"read": Protocol, "url": "http://" + host, "meta": "http://" + host + route + "meta"}); err != nil {
		return err
	}
	var logLock sync.Mutex
	report := func(err error) {
		logLock.Lock()
		defer logLock.Unlock()
		fmt.Fprintln(stderr, "earth read:", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := newCatalog()
	srv := &http.Server{
		Handler: newServer(host, c, static, report), ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10,
	}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	launched := start(ctx, c, report)
	finished := make(chan error, 1)
	if launched != nil {
		go func() {
			finished <- <-launched
			cancel()
		}()
	}
	err = srv.Serve(listener)
	cancel()
	if launched != nil {
		if clockErr := <-finished; clockErr != nil {
			return clockErr
		}
	}
	if !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
