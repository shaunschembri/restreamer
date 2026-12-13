package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const mainTestArgs = "RESTREAMER_MAIN_TEST_ARGS"

func TestMainProcess(t *testing.T) {
	t.Parallel()

	if args := os.Getenv(mainTestArgs); args != "" {
		os.Args = append(os.Args[:1], strings.Fields(args)...)

		main()

		return
	}

	tests := []struct {
		name       string
		args       string
		exitCode   int
		wantOutput string
	}{
		{
			name:       "help exits successfully",
			args:       "--help",
			wantOutput: "Available Commands",
		},
		{
			name:       "invalid command exits with failure",
			args:       "unknown",
			exitCode:   1,
			wantOutput: "execute command: unknown command",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			executable, err := os.Executable()
			require.NoError(t, err)

			command := exec.CommandContext(t.Context(), executable, "-test.run=^TestMainProcess$")

			command.Env = append(os.Environ(), mainTestArgs+"="+testCase.args)
			output, err := command.CombinedOutput()

			require.Contains(t, string(output), "Starting restreamer")
			require.Contains(t, string(output), testCase.wantOutput)

			if testCase.exitCode == 0 {
				require.NoError(t, err)

				return
			}

			var exitError *exec.ExitError
			require.ErrorAs(t, err, &exitError)
			require.Equal(t, testCase.exitCode, exitError.ExitCode())
		})
	}
}
