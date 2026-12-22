// Command berth deploys container images from a terminal or a pipeline.
package main

import (
	"context"
	"os"
	"os/signal"
	"regexp"
	"runtime/debug"
	"syscall"

	"github.com/Goclever-Private-Limited/berth-cli/internal/cli"
)

// version is set by the release build.
var version = ""

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Main(ctx, buildVersion(), os.Args[1:])
	stop()
	os.Exit(code)
}

var released = regexp.MustCompile(`^v\d+\.\d+\.\d+(-(alpha|beta|rc)\.\d+)?$`)

// buildVersion falls back to the module version, so `go install …@v1.2.3` reports itself correctly. A build of any
// other commit is "dev": Go names it v0.0.0-…, which the API would take for a version that is too old.
func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && released.MatchString(info.Main.Version) {
		return info.Main.Version
	}
	return "dev"
}
