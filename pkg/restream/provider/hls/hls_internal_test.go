package hls

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grafov/m3u8"
	"github.com/stretchr/testify/require"

	"github.com/shaunschembri/restreamer/pkg/restream/provider"
	"github.com/shaunschembri/restreamer/pkg/restream/request"
)

const (
	clearKeyMethod      = "NONE"
	playlistDecodeError = "failed to decode playlist"
	noVariantError      = "no stream variant fits"
)

const (
	mediaHeader    = "#EXTM3U\n#EXT-X-TARGETDURATION:4\n"
	mediaVOD       = mediaHeader + "#EXTINF:2.5,\nsegment.ts\n#EXT-X-ENDLIST\n"
	masterManifest = "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000\nvariant.m3u8\n"
)

func hlsServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	return server
}

var getPlaylistCases = []struct {
	name      string
	body      string
	status    int
	wantType  m3u8.ListType
	wantError string
}{
	{
		name:     "media",
		body:     mediaVOD,
		wantType: m3u8.MEDIA,
	},
	{
		name:     "master",
		body:     masterManifest,
		wantType: m3u8.MASTER,
	},
	{
		name:      "missing marker",
		body:      "not a playlist",
		wantError: playlistDecodeError,
	},
	{
		name:      "unknown type",
		body:      "#EXTM3U\n",
		wantError: playlistDecodeError,
	},
	{
		name:      "invalid segment duration",
		body:      mediaHeader + "#EXTINF:bad,\nsegment.ts\n",
		wantError: playlistDecodeError,
	},
	{
		name:      "HTTP error",
		status:    http.StatusNotFound,
		wantError: "request failed",
	},
}

func TestGetPlaylist(t *testing.T) {
	t.Parallel()

	for _, testCase := range getPlaylistCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			server := hlsServer(t, func(writer http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/entry.m3u8":
					http.Redirect(writer, req, "/nested/playlist.m3u8?token=test", http.StatusFound)
				case "/nested/playlist.m3u8":
					if testCase.status != 0 {
						writer.WriteHeader(testCase.status)
					}

					_, _ = fmt.Fprint(writer, testCase.body)
				default:
					http.NotFound(writer, req)
				}
			})

			got, err := GetPlaylist(t.Context(), request.New("test"), server.URL+"/entry.m3u8")
			if testCase.wantError != "" {
				require.Nil(t, got)
				require.ErrorContains(t, err, testCase.wantError)

				return
			}

			require.NoError(t, err)
			require.Equal(t, testCase.wantType, got.Type())
			require.Equal(t, server.URL+"/nested/playlist.m3u8?token=test", got.referenceURL.String())
		})
	}
}

type mediaStep struct {
	manifest  string
	want      []provider.Segment
	reload    time.Duration
	complete  bool
	wantError string
}

func plainSegment(path string) provider.Segment {
	return provider.Segment{URL: "/nested/" + path, KeyMethod: clearKeyMethod, Duration: 2.5}
}

func encryptedSegment(path, key, initialVector string, changed bool) provider.Segment {
	segment := plainSegment(path)
	segment.KeyMethod, segment.KeyURL, segment.IV, segment.KeyChanged = "AES-128", key, initialVector, changed

	return segment
}

const (
	liveMedia   = mediaHeader + "#EXTINF:2.5,\na.ts\n#EXTINF:2.5,\nb.ts\n"
	nextMedia   = mediaHeader + "#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:2.5,\nb.ts\n#EXTINF:2.5,\nc.ts\n"
	firstKey    = "#EXT-X-KEY:METHOD=AES-128,URI=\"../keys/a.bin?token=test\"\n"
	explicitKey = "#EXT-X-KEY:METHOD=AES-128,URI=\"/keys/b.bin\",IV=0x0F\n"
)

var mediaGetCases = []struct {
	name  string
	steps []mediaStep
}{
	{
		name: "redirect and VOD completion",
		steps: []mediaStep{
			{
				manifest: mediaVOD,
				want:     []provider.Segment{plainSegment("segment.ts")},
				reload:   4 * time.Second,
				complete: true,
			},
			{
				manifest: mediaVOD,
				reload:   2 * time.Second,
				complete: true,
			},
		},
	},
	{
		name: "sequence zero overlap unchanged and end marker",
		steps: []mediaStep{
			{
				manifest: liveMedia,
				want:     []provider.Segment{plainSegment("a.ts"), plainSegment("b.ts")},
				reload:   4 * time.Second,
			},
			{
				manifest: liveMedia,
				reload:   2 * time.Second,
			},
			{
				manifest: nextMedia,
				want:     []provider.Segment{plainSegment("c.ts")},
				reload:   4 * time.Second,
			},
			{
				manifest: liveMedia,
				reload:   2 * time.Second,
			},
			{
				manifest: nextMedia + "#EXT-X-ENDLIST\n",
				reload:   2 * time.Second,
				complete: true,
			},
		},
	},
	{
		name: "empty playlist then sequence zero",
		steps: []mediaStep{
			{
				manifest: mediaHeader,
				reload:   2 * time.Second,
			},
			{
				manifest: liveMedia,
				want:     []provider.Segment{plainSegment("a.ts"), plainSegment("b.ts")},
				reload:   4 * time.Second,
			},
		},
	},
	{
		name: "sequence jump and fractional target duration",
		steps: []mediaStep{
			{
				manifest: liveMedia,
				want:     []provider.Segment{plainSegment("a.ts"), plainSegment("b.ts")},
				reload:   4 * time.Second,
			},
			{
				manifest: "#EXTM3U\n#EXT-X-TARGETDURATION:2.5\n#EXT-X-MEDIA-SEQUENCE:20\n#EXTINF:2.5,\nc.ts\n",
				want:     []provider.Segment{plainSegment("c.ts")},
				reload:   2500 * time.Millisecond,
			},
		},
	},
	{
		name: "key inherited from an already seen segment",
		steps: []mediaStep{
			{
				manifest: mediaHeader + firstKey + "#EXTINF:2.5,\na.ts\n",
				want:     []provider.Segment{encryptedSegment("a.ts", "/keys/a.bin?token=test", fmt.Sprintf("%032x", 0), true)},
				reload:   4 * time.Second,
			},
			{
				manifest: mediaHeader + firstKey + "#EXTINF:2.5,\na.ts\n#EXTINF:2.5,\nb.ts\n",
				want:     []provider.Segment{encryptedSegment("b.ts", "/keys/a.bin?token=test", fmt.Sprintf("%032x", 1), false)},
				reload:   4 * time.Second,
			},
		},
	},
	{
		name: "implicit IV rotation explicit IV and clear transition",
		steps: []mediaStep{
			{
				manifest: mediaHeader + "#EXT-X-MEDIA-SEQUENCE:42\n" + firstKey + "#EXTINF:2.5,\na.ts\n" +
					explicitKey + "#EXTINF:2.5,\nb.ts\n#EXT-X-KEY:METHOD=NONE\n#EXTINF:2.5,\nc.ts\n#EXTINF:2.5,\nd.ts\n",
				want: []provider.Segment{
					encryptedSegment("a.ts", "/keys/a.bin?token=test", fmt.Sprintf("%032x", 42), true),
					encryptedSegment("b.ts", "/keys/b.bin", "0x0F", true),
					{
						URL:        "/nested/c.ts",
						KeyMethod:  clearKeyMethod,
						KeyChanged: true,
						Duration:   2.5,
					},
					plainSegment("d.ts"),
				},
				reload: 4 * time.Second,
			},
		},
	},
	{
		name: "invalid segment does not consume any sequence",
		steps: []mediaStep{
			{
				manifest:  liveMedia + "#EXTINF:2.5,\n%zz\n",
				wantError: "cannot resolve reference URL",
			},
			{
				manifest: liveMedia,
				want:     []provider.Segment{plainSegment("a.ts"), plainSegment("b.ts")},
				reload:   4 * time.Second,
			},
		},
	},
	{
		name: "invalid key URI",
		steps: []mediaStep{
			{
				manifest:  mediaHeader + "#EXT-X-KEY:METHOD=AES-128,URI=\"%zz\"\n#EXTINF:2.5,\na.ts\n",
				wantError: "cannot resolve key URL",
			},
		},
	},
	{
		name: "master in place of media",
		steps: []mediaStep{
			{
				manifest:  masterManifest,
				wantError: "cannot assert to a media playlist",
			},
		},
	},
	{
		name: "unparseable playlist",
		steps: []mediaStep{
			{
				manifest:  "invalid",
				wantError: playlistDecodeError,
			},
		},
	},
}

func TestMediaGet(t *testing.T) {
	t.Parallel()

	for _, testCase := range mediaGetCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32

			server := hlsServer(t, func(writer http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/entry.m3u8" {
					http.Redirect(writer, req, "/nested/live.m3u8", http.StatusFound)

					return
				}

				stepIndex := int(calls.Add(1)) - 1
				if req.URL.Path != "/nested/live.m3u8" || stepIndex >= len(testCase.steps) {
					t.Errorf("unexpected playlist request %d to %s", stepIndex, req.URL)
					http.NotFound(writer, req)

					return
				}

				_, _ = fmt.Fprint(writer, testCase.steps[stepIndex].manifest)
			})
			original := NewMedia(request.New("test"))

			media := original.WithPlaylistURL(server.URL + "/entry.m3u8")
			require.Empty(t, original.playlistURL)
			require.Equal(t, "Media", media.Info())
			require.False(t, media.Complete())

			for stepIndex, step := range testCase.steps {
				got, reload, err := media.Get(t.Context(), 1234)
				if step.wantError != "" {
					require.Nil(t, got, "step %d", stepIndex)
					require.Zero(t, reload, "step %d", stepIndex)
					require.ErrorContains(t, err, step.wantError, "step %d", stepIndex)

					continue
				}

				require.NoError(t, err, "step %d", stepIndex)
				require.Equal(t, step.reload, reload, "step %d", stepIndex)
				require.Equal(t, step.complete, media.Complete(), "step %d", stepIndex)
				require.Equal(t, resolvedSegments(server.URL, step.want), got, "step %d", stepIndex)
			}
		})
	}
}

func resolvedSegments(base string, segments []provider.Segment) []provider.Segment {
	resolved := make([]provider.Segment, len(segments))
	for index, segment := range segments {
		segment.URL = base + segment.URL
		if segment.KeyURL != "" {
			segment.KeyURL = base + segment.KeyURL
		}

		resolved[index] = segment
	}

	return resolved
}

var masterSelectVariantCases = []struct {
	name      string
	limit     uint32
	speed     uint32
	playlist  m3u8.Playlist
	wantURI   string
	wantRate  uint32
	wantInfo  string
	wantError string
}{
	{
		name:     "highest fitting regardless of order",
		limit:    4 * mbDivider,
		speed:    4 * mbDivider,
		wantURI:  "high.m3u8",
		wantRate: 3 * mbDivider,
		wantInfo: "Master | Bandwidth: 3.0Mb/s",
	},
	{
		name:     "configured cap and first tie",
		limit:    2 * mbDivider,
		speed:    4 * mbDivider,
		wantURI:  "mid.m3u8",
		wantRate: 2 * mbDivider,
		wantInfo: "Master | Bandwidth: 2.0Mb/s | Resolution: 640x360",
	},
	{
		name:     "measured speed exact fit",
		limit:    4 * mbDivider,
		speed:    mbDivider,
		wantURI:  "low.m3u8",
		wantRate: mbDivider,
		wantInfo: "Master | Bandwidth: 1.0Mb/s",
	},
	{
		name:      "below minimum",
		limit:     4 * mbDivider,
		speed:     mbDivider - 1,
		wantError: noVariantError,
	},
	{
		name:      "zero cap",
		speed:     4 * mbDivider,
		wantError: noVariantError,
	},
	{
		name:      "empty master",
		limit:     4 * mbDivider,
		speed:     4 * mbDivider,
		playlist:  &m3u8.MasterPlaylist{},
		wantError: noVariantError,
	},
	{
		name:      "wrong playlist type",
		playlist:  &m3u8.MediaPlaylist{},
		wantError: "playlist is not a master playlist",
	},
	{
		name:  "malformed variant URI",
		limit: 2,
		speed: 2,
		playlist: &m3u8.MasterPlaylist{Variants: []*m3u8.Variant{{
			URI:           "%zz",
			VariantParams: m3u8.VariantParams{Bandwidth: 1},
		}}},
		wantError: "cannot resolve reference",
	},
}

func TestMasterSelectVariant(t *testing.T) {
	t.Parallel()

	base, err := url.Parse("https://example.test/live/master.m3u8")
	require.NoError(t, err)

	variants := []*m3u8.Variant{
		{
			URI:           "mid.m3u8",
			VariantParams: m3u8.VariantParams{Bandwidth: 2 * mbDivider, Resolution: "640x360"},
		},
		{
			URI:           "low.m3u8",
			VariantParams: m3u8.VariantParams{Bandwidth: mbDivider},
		},
		{
			URI:           "high.m3u8",
			VariantParams: m3u8.VariantParams{Bandwidth: 3 * mbDivider},
		},
		{
			URI:           "mid-tie.m3u8",
			VariantParams: m3u8.VariantParams{Bandwidth: 2 * mbDivider},
		},
	}

	for _, testCase := range masterSelectVariantCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			playlist := testCase.playlist
			if playlist == nil {
				playlist = &m3u8.MasterPlaylist{Variants: variants}
			}

			original := NewMaster(request.New("test"), testCase.limit)

			master := original.WithPlaylist(&Playlist{playlist: playlist, referenceURL: base})
			require.Nil(t, original.playlist)

			err := master.selectVariant(testCase.speed)
			if testCase.wantError != "" {
				require.ErrorContains(t, err, testCase.wantError)
				require.Empty(t, master.media.playlistURL)
				require.Zero(t, master.variantBandwidth)

				return
			}

			require.NoError(t, err)
			require.Equal(t, base.ResolveReference(&url.URL{Path: testCase.wantURI}).String(), master.media.playlistURL)
			require.Equal(t, testCase.wantRate, master.variantBandwidth)
			require.Equal(t, testCase.wantInfo, master.Info())
		})
	}
}

var masterGetCases = []struct {
	name      string
	speed     uint32
	variant   string
	wantError string
}{
	{
		name:    "delegates to resolved variant",
		speed:   1000,
		variant: mediaVOD,
	},
	{
		name:      "selection fails before media request",
		speed:     999,
		wantError: noVariantError,
	},
	{
		name:      "media request fails",
		speed:     1000,
		wantError: "status code 404",
	},
}

func TestMasterGet(t *testing.T) {
	t.Parallel()

	for _, testCase := range masterGetCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var variantCalls atomic.Int32

			server := masterGetServer(t, testCase.variant, &variantCalls)

			req := request.New("test")

			playlist, err := GetPlaylist(t.Context(), req, server.URL+"/master.m3u8")
			require.NoError(t, err)

			master := NewMaster(req, 1000).WithPlaylist(playlist)
			got, delay, err := master.Get(t.Context(), testCase.speed)

			wantCalls := int32(1)
			if testCase.speed < 1000 {
				wantCalls = 0
			}

			require.Equal(t, wantCalls, variantCalls.Load())

			if testCase.wantError != "" {
				require.ErrorContains(t, err, testCase.wantError)
				require.Nil(t, got)
				require.Zero(t, delay)
				require.False(t, master.Complete())

				return
			}

			want := []provider.Segment{{
				URL:       server.URL + "/nested/segment.ts",
				KeyMethod: clearKeyMethod,
				Duration:  2.5,
			}}

			require.NoError(t, err)
			require.Equal(t, want, got)
			require.Equal(t, 4*time.Second, delay)
			require.True(t, master.Complete())
		})
	}
}

func masterGetServer(t *testing.T, variant string, variantCalls *atomic.Int32) *httptest.Server {
	t.Helper()

	return hlsServer(t, func(writer http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/master.m3u8":
			http.Redirect(writer, req, "/nested/master.m3u8", http.StatusFound)
		case "/nested/master.m3u8":
			_, _ = fmt.Fprint(writer, masterManifest)
		case "/nested/variant.m3u8":
			variantCalls.Add(1)

			if variant == "" {
				http.NotFound(writer, req)

				return
			}

			_, _ = fmt.Fprint(writer, variant)
		default:
			http.NotFound(writer, req)
		}
	})
}
