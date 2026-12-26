package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	runtimeDebug "runtime/debug"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/sagernet/sing-box"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/experimental/deprecated"
	"github.com/sagernet/sing-box/include"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common"
	E "github.com/sagernet/sing/common/exceptions"
	SJSON "github.com/sagernet/sing/common/json"
	"github.com/sagernet/sing/common/json/badjson"
	"github.com/sagernet/sing/service"
	"github.com/sagernet/sing/service/filemanager"

	"nekobox-mac/internal/hysteriapin"
	"nekobox-mac/internal/masque"
	"nekobox-mac/internal/naive"
	"nekobox-mac/internal/tsubasa"
	"nekobox-mac/internal/whynet"
)

type cliFlags struct {
	command           string
	configPaths       []string
	configDirectories []string
	workingDir        string
	disableColor      bool
	versionNameOnly   bool
}

func parseArgs(args []string) (*cliFlags, error) {
	f := &cliFlags{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-c" || arg == "--config":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("flag %s requires an argument", arg)
			}
			i++
			f.configPaths = append(f.configPaths, args[i])
		case strings.HasPrefix(arg, "--config="):
			f.configPaths = append(f.configPaths, strings.TrimPrefix(arg, "--config="))
		case arg == "-C" || arg == "--config-directory":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("flag %s requires an argument", arg)
			}
			i++
			f.configDirectories = append(f.configDirectories, args[i])
		case strings.HasPrefix(arg, "--config-directory="):
			f.configDirectories = append(f.configDirectories, strings.TrimPrefix(arg, "--config-directory="))
		case arg == "-D" || arg == "--directory":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("flag %s requires an argument", arg)
			}
			i++
			f.workingDir = args[i]
		case strings.HasPrefix(arg, "--directory="):
			f.workingDir = strings.TrimPrefix(arg, "--directory=")
		case arg == "--disable-color":
			f.disableColor = true
		case arg == "-n" || arg == "--name":
			f.versionNameOnly = true
		case arg == "-h" || arg == "--help" || arg == "help":
			f.command = "help"
		case !strings.HasPrefix(arg, "-") && f.command == "":
			f.command = arg
		}
	}
	if f.command == "" {
		f.command = "help"
	}
	if len(f.configPaths) == 0 && len(f.configDirectories) == 0 {
		f.configPaths = []string{"config.json"}
	}
	return f, nil
}

func newBaseContext(disableColor bool) context.Context {
	if disableColor {
		logFactory := log.NewDefaultFactory(context.Background(), log.Formatter{BaseTime: time.Now(), DisableColors: true}, os.Stderr, "", nil, false)
		common.Must(logFactory.Start())
		log.SetStdLogger(logFactory.Logger())
	}

	ctx := service.ContextWith(context.Background(), deprecated.NewStderrManager(log.StdLogger()))

	outbounds := include.OutboundRegistry()
	hysteriapin.Register(outbounds)
	whynet.RegisterOutbound(outbounds)
	masque.RegisterOutbound(outbounds)
	tsubasa.RegisterOutbound(outbounds)
	naive.RegisterOutbound(outbounds)

	return box.Context(
		ctx,
		include.InboundRegistry(),
		outbounds,
		include.EndpointRegistry(),
		include.DNSTransportRegistry(),
		include.ServiceRegistry(),
		include.CertificateProviderRegistry(),
	)
}

type optionsEntry struct {
	path    string
	options option.Options
}

func readConfigAt(ctx context.Context, path string) (*optionsEntry, error) {
	var (
		content []byte
		err     error
	)
	if path == "stdin" {
		content, err = io.ReadAll(os.Stdin)
	} else {
		content, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, E.Cause(err, "read config at ", path)
	}
	opts, err := SJSON.UnmarshalExtendedContext[option.Options](ctx, content)
	if err != nil {
		return nil, E.Cause(err, "decode config at ", path)
	}
	return &optionsEntry{path: path, options: opts}, nil
}

func readConfigAndMerge(ctx context.Context, f *cliFlags) (option.Options, error) {
	var list []*optionsEntry
	for _, p := range f.configPaths {
		entry, err := readConfigAt(ctx, p)
		if err != nil {
			return option.Options{}, err
		}
		list = append(list, entry)
	}
	for _, dir := range f.configDirectories {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return option.Options{}, E.Cause(err, "read config directory at ", dir)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			entry, err := readConfigAt(ctx, filepath.Join(dir, e.Name()))
			if err != nil {
				return option.Options{}, err
			}
			list = append(list, entry)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].path < list[j].path })
	if len(list) == 1 {
		return list[0].options, nil
	}
	var merged SJSON.RawMessage
	var err error
	for _, item := range list {
		merged, err = badjson.MergeJSON(ctx, item.options.RawMessage, merged, false)
		if err != nil {
			return option.Options{}, E.Cause(err, "merge config at ", item.path)
		}
	}
	var out option.Options
	if err := out.UnmarshalJSONContext(ctx, merged); err != nil {
		return option.Options{}, E.Cause(err, "unmarshal merged config")
	}
	return out, nil
}

func printVersion(nameOnly bool) {
	if nameOnly {
		fmt.Println(C.Version)
		return
	}
	var b strings.Builder
	b.WriteString("sing-box version " + C.Version + "\n\n")
	b.WriteString("Environment: " + runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH + "\n")
	if info, ok := runtimeDebug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "-tags":
				if s.Value != "" {
					b.WriteString("Tags: " + s.Value + "\n")
				}
			case "vcs.revision":
				if s.Value != "" {
					b.WriteString("Revision: " + s.Value + "\n")
				}
			}
		}
	}
	if C.CGO_ENABLED {
		b.WriteString("CGO: enabled\n")
	} else {
		b.WriteString("CGO: disabled\n")
	}
	b.WriteString("WhyNet: enabled\n")
	os.Stdout.WriteString(b.String())
}

func runCheck(ctx context.Context, f *cliFlags) error {
	options, err := readConfigAndMerge(ctx, f)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(service.ExtendContext(ctx))
	defer cancel()
	instance, err := box.New(box.Options{
		Context: runCtx,
		Options: options,
	})
	if err != nil {
		return err
	}
	return instance.Close()
}

func createAndStart(ctx context.Context, f *cliFlags) (*box.Box, context.CancelFunc, error) {
	options, err := readConfigAndMerge(ctx, f)
	if err != nil {
		return nil, nil, err
	}
	if f.disableColor {
		if options.Log == nil {
			options.Log = &option.LogOptions{}
		}
		options.Log.DisableColor = true
	}
	runCtx, cancel := context.WithCancel(service.ExtendContext(ctx))
	instance, err := box.New(box.Options{
		Context: runCtx,
		Options: options,
	})
	if err != nil {
		cancel()
		return nil, nil, E.Cause(err, "create service")
	}
	if err := instance.Start(); err != nil {
		cancel()
		_ = instance.Close()
		return nil, nil, E.Cause(err, "start service")
	}
	runtimeDebug.FreeOSMemory()
	return instance, cancel, nil
}

func runService(ctx context.Context, f *cliFlags) error {
	osSignals := make(chan os.Signal, 1)
	signal.Notify(osSignals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(osSignals)

	for {
		instance, cancel, err := createAndStart(ctx, f)
		if err != nil {
			return err
		}
		sig := <-osSignals
		cancel()
		closeCtx, closeCancel := context.WithTimeout(context.Background(), C.FatalStopTimeout)
		done := make(chan struct{})
		go func() {
			_ = instance.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-closeCtx.Done():
			log.Fatal("sing-box did not close in time!")
		}
		closeCancel()
		if sig != syscall.SIGHUP {
			return nil
		}
	}
}

func main() {
	f, err := parseArgs(os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	if f.command == "version" {
		printVersion(f.versionNameOnly)
		return
	}
	if f.command == "help" {
		fmt.Println("sing-box (WhyNet edition)")
		fmt.Println("Usage: sing-box [run|check|version] [-c config.json] [-C config-dir] [-D dir] [--disable-color]")
		return
	}
	ctx := newBaseContext(f.disableColor)
	if f.workingDir != "" {
		if _, err := os.Stat(f.workingDir); err != nil {
			_ = filemanager.MkdirAll(ctx, f.workingDir, 0o777)
		}
		if err := os.Chdir(f.workingDir); err != nil {
			log.Fatal(err)
		}
	}
	switch f.command {
	case "check":
		if err := runCheck(ctx, f); err != nil {
			log.Fatal(err)
		}
	case "run":
		if err := runService(ctx, f); err != nil {
			log.Fatal(err)
		}
	default:
		log.Fatal("unknown command: ", f.command)
	}
}
