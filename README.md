# Restreamer

Restreamer is a Go application that downloads media segments from live and on-demand [HTTP Live Streaming (HLS)](https://en.wikipedia.org/wiki/HTTP_Live_Streaming) playlists. It writes the segments in order to a single HTTP response or file so players that lack HLS support can play compatible streams. The output keeps the source segment format.

## Features

- Supports unencrypted and AES-128 encrypted streams.
- Automatically detects master and media playlists.
- Selects the highest-bandwidth variant that fits both the measured throughput and the configured maximum.

## Quick Start Guide

1. Download and extract the archive for your system from [GitHub Releases](https://github.com/shaunschembri/restreamer/releases), or [build from source](#building-restreamer).
2. Copy the sample [restreamer.yaml](configs/restreamer.yaml) to `~/.restreamer/restreamer.yaml` in your home directory. Add your M3U8 URLs under `streams`, with a unique ID for each. The sample includes a stream named `oceans`.
3. Run either command below. If you saved the file elsewhere, pass its path with `--config`, for example `restreamer --config ./restreamer.yaml server`.

The commands assume `restreamer` is on your PATH. From the directory containing the binary, you can invoke it as `./restreamer` (`.\restreamer.exe` in PowerShell).

### Using restreamer over HTTP

Run `restreamer server`, then open `http://127.0.0.1:1230/oceans` in your media player. Use the configured stream ID as the URL path.

The server listens on localhost by default. To stream to another device on a trusted LAN, set `--http-address` (or `server.address` in the YAML file) to the host's LAN IP and use that IP in the playback URL. Set the port with `--http-port` (or `server.port`). The built-in server uses plain HTTP without authentication, so keep it off the public internet.

### Using restreamer to download to local storage

```sh
restreamer download --stream-id oceans --duration 1h
```

`--stream-id` (`-s`) is required. `--duration` (`-t`) limits elapsed download time and defaults to 12 hours. The download can finish sooner if it reaches the end of the playlist.

By default, the output is named `<stream-id>_<unix-timestamp>.ts` and saved in the current directory. Use `--download-path` (`-d`) or the YAML key `download.path` to choose an existing directory for the generated file. An explicit `--filename` (`-f`) overrides that directory and the generated name. For example, `--filename ./recordings/oceans.ts` writes to that exact path.

### Global flags

| Flag | Purpose | Default |
| --- | --- | --- |
| `-c`, `--config` | Path to the config file | `~/.restreamer/restreamer.yaml` |
| `-m`, `--max-bandwidth` | Maximum HLS variant bandwidth in mebibits per second (Mibit/s) | `10` |
| `-b`, `--read-buffer` | Segment read buffer size in mebibytes (MiB) | `1` |

Explicit flags override their matching YAML settings. Run `restreamer server --help` or `restreamer download --help` to see all options.

## Building restreamer

Install [Go 1.26.0 or later](https://go.dev/dl/), then run the following commands.

```sh
git clone https://github.com/shaunschembri/restreamer
cd restreamer
go build -o restreamer ./cmd/restreamer
```

On Windows, use `go build -o restreamer.exe ./cmd/restreamer`. For a cross-build targeting Linux ARMv6 with hardware floating point, run `GOOS=linux GOARCH=arm GOARM=6 go build -o restreamer ./cmd/restreamer`. See the [Go documentation for supported targets](https://go.dev/doc/install/source#environment).

Run the test suite with `go test ./...` or `make test`.

## Releases

Push a version tag such as `v0.9.2` to run the tests and publish a GitHub release. The tag determines the version. Release notes list commits since the previous version tag.

The current release workflow builds archives for Linux (386, amd64, armv5, armv6, armv7, arm64, mips and mipsle), Windows (386, amd64 and arm64), and macOS (amd64 and arm64). Linux MIPS archives come in hard-float and soft-float variants. Linux ARMv5 uses software floating point, while ARMv6 and ARMv7 use hardware floating point. Each release includes SHA-256 checksums. With GoReleaser v2 installed, run `make snapshot` to build the same archives locally without publishing them.

## Using the library in your code

The [restream package](pkg/restream) writes segments to the `io.Writer` you provide. Pass a context to `Start` to control how long it runs. The example below saves the same on-demand stream used by the sample config.

```go
package main

import (
	"context"
	"errors"
	"log"
	"os"

	"github.com/shaunschembri/restreamer/pkg/restream"
)

func main() {
	file, err := os.Create("oceans.ts")
	if err != nil {
		log.Fatal(err)
	}

	restreamer := restream.Restream{
		Writer: file,
	}

	streamErr := restreamer.Start(context.Background(), "https://playertest.longtailvideo.com/adaptive/oceans_aes/oceans_aes.m3u8")
	if err := errors.Join(streamErr, file.Close()); err != nil {
		log.Fatal(err)
	}
}
```

## Future work

- Support remuxing of the output stream, making it possible to add subtitles and audio streams provided through separate segments.
- Support other adaptive streaming formats such as [MPEG-DASH](https://en.wikipedia.org/wiki/Dynamic_Adaptive_Streaming_over_HTTP).
- Support `SAMPLE-AES` encryption, provided a good example not tied with a proprietary DRM system is available.

## License

Licensed under the [3-Clause BSD License](LICENSE.txt).
