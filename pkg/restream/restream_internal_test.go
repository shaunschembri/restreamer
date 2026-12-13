package restream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/shaunschembri/restreamer/pkg/restream/provider"
	"github.com/shaunschembri/restreamer/pkg/restream/provider/hls"
)

const (
	testMediaPath    = "/media.m3u8"
	streamWriteError = "error writing output"
	testMediaPayload = "media"
)

type testProvider struct {
	get func(context.Context, uint32) ([]provider.Segment, time.Duration, error)
}

func (p testProvider) Get(ctx context.Context, bandwidth uint32) ([]provider.Segment, time.Duration, error) {
	return p.get(ctx, bandwidth)
}

func (testProvider) Info() string {
	return "test provider"
}

type finiteTestProvider struct {
	testProvider

	complete bool
}

func (p finiteTestProvider) Complete() bool {
	return p.complete
}

func TestSessionInit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		settings  Restream
		agent     string
		bandwidth uint32
		buffer    int
	}{
		{
			name:      "defaults",
			agent:     "restreamer",
			bandwidth: 10485760,
			buffer:    1048576,
		},
		{
			name:      "explicit values",
			settings:  Restream{UserAgent: "agent", MaxBandwidth: 12345, ReadBufferSize: 64},
			agent:     "agent",
			bandwidth: 12345,
			buffer:    64,
		},
		{
			name:      "partially configured",
			settings:  Restream{ReadBufferSize: 8},
			agent:     "restreamer",
			bandwidth: 10485760,
			buffer:    8,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			stream := &session{Restream: testCase.settings}
			injected := &testProvider{}
			stream.SegmentProvider = injected
			require.NoError(t, stream.init(t.Context(), "not a playlist URL"))
			require.Same(t, injected, stream.SegmentProvider)
			require.Equal(t, testCase.agent, stream.UserAgent)
			require.Equal(t, testCase.bandwidth, stream.MaxBandwidth)
			require.Equal(t, testCase.bandwidth, stream.currentBandwidth)
			require.Equal(t, testCase.buffer, stream.ReadBufferSize)
			require.NotNil(t, stream.segments)
			require.NotNil(t, stream.errors)
		})
	}
}

const twoSegmentPlaylist = "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXTINF:1,\nfirst.ts\n#EXTINF:1,\nsecond.ts\n#EXT-X-ENDLIST\n"

var startHLSCases = []struct {
	name      string
	path      string
	missing   bool
	want      string
	wantError string
}{
	{
		name: "automatically detects and drains media VOD",
		path: testMediaPath,
		want: "firstsecond",
	},
	{
		name: "automatically detects and drains selected master variant",
		path: "/master.m3u8",
		want: "firstsecond",
	},
	{
		name:      "initial playlist failure",
		path:      "/missing.m3u8",
		wantError: "cannot get playlist",
	},
	{
		name:      "malformed playlist",
		path:      "/invalid.m3u8",
		wantError: "failed to decode playlist",
	},
	{
		name:      "worker failure after previous segment",
		path:      testMediaPath,
		missing:   true,
		want:      "first",
		wantError: "status code 404",
	},
}

func TestStartHLS(t *testing.T) {
	t.Parallel()

	for _, testCase := range startHLSCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := newStreamTestServer(t, func(writer http.ResponseWriter, req *http.Request) {
				if req.Header.Get("User-Agent") != "test-agent" {
					t.Errorf("User-Agent = %q", req.Header.Get("User-Agent"))
				}

				switch req.URL.Path {
				case testMediaPath:
					_, _ = io.WriteString(writer, twoSegmentPlaylist)
				case "/master.m3u8":
					_, _ = io.WriteString(writer, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=50\nmedia.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=150\nmissing.m3u8\n")
				case "/invalid.m3u8":
					_, _ = io.WriteString(writer, "not a playlist")
				case "/first.ts":
					_, _ = io.WriteString(writer, "first")
				case "/second.ts":
					if testCase.missing {
						http.NotFound(writer, req)

						return
					}

					_, _ = io.WriteString(writer, "second")
				default:
					http.NotFound(writer, req)
				}
			})

			var output bytes.Buffer

			stream := Restream{Writer: &output, UserAgent: "test-agent", MaxBandwidth: 100, ReadBufferSize: 4}
			err := stream.Start(t.Context(), server.URL+testCase.path)
			checkStreamError(t, err, testCase.wantError, nil)
			require.Equal(t, testCase.want, output.String())
			require.Nil(t, stream.SegmentProvider)
		})
	}
}

var startInjectedProviderCases = []struct {
	name      string
	complete  bool
	poll      bool
	getError  error
	wantCalls int
	wantError string
}{
	{
		name:      "finite provider returns no segments",
		complete:  true,
		wantCalls: 1,
	},
	{
		name:      "provider error is wrapped",
		getError:  errors.ErrUnsupported,
		wantCalls: 1,
		wantError: "stream failed",
	},
	{
		name:      "provider without completion is polled until cancellation",
		poll:      true,
		wantCalls: 2,
	},
}

func TestStartInjectedProvider(t *testing.T) {
	t.Parallel()

	for _, testCase := range startInjectedProviderCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				calls := 0
				stub := testProvider{get: func(_ context.Context, bandwidth uint32) ([]provider.Segment, time.Duration, error) {
					require.EqualValues(t, 123, bandwidth)

					calls++
					if testCase.poll && calls == 2 {
						cancel()

						return nil, 0, ctx.Err()
					}

					return nil, time.Second, testCase.getError
				}}

				stream := Restream{Writer: io.Discard, MaxBandwidth: 123, SegmentProvider: stub}
				if !testCase.poll {
					stream.SegmentProvider = finiteTestProvider{testProvider: stub, complete: testCase.complete}
				}

				start := time.Now()
				err := stream.Start(ctx, "unused")
				checkStreamError(t, err, testCase.wantError, testCase.getError)
				require.Equal(t, testCase.wantCalls, calls)

				if testCase.poll {
					require.Equal(t, time.Second, time.Since(start))
				}
			})
		})
	}
}

func TestStartWorkerFailures(t *testing.T) {
	t.Parallel()

	writeFailure := errors.New("writer disconnected")

	tests := []struct {
		name      string
		method    string
		writeErr  error
		wantError string
	}{
		{
			name:      "passes worker decrypter failure",
			method:    "SAMPLE-AES",
			wantError: "key method SAMPLE-AES is not supported",
		},
		{
			name:      "passes worker writer failure",
			method:    "NONE",
			writeErr:  writeFailure,
			wantError: streamWriteError,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := newStreamTestServer(t, func(writer http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(writer, "payload")
			})
			stub := finiteTestProvider{
				testProvider: testProvider{get: func(context.Context, uint32) ([]provider.Segment, time.Duration, error) {
					return []provider.Segment{{
						URL:       server.URL,
						KeyMethod: testCase.method,
					}}, 0, nil
				}},
				complete: true,
			}
			stream := Restream{
				SegmentProvider: stub,
				Writer: streamWriterFunc(func([]byte) (int, error) {
					return 0, testCase.writeErr
				}),
			}
			err := stream.Start(t.Context(), "unused")
			checkStreamError(t, err, testCase.wantError, testCase.writeErr)
		})
	}
}

func TestDetectStream(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		manifest string
		want     provider.Provider
	}{
		{
			name:     "direct media playlist",
			manifest: twoSegmentPlaylist,
			want:     &hls.Media{},
		},
		{
			name:     "master",
			manifest: "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=100\nmedia.m3u8\n",
			want:     &hls.Master{},
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := newStreamTestServer(t, func(writer http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(writer, testCase.manifest)
			})
			got, err := (&session{}).detectStream(t.Context(), server.URL, "agent", 100)
			require.NoError(t, err)
			require.IsType(t, testCase.want, got)
		})
	}
}

var queuedTestSegments = []provider.Segment{{
	URL: "first",
}, {
	URL: "second",
}}

var sessionEnqueueCases = []struct {
	name      string
	input     []provider.Segment
	capacity  int
	canceled  bool
	workerErr error
	want      []provider.Segment
	wantError error
}{
	{
		name:  "empty",
		input: []provider.Segment{},
		want:  []provider.Segment{},
	},
	{
		name:     "in order",
		input:    queuedTestSegments,
		capacity: len(queuedTestSegments),
		want:     queuedTestSegments,
	},
	{
		name:      "canceled with blocked queue",
		input:     queuedTestSegments,
		canceled:  true,
		want:      []provider.Segment{},
		wantError: context.Canceled,
	},
	{
		name:      "worker error with blocked queue",
		input:     queuedTestSegments,
		workerErr: io.ErrClosedPipe,
		want:      []provider.Segment{},
		wantError: io.ErrClosedPipe,
	},
}

func TestSessionEnqueue(t *testing.T) {
	t.Parallel()

	for _, testCase := range sessionEnqueueCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if testCase.canceled {
				cancel()
			}

			stream := &session{segments: make(chan provider.Segment, testCase.capacity), errors: make(chan error, 1)}
			if testCase.workerErr != nil {
				stream.errors <- testCase.workerErr
			}

			err := stream.enqueue(ctx, testCase.input)
			checkStreamError(t, err, "", testCase.wantError)

			close(stream.segments)

			got := make([]provider.Segment, 0, len(testCase.want))
			for segment := range stream.segments {
				got = append(got, segment)
			}

			require.Equal(t, testCase.want, got)
		})
	}
}

func TestSessionDrain(t *testing.T) {
	t.Parallel()

	workerError := errors.New("worker failed")

	tests := []struct {
		name     string
		done     bool
		canceled bool
		err      error
	}{
		{
			name: "worker completed",
			done: true,
		},
		{
			name:     "canceled before worker completes",
			canceled: true,
		},
		{
			name: "worker error before completion",
			err:  workerError,
		},
		{
			name: "worker error still returned when worker completed",
			done: true,
			err:  workerError,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if testCase.canceled {
				cancel()
			}

			stream := &session{segments: make(chan provider.Segment), errors: make(chan error, 1)}

			done := make(chan struct{})
			if testCase.done {
				close(done)
			}

			if testCase.err != nil {
				stream.errors <- testCase.err
			}

			checkStreamError(t, stream.drain(ctx, done), "", testCase.err)
			_, open := <-stream.segments
			require.False(t, open)
		})
	}
}

func TestStreamError(t *testing.T) {
	t.Parallel()

	cause := errors.New("failed")

	tests := []struct {
		name     string
		canceled bool
	}{
		{
			name: "active context wraps cause",
		},
		{
			name:     "canceled context suppresses cause",
			canceled: true,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if testCase.canceled {
				cancel()
				require.NoError(t, streamError(ctx, cause))

				return
			}

			err := streamError(ctx, cause)
			require.ErrorIs(t, err, cause)
			require.True(t, strings.HasPrefix(err.Error(), "stream failed"))
		})
	}
}

var sessionRunCases = []struct {
	name      string
	canceled  bool
	segments  []provider.Segment
	getError  error
	workerErr error
	wantError string
	wantCause error
}{
	{
		name:      "worker failure takes precedence over provider cancellation",
		getError:  context.Canceled,
		workerErr: io.ErrClosedPipe,
		wantCause: io.ErrClosedPipe,
	},
	{
		name:      "worker failure is returned during poll wait",
		workerErr: io.ErrClosedPipe,
		wantCause: io.ErrClosedPipe,
	},
	{
		name:      "enqueue failure while active is wrapped",
		segments:  queuedTestSegments,
		workerErr: io.ErrClosedPipe,
		wantError: "stream failed",
		wantCause: io.ErrClosedPipe,
	},
	{
		name:     "cancel during poll wait",
		canceled: true,
	},
	{
		name:     "cancel while enqueue is blocked",
		canceled: true,
		segments: queuedTestSegments,
	},
}

func TestSessionRun(t *testing.T) {
	t.Parallel()

	for _, testCase := range sessionRunCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if testCase.canceled {
				cancel()
			}

			stub := testProvider{get: func(context.Context, uint32) ([]provider.Segment, time.Duration, error) {
				return testCase.segments, time.Hour, testCase.getError
			}}
			stream := &session{Restream: Restream{SegmentProvider: stub}, errors: make(chan error, 1)}

			if testCase.workerErr != nil {
				stream.errors <- testCase.workerErr
			}

			err := stream.run(ctx, ctx, nil)
			checkStreamError(t, err, testCase.wantError, testCase.wantCause)
		})
	}
}
