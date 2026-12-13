package restreamer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

const (
	mediaPath            = "/media.m3u8"
	newsURL              = "https://example.test/news"
	combinedSegments     = "firstsecond"
	invalidStreamIDError = "invalid stream id"
	newsPath             = "/news"
	newsID               = "news"
)

const testVOD = "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nfirst.ts\n#EXTINF:1,\nsecond.ts\n#EXT-X-ENDLIST\n"

func appTestServer(t *testing.T, missingSecond bool) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case mediaPath:
			_, _ = io.WriteString(writer, testVOD)
		case "/master.m3u8":
			_, _ = io.WriteString(writer, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1048576\nmedia.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=1048577\nmissing.m3u8\n")
		case "/first.ts":
			_, _ = io.WriteString(writer, "first")
		case "/second.ts":
			if missingSecond {
				http.NotFound(writer, req)

				return
			}

			_, _ = io.WriteString(writer, "second")
		default:
			http.NotFound(writer, req)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

func TestStreamURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		streams map[string]string
		id      string
		want    string
		found   bool
	}{
		{
			name:    "configured stream",
			streams: map[string]string{newsID: newsURL},
			id:      newsID,
			want:    newsURL,
			found:   true,
		},
		{
			name:    "unknown stream",
			streams: map[string]string{newsID: newsURL},
			id:      "other",
		},
		{
			name:    "stream names match lookup case",
			streams: map[string]string{newsID: newsURL},
			id:      "News",
		},
		{
			name: "no configured streams",
			id:   newsID,
		},
		{
			name:    "configured empty URL is present",
			streams: map[string]string{newsID: ""},
			id:      newsID,
			found:   true,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			application := &app{config: viper.New()}
			application.config.Set("streams", testCase.streams)

			got, found := application.streamURL(testCase.id)
			require.Equal(t, testCase.want, got)
			require.Equal(t, testCase.found, found)
		})
	}
}

func TestAppStart(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		path      string
		want      string
		wantError string
	}{
		{
			name: "config bandwidth converted to bits per second",
			path: "/master.m3u8",
			want: combinedSegments,
		},
		{
			name:      "library error gains application context",
			path:      "/missing.m3u8",
			wantError: "restreamer error",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := appTestServer(t, false)
			application := &app{config: viper.New()}
			application.config.Set("max-bandwidth", 1.0)
			application.config.Set("read-buffer", 0.5)

			var output bytes.Buffer

			err := application.start(t.Context(), &output, server.URL+testCase.path)
			if testCase.wantError != "" {
				require.ErrorContains(t, err, testCase.wantError)
			} else {
				require.NoError(t, err)
			}

			require.Equal(t, testCase.want, output.String())
		})
	}
}

var downloadCases = []struct {
	name        string
	id          string
	path        string
	args        []string
	explicit    string
	flagDir     bool
	missingPart bool
	want        string
	wantError   string
	wantFile    bool
}{
	{
		name:     "generated filename in configured directory",
		id:       newsID,
		path:     mediaPath,
		want:     combinedSegments,
		wantFile: true,
	},
	{
		name:     "flag overrides configured output directory",
		id:       newsID,
		path:     mediaPath,
		flagDir:  true,
		want:     combinedSegments,
		wantFile: true,
	},
	{
		name:     "explicit filename used verbatim",
		id:       newsID,
		path:     mediaPath,
		explicit: "custom.ts",
		want:     combinedSegments,
		wantFile: true,
	},
	{
		name:      "unknown stream creates no file",
		id:        newsID,
		wantError: "not found in config",
	},
	{
		name:      "slash rejected for generated filename",
		id:        "nested/news",
		path:      mediaPath,
		wantError: invalidStreamIDError,
	},
	{
		name:      "backslash rejected for generated filename",
		id:        "nested\\news",
		path:      mediaPath,
		wantError: invalidStreamIDError,
	},
	{
		name:      "dot rejected for generated filename",
		id:        ".",
		path:      mediaPath,
		wantError: invalidStreamIDError,
	},
	{
		name:      "dot-dot rejected for generated filename",
		id:        "..",
		path:      mediaPath,
		wantError: invalidStreamIDError,
	},
	{
		name:      "file creation failure",
		id:        newsID,
		path:      mediaPath,
		explicit:  "missing/custom.ts",
		wantError: "cannot open file",
	},
	{
		name:      "expired duration propagates playlist startup error",
		id:        newsID,
		path:      mediaPath,
		args:      []string{"-t", "0s"},
		wantError: "context deadline exceeded",
		wantFile:  true,
	},
	{
		name:        "stream error preserves written bytes",
		id:          newsID,
		path:        mediaPath,
		missingPart: true,
		want:        "first",
		wantError:   "status code 404",
		wantFile:    true,
	},
}

func TestDownload(t *testing.T) {
	t.Parallel()

	for _, testCase := range downloadCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := appTestServer(t, testCase.missingPart)
			configDir := t.TempDir()
			flagDir := t.TempDir()
			explicitDir := t.TempDir()
			application := &app{config: viper.New()}
			configPath := filepath.Join(t.TempDir(), "config.yaml")
			writeConfig(t, configPath, fmt.Sprintf("download:\n  path: %q\n", configDir))
			require.NoError(t, application.readConfig(configPath))

			if testCase.path != "" {
				application.config.Set("streams", map[string]string{testCase.id: server.URL + testCase.path})
			}

			command, err := application.newDownloadCommand()
			require.NoError(t, err)
			command.SetOut(io.Discard)
			command.SetErr(io.Discard)

			args := append([]string{"-s", testCase.id}, testCase.args...)

			pattern := filepath.Join(configDir, testCase.id+"_*.ts")
			if testCase.flagDir {
				args = append(args, "-d", flagDir)
				pattern = filepath.Join(flagDir, testCase.id+"_*.ts")
			}

			if testCase.explicit != "" {
				pattern = filepath.Join(explicitDir, filepath.FromSlash(testCase.explicit))
				args = append(args, "-f", pattern)
			}

			command.SetArgs(args)

			err = command.ExecuteContext(t.Context())
			if testCase.wantError != "" {
				require.ErrorContains(t, err, testCase.wantError)
			} else {
				require.NoError(t, err)
			}

			checkDownloadedFile(t, pattern, testCase.wantFile, testCase.want)
		})
	}
}

func checkDownloadedFile(t *testing.T, pattern string, wantFile bool, want string) {
	t.Helper()

	matches, err := filepath.Glob(pattern)
	require.NoError(t, err)

	if !wantFile {
		require.Empty(t, matches)

		return
	}

	require.Len(t, matches, 1)
	body, err := os.ReadFile(matches[0])
	require.NoError(t, err)
	require.Equal(t, want, string(body))
}

var httpStreamCases = []struct {
	name        string
	id          string
	path        string
	cancel      bool
	missingPart bool
	status      int
	want        string
}{
	{
		name:   "unknown stream",
		id:     "/unknown",
		status: http.StatusNotFound,
		want:   "404 page not found\n",
	},
	{
		name:   "root without stream ID",
		id:     "/",
		status: http.StatusNotFound,
		want:   "404 page not found\n",
	},
	{
		name:   "successful response",
		id:     newsPath,
		path:   mediaPath,
		status: http.StatusOK,
		want:   combinedSegments,
	},
	{
		name:   "upstream fails before first write",
		id:     newsPath,
		path:   "/missing.m3u8",
		status: http.StatusBadGateway,
		want:   "Unable to start stream\n",
	},
	{
		name:        "upstream fails after output starts",
		id:          newsPath,
		path:        mediaPath,
		missingPart: true,
		status:      http.StatusOK,
		want:        "first",
	},
	{
		name:   "canceled client receives no error body",
		id:     newsPath,
		path:   mediaPath,
		cancel: true,
		status: http.StatusOK,
	},
}

func TestHTTPStream(t *testing.T) {
	t.Parallel()

	for _, testCase := range httpStreamCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := appTestServer(t, testCase.missingPart)
			application := &app{config: viper.New()}
			application.config.Set("streams", map[string]string{newsID: server.URL + testCase.path})

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if testCase.cancel {
				cancel()
			}

			req := httptest.NewRequestWithContext(ctx, http.MethodGet, testCase.id, nil)
			recorder := httptest.NewRecorder()
			application.httpStream(recorder, req)

			require.Equal(t, testCase.status, recorder.Code)
			require.Equal(t, testCase.want, recorder.Body.String())
		})
	}
}

type testHTTPWriter struct {
	*httptest.ResponseRecorder

	written int
	err     error
}

func (writer testHTTPWriter) Write([]byte) (int, error) {
	return writer.written, writer.err
}

func TestResponseWriter(t *testing.T) {
	t.Parallel()

	writeFailure := errors.New("client write failure")

	tests := []struct {
		name    string
		written int
		err     error
	}{
		{
			name:    "successful write",
			written: 5,
		},
		{
			name:    "partial write with error",
			written: 2,
			err:     writeFailure,
		},
		{
			name: "failed initial write",
			err:  writeFailure,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			writer := responseWriter{ResponseWriter: testHTTPWriter{ResponseRecorder: httptest.NewRecorder(), written: testCase.written, err: testCase.err}}
			written, err := writer.Write([]byte("media"))

			require.True(t, writer.started)
			require.Equal(t, testCase.written, written)

			if testCase.err != nil {
				require.ErrorIs(t, err, testCase.err)
				require.ErrorContains(t, err, "write response")

				return
			}

			require.NoError(t, err)
		})
	}
}
