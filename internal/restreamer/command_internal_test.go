package restreamer

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

const (
	readConfigError = "read configuration"
	downloadCommand = "download"
)

const sampleConfig = "streams:\n  demo: https://example.test/stream.m3u8\n"

func writeConfig(t *testing.T, path, body string) {
	t.Helper()

	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func TestReadConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		create    bool
		body      string
		wantError string
	}{
		{
			name:   "explicit YAML configuration",
			create: true,
			body:   sampleConfig,
		},
		{
			name:      "missing explicit file",
			wantError: readConfigError,
		},
		{
			name:      "malformed YAML",
			create:    true,
			body:      "streams: [",
			wantError: readConfigError,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "config.yaml")
			if testCase.create {
				writeConfig(t, path, testCase.body)
			}

			application := &app{config: viper.New()}

			err := application.readConfig(path)
			if testCase.wantError != "" {
				require.ErrorContains(t, err, testCase.wantError)

				return
			}

			require.NoError(t, err)
			require.Equal(t, "https://example.test/stream.m3u8", application.config.GetString("streams.demo"))
		})
	}
}

func TestReadConfigFromHome(t *testing.T) {
	tests := []struct {
		name      string
		create    bool
		wantError string
	}{
		{
			name:   "home default path",
			create: true,
		},
		{
			name:      "missing home configuration",
			wantError: readConfigError,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			variable := "HOME"
			if runtime.GOOS == "windows" {
				variable = "USERPROFILE"
			}

			home := t.TempDir()
			t.Setenv(variable, home)

			if testCase.create {
				directory := filepath.Join(home, ".restreamer")
				require.NoError(t, os.Mkdir(directory, 0o700))
				writeConfig(t, filepath.Join(directory, "restreamer.yaml"), sampleConfig)
			}

			err := (&app{config: viper.New()}).readConfig("")
			if testCase.wantError != "" {
				require.ErrorContains(t, err, testCase.wantError)

				return
			}

			require.NoError(t, err)
		})
	}
}

var rootCommandCases = []struct {
	name      string
	args      []string
	config    bool
	wantError string
}{
	{
		name: "root help without config",
		args: []string{"--help"},
	},
	{
		name: "download help without config",
		args: []string{downloadCommand, "--help"},
	},
	{
		name: "server help without config",
		args: []string{"server", "-h"},
	},
	{
		name:      "unknown command",
		args:      []string{"unknown"},
		wantError: "unknown command",
	},
	{
		name:      "download requires stream ID",
		args:      []string{downloadCommand},
		config:    true,
		wantError: "required flag(s)",
	},
	{
		name:      "unknown stream with shorthand flags",
		args:      []string{downloadCommand, "-s", "missing", "-m", "2", "-b", "0.5"},
		config:    true,
		wantError: "not found in config",
	},
	{
		name:      "invalid download duration",
		args:      []string{downloadCommand, "-s", "demo", "-t", "bad"},
		config:    true,
		wantError: "invalid argument",
	},
	{
		name:      "invalid bandwidth flag",
		args:      []string{downloadCommand, "-m", "bad"},
		wantError: "invalid argument",
	},
	{
		name:      "server bind failure",
		args:      []string{"server", "--http-port=-1"},
		config:    true,
		wantError: "serve HTTP",
	},
}

func TestRootCommand(t *testing.T) {
	t.Parallel()

	for _, testCase := range rootCommandCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			command, err := newRootCommand()
			require.NoError(t, err)
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)

			args := testCase.args
			if testCase.config {
				path := filepath.Join(t.TempDir(), "config.yaml")
				writeConfig(t, path, sampleConfig)
				args = append([]string{"-c", path}, args...)
			}

			command.SetArgs(args)

			err = command.ExecuteContext(t.Context())
			if testCase.wantError != "" {
				require.ErrorContains(t, err, testCase.wantError)

				return
			}

			require.NoError(t, err)
		})
	}
}

func TestServerFlagPrecedence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		config  string
		args    []string
		address string
		port    int
	}{
		{
			name:    "defaults",
			address: "127.0.0.1",
			port:    1230,
		},
		{
			name:    "configuration overrides defaults",
			config:  "server:\n  address: localhost\n  port: 1231\n",
			address: "localhost",
			port:    1231,
		},
		{
			name:    "explicit flags override configuration",
			config:  "server:\n  address: localhost\n  port: 1231\n",
			args:    []string{"-a", "127.0.0.2", "-p", "1232"},
			address: "127.0.0.2",
			port:    1232,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			application := &app{config: viper.New()}
			command, err := application.newServerCommand()
			require.NoError(t, err)
			require.NoError(t, command.ParseFlags(testCase.args))

			if testCase.config != "" {
				path := filepath.Join(t.TempDir(), "config.yaml")
				writeConfig(t, path, testCase.config)
				require.NoError(t, application.readConfig(path))
			}

			require.Equal(t, testCase.address, application.config.GetString("server.address"))
			require.Equal(t, testCase.port, application.config.GetInt("server.port"))
		})
	}
}

func TestDownloadCommandDefaults(t *testing.T) {
	t.Parallel()

	const expectedDuration = 12 * time.Hour

	command, err := (&app{config: viper.New()}).newDownloadCommand()
	require.NoError(t, err)

	duration, err := command.Flags().GetDuration("duration")
	require.NoError(t, err)
	require.Equal(t, expectedDuration, duration)

	directory, err := command.Flags().GetString("download-path")
	require.NoError(t, err)
	require.Equal(t, ".", directory)
}
