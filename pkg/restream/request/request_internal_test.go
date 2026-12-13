package request

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	unsupportedRequestURL = "unsupported request URL"
	retryCancelled        = "retry cancelled"
)

type trackedBody struct {
	io.Reader

	closed bool
}

func (b *trackedBody) Close() error {
	b.closed = true

	return nil
}

func TestNew(t *testing.T) {
	t.Parallel()

	for _, userAgent := range []string{"restreamer", "custom/1.0", ""} {
		t.Run("agent="+userAgent, func(t *testing.T) {
			t.Parallel()

			req := New(userAgent)
			require.Equal(t, userAgent, req.userAgent)
			require.Same(t, transport, req.client.Transport)
			require.Equal(t, 15*time.Second, transport.ResponseHeaderTimeout)
		})
	}
}

type requestCase struct {
	name      string
	url       string
	statuses  []int
	cancelAt  int
	deadline  time.Duration
	wantWait  time.Duration
	wantCalls int
	wantError string
	wantCause error
}

var doCases = []requestCase{
	{
		name:      "success",
		statuses:  []int{200},
		wantCalls: 1,
	},
	{
		name:      "successful empty response",
		statuses:  []int{204},
		wantCalls: 1,
	},
	{
		name:      "unfollowed redirect without location",
		statuses:  []int{304},
		wantCalls: 1,
	},
	{
		name:      "bad request",
		statuses:  []int{400},
		wantCalls: 1,
		wantError: "status code 400",
	},
	{
		name:      "not found",
		statuses:  []int{404},
		wantCalls: 1,
		wantError: "status code 404",
	},
	{
		name:      "invalid URL",
		url:       "http://example.test/%zz",
		wantError: "invalid request URL",
	},
	{
		name:      "unsupported scheme",
		url:       "ftp://example.test/file",
		wantError: unsupportedRequestURL,
	},
	{
		name:      "relative URL",
		url:       "/file",
		wantError: unsupportedRequestURL,
	},
	{
		name:      "missing host",
		url:       "http:///file",
		wantError: unsupportedRequestURL,
	},
	{
		name:      "already canceled",
		cancelAt:  -1,
		wantError: "aborted",
		wantCause: context.Canceled,
	},
	{
		name:      "retry timeout status",
		statuses:  []int{408, 200},
		wantCalls: 2,
		wantWait:  time.Second,
	},
	{
		name:      "retry rate limit",
		statuses:  []int{429, 200},
		wantCalls: 2,
		wantWait:  time.Second,
	},
	{
		name:      "retry transport error",
		statuses:  []int{0, 200},
		wantCalls: 2,
		wantWait:  time.Second,
	},
	{
		name:      "retry then permanent failure",
		statuses:  []int{500, 403},
		wantCalls: 2,
		wantWait:  time.Second,
		wantError: "status code 403",
	},
	{
		name:      "exponential backoff with cap",
		statuses:  []int{500, 502, 503, 504, 500, 503, 200},
		wantCalls: 7,
		wantWait:  61 * time.Second,
	},
	{
		name:      "cancel during status retry",
		statuses:  []int{502},
		cancelAt:  1,
		wantCalls: 1,
		wantError: retryCancelled,
		wantCause: context.Canceled,
	},
	{
		name:      "cancel during transport retry",
		statuses:  []int{0},
		cancelAt:  1,
		wantCalls: 1,
		wantError: retryCancelled,
		wantCause: context.Canceled,
	},
	{
		name:      "deadline during backoff",
		statuses:  []int{503},
		deadline:  500 * time.Millisecond,
		wantCalls: 1,
		wantWait:  500 * time.Millisecond,
		wantError: retryCancelled,
		wantCause: context.DeadlineExceeded,
	},
}

func TestDo(t *testing.T) {
	t.Parallel()

	for _, testCase := range doCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, testCase.run)
		})
	}
}

const (
	requestTestURL  = "https://example.test/playlist.m3u8?token=abc"
	testAgent       = "test-agent"
	responsePayload = "payload"
)

type scriptedTransport struct {
	t        *testing.T
	statuses []int
	cancelAt int
	cancel   context.CancelFunc
	calls    int
	bodies   []*trackedBody
}

func (script *scriptedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	script.t.Helper()

	require.Equal(script.t, http.MethodGet, req.Method)
	require.Equal(script.t, requestTestURL, req.URL.String())
	require.Equal(script.t, testAgent, req.Header.Get("User-Agent"))

	script.calls++
	require.LessOrEqual(script.t, script.calls, len(script.statuses))

	if script.calls == script.cancelAt {
		script.cancel()
	}

	status := script.statuses[script.calls-1]
	if status == 0 {
		return nil, io.ErrClosedPipe
	}

	body := &trackedBody{Reader: strings.NewReader(responsePayload)}
	script.bodies = append(script.bodies, body)

	return &http.Response{StatusCode: status, Body: body, Request: req}, nil
}

func (testCase requestCase) run(t *testing.T) {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	if testCase.cancelAt == -1 {
		cancel()
	}

	if testCase.deadline != 0 {
		var cancelDeadline context.CancelFunc

		ctx, cancelDeadline = context.WithTimeout(ctx, testCase.deadline)
		defer cancelDeadline()
	}

	script := &scriptedTransport{t: t, statuses: testCase.statuses, cancelAt: testCase.cancelAt, cancel: cancel}
	req := Request{client: &http.Client{Transport: script}, userAgent: testAgent}
	target := requestTestURL

	if testCase.url != "" {
		target = testCase.url
	}

	start := time.Now()
	response, err := req.Do(ctx, target)

	require.Equal(t, testCase.wantWait, time.Since(start))
	require.Equal(t, testCase.wantCalls, script.calls)

	if testCase.wantError == "" {
		verifyResponse(t, response, err, testCase.statuses[len(testCase.statuses)-1])
		defer func() { require.NoError(t, response.Body.Close()) }()
	} else {
		require.Nil(t, response)
		require.ErrorContains(t, err, testCase.wantError)
	}

	if testCase.wantCause != nil {
		require.ErrorIs(t, err, testCase.wantCause)
	}

	for index, body := range script.bodies {
		wantClosed := response == nil || body != response.Body
		require.Equal(t, wantClosed, body.closed, "response body %d closed", index)
	}
}

func verifyResponse(t *testing.T, response *http.Response, err error, wantStatus int) {
	t.Helper()

	require.NoError(t, err)
	require.NotNil(t, response)
	require.Equal(t, wantStatus, response.StatusCode)

	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, responsePayload, string(body))
}

const referenceBaseURL = "https://example.test/hls/live/index.m3u8?old=1"

var resolveReferenceCases = []struct {
	name string
	uri  string
	want string
}{
	{
		name: "relative sibling",
		uri:  "seg.ts",
		want: "https://example.test/hls/live/seg.ts",
	},
	{
		name: "parent directory",
		uri:  "../keys/key.bin",
		want: "https://example.test/hls/keys/key.bin",
	},
	{
		name: "root relative",
		uri:  "/seg.ts",
		want: "https://example.test/seg.ts",
	},
	{
		name: "absolute",
		uri:  "http://cdn.test/seg.ts",
		want: "http://cdn.test/seg.ts",
	},
	{
		name: "scheme relative",
		uri:  "//cdn.test/seg.ts",
		want: "https://cdn.test/seg.ts",
	},
	{
		name: "query only",
		uri:  "?token=1",
		want: "https://example.test/hls/live/index.m3u8?token=1",
	},
	{
		name: "preserve escapes",
		uri:  "a%20b.ts?token=%2F",
		want: "https://example.test/hls/live/a%20b.ts?token=%2F",
	},
	{
		name: "empty",
		want: referenceBaseURL,
	},
	{
		name: "malformed escape",
		uri:  "%zz",
	},
}

func TestResolveReference(t *testing.T) {
	t.Parallel()

	base, err := url.Parse(referenceBaseURL)
	require.NoError(t, err)

	for _, testCase := range resolveReferenceCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			ref, err := (Request{}).ResolveReference(testCase.uri, base)
			if testCase.want == "" {
				require.Nil(t, ref)
				require.ErrorContains(t, err, "cannot parse segment uri")

				return
			}

			require.NoError(t, err)
			require.Equal(t, testCase.want, ref.String())
		})
	}
}

func TestAttemptRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		url  string
	}{
		{
			name: "invalid escape",
			url:  "https://example.test/%zz",
		},
		{
			name: "invalid host",
			url:  "https://[example.test/file",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			response, err := New(testAgent).attemptRequest(t.Context(), testCase.url)
			if response != nil {
				require.NoError(t, response.Body.Close())
			}

			require.Nil(t, response)
			require.ErrorContains(t, err, "error creating request")
		})
	}
}
